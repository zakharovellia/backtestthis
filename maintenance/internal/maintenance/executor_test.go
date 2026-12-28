package maintenance_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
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

	// finishSeen and finishGate let a shutdown test hold the outcome write
	// open: FinishRun reports entry, then blocks until the gate closes.
	finishSeen chan struct{}
	finishGate chan struct{}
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

func (f *fakeStore) ClaimNextRun(_ context.Context, workerID string, lease time.Duration, skipTypes []string) (scheduler.ClaimedRun, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for i := range f.runs {
		run := &f.runs[i]
		if run.Status != scheduler.RunPending {
			continue
		}
		job := f.jobByID(run.JobID)
		if slices.Contains(skipTypes, job.JobType) {
			continue
		}
		run.Status = scheduler.RunRunning
		run.WorkerID = &workerID
		run.StartedAt = &now
		run.HeartbeatAt = &now
		leaseUntil := now.Add(lease)
		run.LeaseUntil = &leaseUntil
		return scheduler.ClaimedRun{Run: *run, Job: job}, true, nil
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
	if f.finishSeen != nil {
		select {
		case f.finishSeen <- struct{}{}:
		default:
		}
	}
	if f.finishGate != nil {
		<-f.finishGate
	}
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
		if (outcome.Status == scheduler.RunSuccess || outcome.Status == scheduler.RunTimeout) && len(outcome.ContinuationCheckpoint) > 0 {
			active := false
			for _, other := range f.runs {
				if other.JobID == run.JobID && (other.Status == scheduler.RunPending || other.Status == scheduler.RunRunning) {
					active = true
					break
				}
			}
			if !active {
				f.runs = append(f.runs, scheduler.Run{
					ID: uuid.New(), JobID: run.JobID, Status: scheduler.RunPending,
					Trigger: scheduler.TriggerContinue, Attempt: 1,
					Checkpoint: append(json.RawMessage(nil), outcome.ContinuationCheckpoint...),
					CreatedAt:  now,
				})
			}
		}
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

// snapshot copies the run rows under the lock, so a test can assert over the
// whole queue while the executor keeps mutating it.
func (f *fakeStore) snapshot() []scheduler.Run {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scheduler.Run(nil), f.runs...)
}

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
	if result["has_more"] != false {
		t.Errorf("result has_more %v, want false after a finished pass", result["has_more"])
	}
	var checkpoint map[string]any
	if err := json.Unmarshal(got.Checkpoint, &checkpoint); err != nil {
		t.Fatalf("checkpoint %s: %v", got.Checkpoint, err)
	}
	if len(checkpoint) != 0 {
		t.Errorf("checkpoint %s, want a cleared cursor after a finished pass", got.Checkpoint)
	}
	if result["candles_loaded"] != float64(6) {
		t.Errorf("result candles_loaded %v, want the six candles the loader stored", result["candles_loaded"])
	}
	if progress.CandlesLoaded != 6 {
		t.Errorf("progress candles_loaded %d, want the stored page count", progress.CandlesLoaded)
	}
}

