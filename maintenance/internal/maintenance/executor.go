// Package maintenance runs the scheduled background jobs the admin plans in
// the dashboard. It is a separate container: the API writes the schedule and
// the pending run, publishes a wake-up signal to Redis, and this executor
// claims the run in PostgreSQL, executes it, and writes progress and the
// outcome back to the same row.
package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// Handler executes one job type. Run carries the job params and the run's
// checkpoint, and every write goes through the Reporter, so a handler never
// touches the database directly and a resumed run continues from its
// checkpoint.
type Handler interface {
	// Type returns the job type code the handler serves.
	Type() string
	// Run executes the job and returns its result, or an error that ends the
	// run as failed. A returned ctx error is treated as a cancellation.
	Run(ctx context.Context, job JobContext, report Reporter) (json.RawMessage, error)
}

// JobContext is the immutable input of one handler call: the job it belongs
// to, the run it is executing, and the params the admin saved.
type JobContext struct {
	JobID   uuid.UUID
	RunID   uuid.UUID
	Name    string
	JobType string
	Params  json.RawMessage
	// Checkpoint is the cursor a previous attempt saved. A fresh run carries
	// the {} default, so a handler can rely on it being valid JSON.
	Checkpoint json.RawMessage
}

// Reporter is how a handler publishes progress while it works. Every call is
// best effort from the handler's point of view: once the executor loses the
// lease or the run is cancelled, Report returns false and the handler must
// stop.
type Reporter interface {
	// Report saves progress and the checkpoint to resume from.
	Report(progress Progress, checkpoint json.RawMessage) bool
	// Cancelled reports whether the run should stop: the context ended, the
	// admin cancelled the run, or another executor took the lease over.
	Cancelled() bool
}

// Progress is the live counter block the dashboard shows for a running run.
// The fields are the ones every quote load has in common; a handler with
// extra counters puts them in Extra.
type Progress struct {
	TotalInstruments     int    `json:"total_instruments"`
	ProcessedInstruments int    `json:"processed_instruments"`
	CandlesLoaded        int    `json:"candles_loaded"`
	CurrentSymbol        string `json:"current_symbol,omitempty"`
	Message              string `json:"message,omitempty"`
}

// Registry maps job type codes onto handlers.
type Registry struct {
	handlers map[string]Handler
}

// NewRegistry indexes the handlers by the type they declare. A duplicate or
// an empty type is a programming error and panics: the registry is built at
// startup, where a panic is the loudest failure available.
func NewRegistry(handlers ...Handler) *Registry {
	index := make(map[string]Handler, len(handlers))
	for _, handler := range handlers {
		code := handler.Type()
		if code == "" {
			panic("maintenance: handler with an empty job type")
		}
		if _, exists := index[code]; exists {
			panic("maintenance: duplicate handler for job type " + code)
		}
		if !scheduler.IsMaintenanceJobType(code) {
			panic("maintenance: handler for a job type not routed to maintenance: " + code)
		}
		index[code] = handler
	}
	return &Registry{handlers: index}
}

// Handler resolves the handler of a job type.
func (r *Registry) Handler(code string) (Handler, bool) {
	if r == nil {
		return nil, false
	}
	handler, ok := r.handlers[code]
	return handler, ok
}

// Types lists the registered job types.
func (r *Registry) Types() []string {
	types := make([]string, 0, len(r.handlers))
	for code := range r.handlers {
		types = append(types, code)
	}
	return types
}

// Config tunes the executor loop.
type Config struct {
	// WorkerID identifies this executor in the lease columns. Defaults to a
	// random id so two containers never collide.
	WorkerID string
	// Lease is how long a claim holds without a heartbeat. Defaults to two
	// minutes.
	Lease time.Duration
	// Heartbeat is how often a running job renews its lease and checks for
	// cancellation. Defaults to Lease / 4.
	Heartbeat time.Duration
	// Poll is the longest the loop sleeps without a wake-up signal. It is
	// the fallback that catches a signal Redis never delivered, so it also
	// bounds how late a due job can start. Defaults to 30 seconds.
	Poll time.Duration
	// RunTimeout caps one run. Defaults to the job's own timeout_seconds,
	// and this value caps it further when set.
	RunTimeout time.Duration
}

