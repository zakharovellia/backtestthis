package maintenance_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenance"
)

// fakeStore is an in-memory scheduler.ExecutorStore with the concurrency of
// the real one: claims take a lease, a lost lease is recoverable, and writes
// from an executor that no longer owns the run are refused.
type fakeStore struct {
	mu   sync.Mutex
	jobs []scheduler.Job
	runs []scheduler.Run

	// heartbeatErr, when set, makes every heartbeat fail: the executor must
	// keep working and log, not die.
	heartbeatErr error
	// failProgress makes every progress write fail.
	failProgress error
	// stolenAfter, when positive, revokes ownership after that many
	// heartbeats, simulating another executor taking the run over.
	stolenAfter int
	heartbeats  int
}

func newFakeStore() *fakeStore { return &fakeStore{} }

func (f *fakeStore) insertJob(job scheduler.Job) scheduler.Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	if job.ID == uuid.Nil {
		job.ID = uuid.New()
	}
	f.jobs = append(f.jobs, job)
	return job
}

func (f *fakeStore) insertRun(run scheduler.Run) scheduler.Run {
	f.mu.Lock()
	defer f.mu.Unlock()
	if run.ID == uuid.Nil {
		run.ID = uuid.New()
	}
	run.CreatedAt = time.Now().UTC()
	f.runs = append(f.runs, run)
	return run
}

func (f *fakeStore) run(id uuid.UUID) (scheduler.Run, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.runs {
		if r.ID == id {
			return r, true
		}
	}
	return scheduler.Run{}, false
}

// --- Store surface the executor uses -------------------------------------

func (f *fakeStore) EnqueueDueRuns(_ context.Context, now time.Time) ([]scheduler.Job, error) {
	return nil, nil
}

func (f *fakeStore) RecoverStaleRuns(_ context.Context) (scheduler.Recovery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	recovery := scheduler.Recovery{}
	now := time.Now()
	for i := range f.runs {
		run := &f.runs[i]
		if run.Status != scheduler.RunRunning || run.LeaseUntil == nil || run.LeaseUntil.After(now) {
			continue
		}
		if run.Attempt >= f.jobByID(run.JobID).MaxAttempts {
			message := "аренда прогона истекла, попытки исчерпаны"
			run.Status = scheduler.RunError
			run.Error = &message
			run.ErrorDetails = json.RawMessage(`{"code":"attempts_exhausted"}`)
			run.FinishedAt = &now
			run.LeaseUntil = nil
			recovery.Exhausted++
			continue
		}
		run.Status = scheduler.RunPending
		run.WorkerID = nil
		run.LeaseUntil = nil
		run.HeartbeatAt = nil
		run.Attempt++
		recovery.Requeued++
	}
	return recovery, nil
}

func (f *fakeStore) ClaimNextRun(_ context.Context, workerID string, lease time.Duration) (scheduler.ClaimedRun, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for i := range f.runs {
		run := &f.runs[i]
		if run.Status != scheduler.RunPending {
			continue
		}
		run.Status = scheduler.RunRunning
		run.WorkerID = &workerID
		run.StartedAt = &now
		run.HeartbeatAt = &now
		leaseUntil := now.Add(lease)
		run.LeaseUntil = &leaseUntil
		return scheduler.ClaimedRun{Run: *run, Job: f.jobByID(run.JobID)}, true, nil
	}
	return scheduler.ClaimedRun{}, false, nil
}

func (f *fakeStore) Heartbeat(_ context.Context, runID uuid.UUID, workerID string, lease time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.heartbeatErr != nil {
		return false, f.heartbeatErr
	}
	f.heartbeats++
	if f.stolenAfter > 0 && f.heartbeats > f.stolenAfter {
		return false, nil
	}
	for i := range f.runs {
		run := &f.runs[i]
		if run.ID != runID || run.Status != scheduler.RunRunning || run.WorkerID == nil || *run.WorkerID != workerID {
			continue
		}
		now := time.Now()
		leaseUntil := now.Add(lease)
		run.HeartbeatAt = &now
		run.LeaseUntil = &leaseUntil
		return true, nil
	}
	return false, nil
}