func TestExecutorQueuesTheNextRunForAnUnfinishedLoad(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	cursor := json.RawMessage(`{"symbol":"BBB","bars":{"tf":"1min","to":42}}`)
	seen := make(chan json.RawMessage, 2)
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(_ context.Context, job maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
			seen <- append(json.RawMessage(nil), job.Checkpoint...)
			if len(job.Checkpoint) > 2 {
				// The continuation resumes from the queued cursor and finishes.
				report.Report(maintenance.Progress{TotalInstruments: 2, ProcessedInstruments: 2}, json.RawMessage(`{}`))
				return json.RawMessage(`{"has_more":false}`), nil
			}
			report.Report(maintenance.Progress{
				TotalInstruments: 2, ProcessedInstruments: 1, CurrentSymbol: "BBB",
			}, cursor)
			return json.RawMessage(`{"has_more":true}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "the continuation run to finish", func() bool {
		runs := store.snapshot()
		return len(runs) == 2 && runs[0].FinishedAt != nil && runs[1].FinishedAt != nil
	})
	runs := store.snapshot()
	if runs[0].Status != scheduler.RunSuccess {
		t.Fatalf("first run status %q (error: %v), want success", runs[0].Status, runs[0].Error)
	}
	if runs[0].Checkpoint == nil || string(runs[0].Checkpoint) == `{}` {
		t.Errorf("first run checkpoint %s, want the unfinished cursor kept", runs[0].Checkpoint)
	}
	if runs[1].Trigger != scheduler.TriggerContinue {
		t.Errorf("second run trigger %q, want %q", runs[1].Trigger, scheduler.TriggerContinue)
	}
	if runs[1].Status != scheduler.RunSuccess {
		t.Fatalf("second run status %q (error: %v), want success", runs[1].Status, runs[1].Error)
	}
	firstCheckpoint := <-seen
	if string(firstCheckpoint) != `{}` {
		t.Errorf("first run checkpoint %s, want the empty default", firstCheckpoint)
	}
	resumed := <-seen
	if !strings.Contains(string(resumed), `"symbol":"BBB"`) {
		t.Errorf("continuation checkpoint %s, want the queued cursor", resumed)
	}
	time.Sleep(60 * time.Millisecond)
	if got := len(store.snapshot()); got != 2 {
		t.Errorf("%d runs, want the chain to stop after the finished pass", got)
	}
}

func TestExecutorStopsARunThatAsksToContinueWithoutProgress(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	cursor := json.RawMessage(`{"symbol":"BBB","bars":{"tf":"1min","to":42}}`)
	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1, Checkpoint: cursor})
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(_ context.Context, _ maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
			report.Report(maintenance.Progress{TotalInstruments: 2, ProcessedInstruments: 1}, cursor)
			return json.RawMessage(`{"has_more":true}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "the stuck run to finish", func() bool {
		got, _ := store.run(run.ID)
		return got.FinishedAt != nil
	})
	time.Sleep(60 * time.Millisecond)
	if got := len(store.snapshot()); got != 1 {
		t.Errorf("%d runs, want no continuation when the cursor did not move", got)
	}
}

func TestExecutorContinuesARunCutShortByTimeout(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
	store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	cursor := json.RawMessage(`{"symbol":"BBB","bars":{"tf":"1min","to":42}}`)
	calls := 0
	handler := &recorderHandler{code: scheduler.QuoteBybit,
		run: func(_ context.Context, _ maintenance.JobContext, report maintenance.Reporter) (json.RawMessage, error) {
			calls++
			if calls == 1 {
				report.Report(maintenance.Progress{TotalInstruments: 2, ProcessedInstruments: 1}, cursor)
				return nil, context.DeadlineExceeded
			}
			report.Report(maintenance.Progress{TotalInstruments: 2, ProcessedInstruments: 2}, json.RawMessage(`{}`))
			return json.RawMessage(`{"has_more":false}`), nil
		}}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub, maintenance.NewRegistry(handler),
		maintenance.Config{Poll: 20 * time.Millisecond, Lease: 5 * time.Second})
	defer cancel()

	waitFor(t, "the continuation after the timeout to finish", func() bool {
		runs := store.snapshot()
		return len(runs) == 2 && runs[1].FinishedAt != nil
	})
	runs := store.snapshot()
	if runs[0].Status != scheduler.RunTimeout {
		t.Fatalf("first run status %q (error: %v), want timeout", runs[0].Status, runs[0].Error)
	}
	if runs[1].Trigger != scheduler.TriggerContinue || runs[1].Status != scheduler.RunSuccess {
		t.Errorf("second run trigger %q status %q, want a successful continuation",
			runs[1].Trigger, runs[1].Status)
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
	time.Sleep(200 * time.Millisecond)
	got, _ := store.run(run.ID)
	if got.FinishedAt != nil {
		t.Errorf("a stolen run was finished by the losing executor: %q", got.Status)
	}
}

func TestExecutorWakesOnSignalPromptly(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteFinam))
	sub := newFakeSub()
	_, cancel := runExecutor(t, store, sub,
		maintenance.NewRegistry(fakeQuoteLoaders()...),
		maintenance.Config{Poll: time.Minute, Lease: 5 * time.Second, WorkerID: "waker"})
	defer cancel()
	<-sub.seen

	run := store.insertRun(scheduler.Run{JobID: store.jobs[0].ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	sub.signal()
	waitFor(t, "the run to be claimed after a wake-up", func() bool {
		got, _ := store.run(run.ID)
		return got.StartedAt != nil
	})
}

func TestExecutorRunsDifferentTypesConcurrently(t *testing.T) {
	store := newFakeStore()
	finam := store.insertJob(quoteJob(scheduler.QuoteFinam))
	bybit := store.insertJob(quoteJob(scheduler.QuoteBybit))
	firstFinam := store.insertRun(scheduler.Run{JobID: finam.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	secondFinam := store.insertRun(scheduler.Run{JobID: finam.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	bybitRun := store.insertRun(scheduler.Run{JobID: bybit.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})

	entered := make(chan string, 2)
	release := make(chan struct{})
	blocking := func(code string) maintenance.Handler {
		return &recorderHandler{code: code,
			run: func(ctx context.Context, _ maintenance.JobContext, _ maintenance.Reporter) (json.RawMessage, error) {
				select {
				case entered <- code:
				default:
				}
				select {
				case <-release:
					return json.RawMessage(`{}`), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
	}
	sub := newFakeSub()
	sub.signal()
	_, cancel := runExecutor(t, store, sub,
		maintenance.NewRegistry(blocking(scheduler.QuoteFinam), blocking(scheduler.QuoteBybit)),
		maintenance.Config{Poll: time.Minute, Lease: 5 * time.Second, WorkerID: "parallel"})
	defer cancel()

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case code := <-entered:
			seen[code] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only %v entered Run, want finam and bybit together", seen)
		}
	}
	if !seen[scheduler.QuoteFinam] || !seen[scheduler.QuoteBybit] {
		t.Fatalf("entered %v, want finam and bybit together", seen)
	}

	active, _ := store.run(firstFinam.ID)
	if active.Status != scheduler.RunRunning || active.LeaseUntil == nil {
		t.Fatalf("first finam run %+v, want it running under a lease", active)
	}
	waiting, _ := store.run(secondFinam.ID)
	if waiting.Status != scheduler.RunPending || waiting.LeaseUntil != nil || waiting.WorkerID != nil {
		t.Errorf("second finam run %+v, want it pending without a lease while the type is busy", waiting)
	}

	close(release)
	waitFor(t, "the queued finam run to start after the first finished", func() bool {
		got, _ := store.run(secondFinam.ID)
		return got.FinishedAt != nil
	})
	for what, id := range map[string]uuid.UUID{
		"first finam":  firstFinam.ID,
		"bybit":        bybitRun.ID,
		"second finam": secondFinam.ID,
	} {
		got, _ := store.run(id)
		if got.Status != scheduler.RunSuccess {
			t.Errorf("%s run status %q (error: %v), want success", what, got.Status, got.Error)
		}
	}
}

func TestExecutorWaitsForInFlightFinishOnShutdown(t *testing.T) {
	store := newFakeStore()
	job := store.insertJob(quoteJob(scheduler.QuoteFinam))
	run := store.insertRun(scheduler.Run{JobID: job.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	entered := make(chan struct{})
	handler := &recorderHandler{code: scheduler.QuoteFinam,
		run: func(ctx context.Context, _ maintenance.JobContext, _ maintenance.Reporter) (json.RawMessage, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
	store.finishSeen = make(chan struct{}, 1)
	store.finishGate = make(chan struct{})
	executor := maintenance.NewExecutor(store, newFakeSub(), maintenance.NewRegistry(handler),
		maintenance.Config{Poll: time.Minute, Lease: 5 * time.Second, WorkerID: "drain"})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- executor.Run(ctx) }()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never entered Run")
	}
	cancel()
	select {
	case <-store.finishSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("FinishRun was never called for the interrupted run")
	}
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) while FinishRun was still in flight", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(store.finishGate)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("executor did not stop on cancellation")
	}
	got, _ := store.run(run.ID)
	if got.FinishedAt == nil {
		t.Fatal("Run returned before FinishRun recorded the interrupted run")
	}
	if got.LeaseUntil != nil {
		t.Errorf("lease %v, want it cleared by FinishRun", got.LeaseUntil)
	}
}

func TestExecutorRecoversStaleLeaseAndReruns(t *testing.T) {
	store := newFakeStore()
	store.insertJob(quoteJob(scheduler.QuoteBybit))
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