// withDefaults fills the unset fields.
func (c Config) withDefaults() Config {
	if c.WorkerID == "" {
		c.WorkerID = "maintenance-" + uuid.NewString()[:8]
	}
	if c.Lease <= 0 {
		c.Lease = 2 * time.Minute
	}
	if c.Heartbeat <= 0 {
		c.Heartbeat = c.Lease / 4
	}
	if c.Poll <= 0 {
		c.Poll = 30 * time.Second
	}
	return c
}

// dbCallTimeout bounds one store call made after the run's own context may
// already be gone: a lost lease must not leave a write hanging on a dead
// connection.
const dbCallTimeout = 5 * time.Second

// Executor claims due runs, executes them through the handler registry, and
// keeps their lease alive while they run.
type Executor struct {
	store    scheduler.ExecutorStore
	sub      scheduler.Subscriber
	registry *Registry
	cfg      Config
}

// NewExecutor wires an executor over the store, the wake-up subscriber, and
// the handler registry.
func NewExecutor(store scheduler.ExecutorStore, sub scheduler.Subscriber, registry *Registry, cfg Config) *Executor {
	return &Executor{store: store, sub: sub, registry: registry, cfg: cfg.withDefaults()}
}

// WorkerID returns the id this executor claims leases under.
func (e *Executor) WorkerID() string { return e.cfg.WorkerID }

// Run is the executor loop. It reconciles once, then blocks until a wake-up
// signal, a poll tick, or a finished run arrives, and reconciles again. Every
// claimed run executes in its own goroutine, so a long backfill of one job
// type never stalls the claim of another. Reconciliation is idempotent, so a
// duplicate signal, a missed signal, and a restart at any point all converge
// on the same work.
func (e *Executor) Run(ctx context.Context) error {
	slog.Info("maintenance: executor starting",
		"worker", e.cfg.WorkerID, "types", e.registry.Types(),
		"lease", e.cfg.Lease, "poll", e.cfg.Poll)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	busy := make(map[string]struct{})
	finished := make(chan string, max(len(e.registry.Types()), 8))
	wake := make(chan struct{}, 1)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.subscribe(runCtx, wake)
	}()

	e.reconcile(runCtx, busy, &wg, finished)
	for {
		select {
		case <-runCtx.Done():
			cancel()
			wg.Wait()
			return nil
		case jobType := <-finished:
			delete(busy, jobType)
		case <-wake:
		}
		e.reconcile(runCtx, busy, &wg, finished)
	}
}