func (f *fakeStore) SaveProgress(_ context.Context, runID uuid.UUID, workerID string, lease time.Duration, update scheduler.ProgressUpdate) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failProgress != nil {
		return false, f.failProgress
	}
	for i := range f.runs {
		run := &f.runs[i]
		if run.ID != runID || run.Status != scheduler.RunRunning || run.WorkerID == nil || *run.WorkerID != workerID {
			continue
		}
		now := time.Now()
		leaseUntil := now.Add(lease)
		run.HeartbeatAt = &now
		run.LeaseUntil = &leaseUntil
		run.Progress = update.Progress
		if len(update.Checkpoint) > 0 {
			run.Checkpoint = update.Checkpoint
		}
		return true, nil
	}
	return false, nil
}

func (f *fakeStore) FinishRun(_ context.Context, runID uuid.UUID, workerID string, outcome scheduler.RunOutcome) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.runs {
		run := &f.runs[i]
		if run.ID != runID || run.Status != scheduler.RunRunning || run.WorkerID == nil || *run.WorkerID != workerID {
			continue
		}
		now := time.Now()
		run.Status = outcome.Status
		run.Result = outcome.Result
		run.Progress = outcome.Progress
		run.Error = outcome.Error
		run.ErrorDetails = outcome.ErrorDetails
		run.FinishedAt = &now
		run.LeaseUntil = nil
		return true, nil
	}
	return false, nil
}

func (f *fakeStore) jobByID(id uuid.UUID) scheduler.Job {
	for _, job := range f.jobs {
		if job.ID == id {
			return job
		}
	}
	return scheduler.Job{}
}

// --- Wake-up subscriber ---------------------------------------------------

// fakeSub is a hand-driven wake-up stream: Wait blocks like the Redis read
// until the test calls signal, a scripted error is due, or the poll timeout
// passes.
type fakeSub struct {
	mu    sync.Mutex
	errs  []error
	calls int
	wake  chan struct{}
	seen  chan struct{}
}

func newFakeSub() *fakeSub {
	return &fakeSub{wake: make(chan struct{}, 8), seen: make(chan struct{}, 64)}
}

// signal delivers one wake-up to the next blocked Wait.
func (s *fakeSub) signal() { s.wake <- struct{}{} }

func (s *fakeSub) Wait(ctx context.Context, timeout time.Duration) (bool, error) {
	s.mu.Lock()
	index := s.calls
	s.calls++
	var err error
	if index < len(s.errs) {
		err = s.errs[index]
	}
	s.mu.Unlock()
	select {
	case s.seen <- struct{}{}:
	default:
	}
	if err != nil {
		return false, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, nil
	case <-s.wake:
		return true, nil
	case <-timer.C:
		return false, nil
	}
}

func (s *fakeSub) callsSeen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// --- Handlers used by the tests ------------------------------------------

// recorderHandler is a Handler whose Run is scripted, so a test can make it
// report progress, fail, block, or observe cancellation.
type recorderHandler struct {
	code string
	run  func(ctx context.Context, job maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error)
}

func (h *recorderHandler) Type() string { return h.code }

func (h *recorderHandler) Run(ctx context.Context, job maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
	return h.run(ctx, job, report)
}

// quoteJob builds an enabled quote job of the given type.
func quoteJob(code string) scheduler.Job {
	return scheduler.Job{
		Name:           code,
		JobType:        code,
		Enabled:        true,
		ScheduleKind:   scheduler.KindInterval,
		TimeoutSeconds: 30,
		MaxAttempts:    3,
		OverlapPolicy:  scheduler.PolicyForbid,
		MisfirePolicy:  scheduler.MisfireSkip,
		Params:         json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":30}`),
	}
}

func runExecutor(t *testing.T, store *fakeStore, sub *fakeSub, registry *maintenance.Registry, cfg maintenance.Config) (*maintenance.Executor, context.CancelFunc) {
	t.Helper()
	executor := maintenance.NewExecutor(store, sub, registry, cfg)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- executor.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("executor returned %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("executor did not stop")
		}
	})
	return executor, cancel
}

// waitFor polls condition until it holds or the deadline passes.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRegistryRejectsUnknownAndDuplicateTypes(t *testing.T) {
	handler := &recorderHandler{code: scheduler.QuoteFinam, run: func(context.Context, maintenance.JobContext, maintenance.Reporter) (json.RawMessage, error) {
		return nil, nil
	}}
	registry := maintenance.NewRegistry(handler)
	if _, ok := registry.Handler(scheduler.QuoteFinam); !ok {
		t.Fatal("registered handler not resolved")
	}
	if _, ok := registry.Handler(scheduler.QuoteBybit); ok {
		t.Error("unregistered handler resolved")
	}

	for name, handlers := range map[string][]maintenance.Handler{
		"duplicate":    {handler, handler},
		"empty type":   {&recorderHandler{code: ""}},
		"unknown type": {&recorderHandler{code: "quotes.unknown"}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("registry accepted the handlers")
				}
			}()
			maintenance.NewRegistry(handlers...)
		})
	}
}

func TestQuoteHandlersCoverQuoteTypes(t *testing.T) {
	registry := maintenance.NewRegistry(fakeQuoteLoaders()...)
	for _, code := range []string{scheduler.QuoteFinam, scheduler.QuoteBybit, scheduler.QuoteHyperliquid} {
		if _, ok := registry.Handler(code); !ok {
			t.Errorf("handler for %s missing", code)
		}
	}
}

func TestQuoteHandlerReportsProgressAndFinishes(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(fakeQuoteLoaders()...),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second, WorkerID: "worker-1"})
	defer cancel()

	waitFor(t, "the run to finish", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunSuccess {
		t.Fatalf("status %q, want success (error: %v)", got.Status, got.Error)
	}
	if got.WorkerID == nil || *got.WorkerID != "worker-1" {
		t.Errorf("worker_id %v", got.WorkerID)
	}
	var progress maintenance.Progress
	if err := json.Unmarshal(got.Progress, &progress); err != nil {
		t.Fatalf("progress %s: %v", got.Progress, err)
	}
	if progress.TotalInstruments == 0 || progress.ProcessedInstruments != progress.TotalInstruments {
		t.Errorf("progress %+v", progress)
	}
	var result map[string]any
	if err := json.Unmarshal(got.Result, &result); err != nil {
		t.Fatalf("result %s: %v", got.Result, err)
	}
	if result["provider"] != "bybit" {
		t.Errorf("result provider %v", result["provider"])
	}
	// The pass finished, so the checkpoint is cleared: the next run starts from
	// the head of the instrument list instead of skipping the whole queue.
	var checkpoint map[string]any
	if err := json.Unmarshal(got.Checkpoint, &checkpoint); err != nil {
		t.Fatalf("checkpoint %s: %v", got.Checkpoint, err)
	}
	if len(checkpoint) != 0 {
		t.Errorf("checkpoint %s, want a cleared cursor after a finished pass", got.Checkpoint)
	}
	// The fake loader stores one page per instrument, and the empty job params
	// walk its whole two-instrument catalog.
	if result["candles_loaded"] != float64(6) {
		t.Errorf("result candles_loaded %v, want the six candles the loader stored", result["candles_loaded"])
	}
	if progress.CandlesLoaded != 6 {
		t.Errorf("progress candles_loaded %d, want the stored page count", progress.CandlesLoaded)
	}
}