// subscribe turns the blocking wake-up read into a selectable tick. It posts
// one coalesced value to wake for every signal or poll timeout, until runCtx
// ends. It runs in its own goroutine because the Redis XREAD blocks; the loop
// multiplexes that tick with run completions and shutdown.
func (e *Executor) subscribe(ctx context.Context, wake chan<- struct{}) {
	for ctx.Err() == nil {
		woke, err := e.wait(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("maintenance: wake-up wait failed, reconciling on the fallback tick", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(e.cfg.Poll):
			}
		} else if !woke {
			slog.Debug("maintenance: poll tick")
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// wait blocks for a wake-up signal up to the poll timeout and reports
// whether one arrived. A timeout is not an error.
func (e *Executor) wait(ctx context.Context) (bool, error) {
	if e.sub == nil {
		select {
		case <-ctx.Done():
			return false, nil
		case <-time.After(e.cfg.Poll):
			return false, nil
		}
	}
	woke, err := e.sub.Wait(ctx, e.cfg.Poll)
	if ctx.Err() != nil {
		return woke, nil
	}
	return woke, err
}

// reconcile is one idempotent pass over the work: recover abandoned leases,
// enqueue due schedules, then claim and launch runs for every job type that
// has none in flight.
//
// Recovery and enqueue always run, even when every type is busy: they advance
// next_run_at on time and record missed and active slots, so a long backfill
// does not make the schedule fall behind. Only the claim is bounded by the
// busy set; when every candidate type is busy, ClaimNextRun returns ok=false
// and the pass ends without parking a second run under a lease.
func (e *Executor) reconcile(ctx context.Context, busy map[string]struct{}, wg *sync.WaitGroup, finished chan string) {
	if ctx.Err() != nil {
		return
	}
	if recovery, err := e.store.RecoverStaleRuns(ctx); err != nil {
		slog.Warn("maintenance: stale run recovery failed", "error", err)
	} else if recovery.Requeued > 0 || recovery.Exhausted > 0 {
		slog.Info("maintenance: stale runs recovered", "requeued", recovery.Requeued, "exhausted", recovery.Exhausted)
	}
	if fired, err := e.store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		slog.Warn("maintenance: due schedule sweep failed", "error", err)
	} else if len(fired) > 0 {
		slog.Info("maintenance: scheduled runs enqueued", "jobs", len(fired))
	}

drain:
	for {
		select {
		case jobType := <-finished:
			delete(busy, jobType)
		default:
			break drain
		}
	}
	skip := make([]string, 0, len(busy))
	for jobType := range busy {
		skip = append(skip, jobType)
	}
	for ctx.Err() == nil {
		claimed, ok, err := e.store.ClaimNextRun(ctx, e.cfg.WorkerID, e.cfg.Lease, skip)
		if err != nil {
			slog.Error("maintenance: claim failed", "error", err)
			return
		}
		if !ok {
			return
		}
		busy[claimed.Job.JobType] = struct{}{}
		skip = append(skip, claimed.Job.JobType)
		e.startRun(ctx, claimed, wg, finished)
	}
}

// startRun executes one claimed run in its own goroutine and reports its job
// type back when it stops. The busy entry is added synchronously in reconcile
// before this goroutine can report anything, so the loop never sees a
// completion for a type it has not marked busy.
func (e *Executor) startRun(ctx context.Context, claimed scheduler.ClaimedRun, wg *sync.WaitGroup, finished chan<- string) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.execute(ctx, claimed)
		select {
		case finished <- claimed.Job.JobType:
		case <-ctx.Done():
		}
	}()
}