func TestExecutorRecordsHandlerFailure(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteFinam))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	handler := &recorderHandler{code: scheduler.QuoteFinam,
		run: func(context.Context, maintenance.JobContext, maintenance.Reporter) (json.RawMessage, error) {
			return nil, errors.New("биржа недоступна")
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "the failed run to be recorded", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunError {
		t.Fatalf("status %q, want error", got.Status)
	}
	if got.Error == nil || *got.Error != "биржа недоступна" {
		t.Errorf("error %v", got.Error)
	}
	var details map[string]any
	if err := json.Unmarshal(got.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", got.ErrorDetails, err)
	}
	if details["code"] != "handler_failed" || details["job_type"] != scheduler.QuoteFinam {
		t.Errorf("error_details %v", details)
	}
}

func TestExecutorIsolatesHandlerPanicAndKeepsGoing(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	panicking := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	next := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	var calls atomic.Int32
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(context.Context, maintenance.JobContext, maintenance.Reporter) (json.RawMessage, error) {
			if calls.Add(1) == 1 {
				panic("boom")
			}
			return json.RawMessage(`{"ok":true}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "both queued runs to finish", func() bool {
		first, _ := store.run(panicking.ID)
		second, _ := store.run(next.ID)
		return first.FinishedAt != nil && second.FinishedAt != nil
	})
	first, _ := store.run(panicking.ID)
	if first.Status != scheduler.RunError {
		t.Fatalf("panic status %q, want error", first.Status)
	}
	var details map[string]any
	if err := json.Unmarshal(first.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", first.ErrorDetails, err)
	}
	if details["code"] != "handler_panic" {
		t.Errorf("error_details %v, want the panic named", details)
	}
	second, _ := store.run(next.ID)
	if second.Status != scheduler.RunSuccess {
		t.Errorf("next run status %q, want the executor to keep going", second.Status)
	}
}

func TestExecutorFailsRunWithNoHandler(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteHyperliquid))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "the unrunnable hook to be failed", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunError {
		t.Fatalf("status %q, want error", got.Status)
	}
	var details map[string]any
	if err := json.Unmarshal(got.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", got.ErrorDetails, err)
	}
	if details["code"] != "handler_missing" {
		t.Errorf("error_details %v", details)
	}
}

func TestHandlerSeesRecordedCheckpoint(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	store.insertRun(scheduler.Run{
		JobID: store.jobs[0].ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: 2,
		Checkpoint: json.RawMessage(`{"processed":2,"candles":10}`),
	})
	seen := make(chan json.RawMessage, 1)
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(_ context.Context, job maintenance.JobContext, _ maintenance.Reporter) (json.RawMessage, error) {
			seen <- job.Checkpoint
			return json.RawMessage(`{}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	select {
	case checkpoint := <-seen:
		if string(checkpoint) != `{"processed":2,"candles":10}` {
			t.Errorf("checkpoint %s, want the stored cursor", checkpoint)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler never ran")
	}
}

func TestExecutorStopsHandlerWhenRunIsCancelled(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteFinam))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	// The handler blocks until its report says the run is gone, which happens
	// once the run row is cancelled underneath the executor.
	handler := &recorderHandler{code: scheduler.QuoteFinam,
		run: func(ctx context.Context, _ maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if report.Cancelled() {
					return nil, context.Canceled
				}
				report.Report(maintenance.Progress{Message: "working"}, nil)
				time.Sleep(10 * time.Millisecond)
			}
			return nil, errors.New("never cancelled")
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 500 * time.Millisecond, Heartbeat: 20 * time.Millisecond})
	defer cancel()

	waitFor(t, "the handler to report progress", func() bool {
		got, _ := store.run(run.ID)
		return got.Status == scheduler.RunRunning
	})
	store.mu.Lock()
	for i := range store.runs {
		if store.runs[i].ID == run.ID {
			store.runs[i].Status = scheduler.RunCancelled
		}
	}
	store.mu.Unlock()

	waitFor(t, "the executor to notice the cancellation", func() bool {
		got, _ := store.run(run.ID)
		return got.Status == scheduler.RunCancelled
	})
	// The executor must not overwrite the cancellation with a timeout.
	time.Sleep(50 * time.Millisecond)
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunCancelled {
		t.Errorf("status %q, want the cancelled run untouched", got.Status)
	}
}

func TestExecutorKeepsRunningWhenHeartbeatFails(t *testing.T) {
	store := newFakeStore()
	store.heartbeatErr = errors.New("redis down")
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(context.Context, maintenance.JobContext, maintenance.Reporter) (json.RawMessage, error) {
			time.Sleep(80 * time.Millisecond)
			return json.RawMessage(`{"ok":true}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: time.Second, Heartbeat: 10 * time.Millisecond})
	defer cancel()

	waitFor(t, "the run to finish despite the failing heartbeat", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunSuccess {
		t.Errorf("status %q, want success", got.Status)
	}
}

func TestExecutorStopsWhenLeaseIsStolen(t *testing.T) {
	store := newFakeStore()
	store.stolenAfter = 1
	store.insertJob(quoteJob(scheduler.QuoteHyperliquid))
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	handler := &recorderHandler{code: scheduler.QuoteHyperliquid,
		run: func(ctx context.Context, _ maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return nil, errors.New("lease loss was not noticed")
			}
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: time.Minute, Heartbeat: 10 * time.Millisecond})
	defer cancel()

	waitFor(t, "the executor to lose the lease and stop", func() bool {
		got, _ := store.run(run.ID)
		return got.StartedAt != nil
	})
	// Give the executor time to observe the loss and stop the handler.
	time.Sleep(200 * time.Millisecond)
	got, _ := store.run(run.ID)
	if got.FinishedAt != nil {
		t.Errorf("a stolen run was finished by the losing executor: %q", got.Status)
	}
}

func TestExecutorWakesOnSignalPromptly(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteFinam))
	// The run is inserted while the executor is already running, so only the
	// wake-up can start it: the poll timeout is a minute.
	sub := newFakeSub()
	_, cancel := runExecutor(t, store, sub,
		maintenance.NewRegistry(fakeQuoteLoaders()...),
		maintenance.Config{Poll: time.Minute, Lease: 5 * time.Second, WorkerID: "waker"})
	defer cancel()
	// The executor is now blocked on a one-minute poll: only a wake-up can
	// make it see the run inserted below.
	<-sub.seen

	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	sub.signal()
	waitFor(t, "the run to be claimed after a wake-up", func() bool {
		got, _ := store.run(run.ID)
		return got.StartedAt != nil
	})
}

func TestExecutorRecoversStaleLeaseAndReruns(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	// A run left running by a container that died: its lease is in the past.
	dead := time.Now().Add(-time.Minute)
	worker := "dead-worker"
	run := store.insertRun(scheduler.Run{
		JobID: store.jobs[0].ID, Status: scheduler.RunRunning, Trigger: scheduler.TriggerSchedule, Attempt: 1,
		StartedAt: &dead, WorkerID: &worker, LeaseUntil: &dead, HeartbeatAt: &dead,
		Checkpoint: json.RawMessage(`{"processed":1,"candles":5}`),
	})
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(_ context.Context, job maintenance.JobContext, _ maintenance.Reporter) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"resumed_from": job.Checkpoint})
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second, WorkerID: "recoverer"})
	defer cancel()

	waitFor(t, "the stale run to be recovered and rerun", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	got, _ := store.run(run.ID)
	if got.Status != scheduler.RunSuccess {
		t.Fatalf("status %q, want success", got.Status)
	}
	if got.Attempt != 2 {
		t.Errorf("attempt %d, want the recovery to bump it", got.Attempt)
	}
	if got.WorkerID == nil || *got.WorkerID != "recoverer" {
		t.Errorf("worker_id %v, want the recovering worker", got.WorkerID)
	}
}

func TestExecutorExhaustsStaleRunAttempts(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	// A run whose container died on its last attempt: recovery must fail it
	// instead of requeuing it forever.
	dead := time.Now().Add(-time.Minute)
	worker := "dead-worker"
	run := store.insertRun(scheduler.Run{
		JobID: store.jobs[0].ID, Status: scheduler.RunRunning, Trigger: scheduler.TriggerSchedule,
		Attempt: 3, StartedAt: &dead, WorkerID: &worker, LeaseUntil: &dead, HeartbeatAt: &dead,
	})
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second, WorkerID: "recoverer"})
	defer cancel()

	waitFor(t, "the exhausted run to fail", func() bool {
		got, _ := store.run(run.ID)
		return got.Status == scheduler.RunError
	})
	got, _ := store.run(run.ID)
	if got.FinishedAt == nil {
		t.Error("an exhausted run has no finished_at")
	}
	if got.Attempt != 3 {
		t.Errorf("attempt %d, want it spent", got.Attempt)
	}
	var details map[string]any
	if err := json.Unmarshal(got.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", got.ErrorDetails, err)
	}
	if details["code"] != "attempts_exhausted" {
		t.Errorf("error_details %v, want the exhausted attempt named", details)
	}
}

func TestExecutorSurvivesWakeUpErrors(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteFinam))
	sub := newFakeSub()
	sub.errs = []error{errors.New("redis down")}
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(fakeQuoteLoaders()...),
		maintenance.Config{Poll: 10 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	<-sub.seen
	waitFor(t, "the loop to retry after a failed wait", func() bool { return sub.callsSeen() >= 2 })
}

func TestExecutorShutsDownPromptly(t *testing.T) {
	store := newFakeStore()
	executor := maintenance.NewExecutor(store, newFakeSub(), maintenance.NewRegistry(), maintenance.Config{Poll: time.Minute})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- executor.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not stop on cancellation")
	}
}

func TestExecutorGeneratesWorkerIDAndDefaults(t *testing.T) {
	executor := maintenance.NewExecutor(newFakeStore(), nil, maintenance.NewRegistry(), maintenance.Config{})
	if len(executor.WorkerID()) < len("maintenance-")+1 {
		t.Errorf("worker id %q", executor.WorkerID())
	}
}