// execute runs one claimed job, renewing its lease while it works.
func (e *Executor) execute(ctx context.Context, claimed scheduler.ClaimedRun) {
	run, job := claimed.Run, claimed.Job
	handler, ok := e.registry.Handler(job.JobType)
	if !ok {
		e.finish(ctx, run, scheduler.RunOutcome{
			Status: scheduler.RunError,
			Error:  ptr("для типа задания нет обработчика: " + job.JobType),
			ErrorDetails: errorDetails(map[string]any{
				"code": "handler_missing", "job_type": job.JobType,
			}),
		})
		return
	}

	slog.Info("maintenance: run started",
		"run", run.ID, "job", job.Name, "type", job.JobType, "worker", e.cfg.WorkerID)
	started := time.Now()

	jobCtx, cancelJob := context.WithTimeout(ctx, e.runTimeout(job))
	defer cancelJob()

	reporter := &leaseReporter{
		store:  e.store,
		runID:  run.ID,
		worker: e.cfg.WorkerID,
		lease:  e.cfg.Lease,
		stop:   cancelJob,
		ctx:    jobCtx,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		reporter.keepAlive(jobCtx, e.cfg.Heartbeat)
	}()

	result, err := runHandler(jobCtx, handler, JobContext{
		JobID:      job.ID,
		RunID:      run.ID,
		Name:       job.Name,
		JobType:    job.JobType,
		Params:     job.Params,
		Checkpoint: rawOrEmpty(run.Checkpoint),
	}, reporter)
	cancelJob()
	<-done

	if reporter.lost() {
		slog.Warn("maintenance: run stopped early, the lease was lost or the run cancelled",
			"run", run.ID, "job", job.Name, "elapsed", time.Since(started))
		return
	}

	outcome := scheduler.RunOutcome{
		Status:   scheduler.RunSuccess,
		Result:   result,
		Progress: reporter.lastProgress(),
	}
	switch {
	case err != nil && errors.Is(err, context.DeadlineExceeded):
		outcome.Status = scheduler.RunTimeout
		outcome.Error = ptr("прогон прерван по таймауту: " + err.Error())
		outcome.ErrorDetails = errorDetails(map[string]any{
			"code": "timeout", "job_type": job.JobType, "message": err.Error(),
		})
	case err != nil && errors.Is(err, context.Canceled):
		outcome.Status = scheduler.RunTimeout
		outcome.Error = ptr("прогон прерван: " + err.Error())
		outcome.ErrorDetails = errorDetails(map[string]any{
			"code": "interrupted", "job_type": job.JobType, "message": err.Error(),
		})
	case err != nil && errors.Is(err, errHandlerPanic):
		outcome.Status = scheduler.RunError
		outcome.Error = ptr(err.Error())
		outcome.ErrorDetails = errorDetails(map[string]any{
			"code": "handler_panic", "job_type": job.JobType, "message": err.Error(),
		})
	case err != nil:
		outcome.Status = scheduler.RunError
		outcome.Error = ptr(err.Error())
		outcome.ErrorDetails = errorDetails(map[string]any{
			"code": "handler_failed", "job_type": job.JobType, "message": err.Error(),
		})
	}

	// A handler that asks for more work (the quote loader stopped at its
	// time budget with instruments still unfinished) hands its cursor over:
	// the store finishes this run and queues the next one in one
	// transaction, so a deep backfill continues by itself until a pass ends
	// with nothing left. A cursor that did not move would otherwise requeue
	// the same work forever; it is dropped and the run stays finished.
	if outcome.Status == scheduler.RunSuccess && resultHasMore(result) {
		checkpoint := reporter.lastCheckpoint()
		switch {
		case !checkpointSet(checkpoint):
			slog.Warn("maintenance: handler asked for a continuation without a cursor",
				"run", run.ID, "job", job.Name)
		case sameCheckpoint(checkpoint, run.Checkpoint):
			slog.Warn("maintenance: handler asked for a continuation without progress",
				"run", run.ID, "job", job.Name)
		default:
			outcome.ContinuationCheckpoint = checkpoint
		}
	}
	// A run the container shutdown or the job timeout cut short keeps its
	// cursor as well: the next run resumes from it instead of leaving a
	// multi-hour backfill waiting for a manual start.
	if outcome.Status == scheduler.RunTimeout {
		checkpoint := reporter.lastCheckpoint()
		if checkpointSet(checkpoint) && !sameCheckpoint(checkpoint, run.Checkpoint) {
			outcome.ContinuationCheckpoint = checkpoint
		}
	}

	e.finish(ctx, run, outcome)
}

// errHandlerPanic marks a handler that panicked: the run fails, the executor
// keeps its loop.
var errHandlerPanic = errors.New("паника обработчика")

// runHandler runs the handler with the panic isolated into an error, so one
// broken job type cannot take the executor down with it.
func runHandler(ctx context.Context, handler Handler, job JobContext, report Reporter) (result json.RawMessage, err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("maintenance: handler panicked", "run", job.RunID, "type", job.JobType, "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("%w: %v", errHandlerPanic, r)
		}
	}()
	return handler.Run(ctx, job, report)
}

// finish writes the terminal state and logs it.
func (e *Executor) finish(ctx context.Context, run scheduler.Run, outcome scheduler.RunOutcome) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbCallTimeout)
	defer cancel()
	written, err := e.store.FinishRun(writeCtx, run.ID, e.cfg.WorkerID, outcome)
	switch {
	case err != nil:
		slog.Error("maintenance: run outcome not written", "run", run.ID, "error", err)
	case !written:
		slog.Warn("maintenance: run outcome not written, the run moved on", "run", run.ID)
	default:
		slog.Info("maintenance: run finished", "run", run.ID, "job", run.JobID, "status", outcome.Status)
	}
}

// runTimeout is the job's own timeout, capped by the executor's if set.
func (e *Executor) runTimeout(job scheduler.Job) time.Duration {
	timeout := time.Duration(job.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(scheduler.QuoteTimeoutSeconds) * time.Second
	}
	if e.cfg.RunTimeout > 0 && timeout > e.cfg.RunTimeout {
		timeout = e.cfg.RunTimeout
	}
	return timeout
}

// leaseReporter saves progress and renews the lease of one running job.
type leaseReporter struct {
	store  scheduler.ExecutorStore
	runID  uuid.UUID
	worker string
	lease  time.Duration
	ctx    context.Context
	stop   context.CancelFunc

	mu         sync.Mutex
	last       Progress
	checkpoint json.RawMessage
	lostTo     bool
}

// Report saves progress and checkpoint. It reports whether the handler may
// continue: false once the lease is lost or the run is cancelled.
func (r *leaseReporter) Report(progress Progress, checkpoint json.RawMessage) bool {
	if r.Cancelled() {
		return false
	}
	raw, err := json.Marshal(progress)
	if err != nil {
		return true
	}
	r.mu.Lock()
	r.last = progress
	if len(checkpoint) > 0 {
		r.checkpoint = append(json.RawMessage(nil), checkpoint...)
	}
	r.mu.Unlock()
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), dbCallTimeout)
	defer cancel()
	ok, err := r.store.SaveProgress(writeCtx, r.runID, r.worker, r.lease, scheduler.ProgressUpdate{
		Progress:   raw,
		Checkpoint: checkpoint,
	})
	if err != nil {
		slog.Warn("maintenance: progress not saved", "run", r.runID, "error", err)
		return !r.Cancelled()
	}
	if !ok {
		r.markLost()
		return false
	}
	return true
}

// Cancelled reports whether the handler must stop.
func (r *leaseReporter) Cancelled() bool {
	select {
	case <-r.ctx.Done():
		return true
	default:
	}
	return r.lost()
}

// keepAlive renews the lease until the job context ends.
func (r *leaseReporter) keepAlive(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbCallTimeout)
			ok, err := r.store.Heartbeat(writeCtx, r.runID, r.worker, r.lease)
			cancel()
			if err != nil {
				slog.Warn("maintenance: heartbeat failed", "run", r.runID, "error", err)
				continue
			}
			if !ok {
				r.markLost()
				r.stop()
				return
			}
		}
	}
}

// markLost records that the run is no longer this executor's.
func (r *leaseReporter) markLost() {
	r.mu.Lock()
	r.lostTo = true
	r.mu.Unlock()
}

// lost reports whether the run was taken away from this executor.
func (r *leaseReporter) lost() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lostTo
}

// lastProgress returns the last progress the handler reported.
func (r *leaseReporter) lastProgress() json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, err := json.Marshal(r.last)
	if err != nil {
		return nil
	}
	return raw
}

// lastCheckpoint returns the last checkpoint the handler reported, nil when
// it never reported one.
func (r *leaseReporter) lastCheckpoint() json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.checkpoint) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), r.checkpoint...)
}

// resultHasMore reports whether a handler result asks for one more run: the
// quote loader sets has_more when it stopped before the instrument list ended.
func resultHasMore(result json.RawMessage) bool {
	var view struct {
		HasMore bool `json:"has_more"`
	}
	return json.Unmarshal(result, &view) == nil && view.HasMore
}

// checkpointSet reports whether a checkpoint carries a resume point rather
// than the {} a finished pass leaves.
func checkpointSet(checkpoint json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(checkpoint, &fields) != nil {
		return false
	}
	return len(fields) > 0
}

// sameCheckpoint compares two checkpoints by value: the jsonb column
// reformats what the handler wrote, so a byte compare would call every
// resumed cursor new and let a stuck run requeue itself forever.
func sameCheckpoint(left, right json.RawMessage) bool {
	var a, b any
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

func ptr[T any](value T) *T { return &value }

func rawOrEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	return raw
}

func errorDetails(fields map[string]any) json.RawMessage {
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return raw
}
