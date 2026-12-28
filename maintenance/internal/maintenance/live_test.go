package maintenance_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenance"
)

// liveEnv is a real PostgreSQL and Redis for the end-to-end executor tests.
// Both are optional: without TEST_DATABASE_URL and TEST_REDIS_URL the tests
// skip, so the unit suite still runs anywhere.
type liveEnv struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
}

func newLiveEnv(t *testing.T) *liveEnv {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	redisURL := os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL or TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Skipf("cannot parse TEST_DATABASE_URL: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Skipf("cannot connect to TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE scheduled_jobs, job_runs`); err != nil {
		t.Skipf("scheduler tables are missing: %v", err)
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Skipf("cannot parse TEST_REDIS_URL: %v", err)
	}
	rdb := redis.NewClient(options)
	t.Cleanup(func() { rdb.Close() })
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("cannot reach TEST_REDIS_URL: %v", err)
	}
	if err := rdb.Del(ctx, scheduler.WakeStream).Err(); err != nil {
		t.Fatalf("reset wake stream: %v", err)
	}
	return &liveEnv{pool: pool, rdb: rdb}
}

// startExecutor runs the real executor loop over the real Redis subscriber
// and the real PostgreSQL store, and stops it on cleanup.
func (l *liveEnv) startExecutor(t *testing.T, workerID string, poll time.Duration) *maintenance.Executor {
	t.Helper()
	return l.startExecutorWith(t, workerID, poll, maintenance.NewRegistry(fakeQuoteLoaders()...))
}

// startExecutorWith runs the executor loop over a registry the caller built, so a
// test can drive the real exchange loaders instead of the fakes.
func (l *liveEnv) startExecutorWith(t *testing.T, workerID string, poll time.Duration,
	registry *maintenance.Registry) *maintenance.Executor {
	t.Helper()
	executor := maintenance.NewExecutor(
		scheduler.NewPgStore(l.pool),
		scheduler.NewRedisSubscriber(l.rdb),
		registry,
		maintenance.Config{
			WorkerID:  workerID,
			Poll:      poll,
			Lease:     30 * time.Second,
			Heartbeat: 5 * time.Second,
		})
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
	return executor
}

func TestLiveWakeUpStartsAManuallyTriggeredRun(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	seconds := 3600
	later := time.Now().UTC().Add(time.Hour)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live bybit", JobType: scheduler.QuoteBybit, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":["BTCUSDT"],"depth_mode":"days","depth_days":7}`),
		NextRunAt: &later,
	})
	if err != nil {
		t.Fatal(err)
	}

	env.startExecutor(t, "live-worker", time.Minute)
	time.Sleep(50 * time.Millisecond)

	// The API path: insert the pending manual run, then publish the wake-up.
	now := time.Now().UTC()
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual,
		Attempt: 1, ScheduledFor: &now,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := scheduler.NewRedisNotifier(env.rdb).Wake(ctx, "run_triggered:"+scheduler.QuoteBybit); err != nil {
		t.Fatal(err)
	}

	waitForLive(t, "the manually triggered run to finish", func() bool {
		got, err := store.GetRun(ctx, run.ID)
		return err == nil && got.FinishedAt != nil
	})
	finished, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != scheduler.RunSuccess {
		t.Fatalf("status %q (error: %v)", finished.Status, finished.Error)
	}
	if finished.WorkerID == nil || *finished.WorkerID != "live-worker" {
		t.Errorf("worker_id %v", finished.WorkerID)
	}
	var result map[string]any
	if err := json.Unmarshal(finished.Result, &result); err != nil {
		t.Fatalf("result %s: %v", finished.Result, err)
	}
	if result["provider"] != "bybit" || result["instruments"] != float64(1) {
		t.Errorf("result %v, want the requested symbol loaded", result)
	}
	var progress map[string]any
	if err := json.Unmarshal(finished.Progress, &progress); err != nil {
		t.Fatalf("progress %s: %v", finished.Progress, err)
	}
	if progress["processed_instruments"] != float64(1) {
		t.Errorf("progress %v", progress)
	}
}

func TestLiveDueScheduleStartsWithoutASignal(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	seconds := 3600
	due := time.Now().UTC().Add(-time.Minute)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live finam", JobType: scheduler.QuoteFinam, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":30}`),
		NextRunAt: &due,
	})
	if err != nil {
		t.Fatal(err)
	}

	env.startExecutor(t, "due-worker", 100*time.Millisecond)
	waitForLive(t, "the due schedule to fire", func() bool {
		_, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
		return err == nil && total == 1
	})
	runs, _, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if runs[0].Trigger != scheduler.TriggerSchedule {
		t.Errorf("trigger %q, want schedule", runs[0].Trigger)
	}
	waitForLive(t, "the scheduled run to finish", func() bool {
		got, err := store.GetRun(ctx, runs[0].ID)
		return err == nil && got.FinishedAt != nil
	})
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.NextRunAt == nil || !refreshed.NextRunAt.After(time.Now().UTC()) {
		t.Errorf("next_run_at %v, want the slot advanced so the job does not spin", refreshed.NextRunAt)
	}
}

func TestLiveRecoveryOfACrashedRun(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	seconds := 3600
	later := time.Now().UTC().Add(time.Hour)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live hyperliquid", JobType: scheduler.QuoteHyperliquid, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":["ETH"],"depth_mode":"max"}`),
		NextRunAt: &later,
	})
	if err != nil {
		t.Fatal(err)
	}

	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	const deadWorker = "crashed-container"
	if _, ok, err := store.ClaimNextRun(ctx, deadWorker, time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim as the crashed container: ok=%v err=%v", ok, err)
	}
	if ok, err := store.SaveProgress(ctx, run.ID, deadWorker, time.Minute, scheduler.ProgressUpdate{
		Progress:   json.RawMessage(`{"total_instruments":1,"processed_instruments":0}`),
		Checkpoint: json.RawMessage(`{"symbol":"ETH","bars":{"tf":"1min","to":42}}`),
	}); err != nil || !ok {
		t.Fatalf("seed checkpoint ok=%v err=%v", ok, err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE job_runs SET lease_until = now() - interval '1 minute', heartbeat_at = now() - interval '1 minute'
		 WHERE id = $1::uuid`, run.ID.String()); err != nil {
		t.Fatal(err)
	}

	env.startExecutor(t, "healthy-worker", time.Minute)
	waitForLive(t, "the crashed run to be recovered and rerun", func() bool {
		got, err := store.GetRun(ctx, run.ID)
		return err == nil && got.FinishedAt != nil
	})
	recovered, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != scheduler.RunSuccess {
		t.Fatalf("status %q (error: %v)", recovered.Status, recovered.Error)
	}
	if recovered.Attempt != 2 {
		t.Errorf("attempt %d, want the recovery to bump it", recovered.Attempt)
	}
	if recovered.WorkerID == nil || *recovered.WorkerID != "healthy-worker" {
		t.Errorf("worker_id %v, want the recovering container", recovered.WorkerID)
	}
}

func TestLiveUnfinishedRunContinuesByItself(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	svc := scheduler.NewService(store).WithNotifier(scheduler.NewRedisNotifier(env.rdb))
	seconds := 3600
	later := time.Now().UTC().Add(time.Hour)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live inherit", JobType: scheduler.QuoteBybit, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":7}`),
		NextRunAt: &later,
	})
	if err != nil {
		t.Fatal(err)
	}
	loader := newFakeQuoteLoader("bybit", "AAA", "BBB")
	loader.unfinished = 1
	env.startExecutorWith(t, "inherit-worker", time.Minute,
		maintenance.NewRegistry(maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)))

	first, err := svc.RunNow(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitForLive(t, "the continuation run to appear", func() bool {
		_, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
		return err == nil && total == 2
	})
	waitForLive(t, "both runs to finish", func() bool {
		runs, _, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
		return err == nil && len(runs) == 2 && runs[0].FinishedAt != nil && runs[1].FinishedAt != nil
	})
	runs, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("runs %d, want the first run and its one continuation", total)
	}
	var continuation scheduler.Run
	for _, run := range runs {
		if run.ID == first.ID {
			continue
		}
		continuation = run
	}
	if continuation.ID == uuid.Nil {
		t.Fatal("the continuation run is missing from the list")
	}
	finished, err := store.GetRun(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != scheduler.RunSuccess {
		t.Fatalf("first run status %q (error: %v)", finished.Status, finished.Error)
	}
	var cursor map[string]any
	if err := json.Unmarshal(finished.Checkpoint, &cursor); err != nil {
		t.Fatalf("first run checkpoint %s: %v", finished.Checkpoint, err)
	}
	bars, _ := cursor["bars"].(map[string]any)
	if cursor["symbol"] != "AAA" || bars == nil || bars["to"] != float64(42) {
		t.Fatalf("first run checkpoint %s, want the unfinished AAA cursor", finished.Checkpoint)
	}
	if continuation.Trigger != scheduler.TriggerContinue {
		t.Errorf("continuation trigger %q, want %q", continuation.Trigger, scheduler.TriggerContinue)
	}
	if continuation.Status != scheduler.RunSuccess {
		t.Fatalf("continuation status %q (error: %v)", continuation.Status, continuation.Error)
	}
	cursor = nil
	if err := json.Unmarshal(continuation.Checkpoint, &cursor); err != nil {
		t.Fatalf("continuation checkpoint %s: %v", continuation.Checkpoint, err)
	}
	if len(cursor) != 0 {
		t.Errorf("continuation checkpoint %s, want a cleared cursor after the pass", continuation.Checkpoint)
	}
	loaded := loader.loadedSymbols()
	if len(loaded) != 3 || loaded[0] != "AAA" || loaded[1] != "AAA" || loaded[2] != "BBB" {
		t.Fatalf("loaded %v, want the continuation to resume at AAA and then load BBB", loaded)
	}
	time.Sleep(200 * time.Millisecond)
	_, after, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if after != 2 {
		t.Errorf("runs %d, want no run after the finished pass", after)
	}
}

func TestLiveCancelledRunningRunIsNotOverwritten(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	seconds := 3600
	later := time.Now().UTC().Add(time.Hour)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live cancel", JobType: scheduler.QuoteFinam, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":["MOEX/*"],"depth_mode":"days","depth_days":1}`),
		NextRunAt: &later,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CancelRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.NewRedisNotifier(env.rdb).Wake(ctx, "run_cancelled"); err != nil {
		t.Fatal(err)
	}
	env.startExecutor(t, "cancelled-worker", 100*time.Millisecond)
	time.Sleep(300 * time.Millisecond)

	got, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != scheduler.RunCancelled {
		t.Errorf("status %q, want the cancelled run untouched", got.Status)
	}
}

func TestLiveConcurrentExecutorsClaimOnce(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	seconds := 3600
	due := time.Now().UTC().Add(-time.Minute)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "live queue", JobType: scheduler.QuoteBybit, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":["BTCUSDT","ETHUSDT"],"depth_mode":"days","depth_days":7}`),
		NextRunAt: &due,
	})
	if err != nil {
		t.Fatal(err)
	}

	env.startExecutor(t, "container-a", 100*time.Millisecond)
	env.startExecutor(t, "container-b", 100*time.Millisecond)
	waitForLive(t, "the due run to finish", func() bool {
		runs, _, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
		return err == nil && len(runs) == 1 && runs[0].FinishedAt != nil
	})
	runs, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("runs %d, want the slot to have produced exactly one", total)
	}
	if runs[0].Status != scheduler.RunSuccess {
		t.Errorf("status %q (error: %v)", runs[0].Status, runs[0].Error)
	}
}

func TestLiveAPIEndpointsSeeExecutorProgress(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	svc := scheduler.NewService(store).WithNotifier(scheduler.NewRedisNotifier(env.rdb))

	created, err := svc.CreateJob(ctx, scheduler.CreateInput{
		Name: "api bybit", JobType: scheduler.QuoteBybit, ScheduleKind: scheduler.KindInterval,
		IntervalSeconds: optInt(3600),
		Params:          optRaw(`{"symbols":["BTCUSDT"],"depth_mode":"days","depth_days":7}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	triggered, err := svc.RunNow(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	env.startExecutor(t, "api-worker", time.Minute)
	waitForLive(t, "the API-triggered run to finish", func() bool {
		got, err := svc.Run(ctx, triggered.ID)
		return err == nil && got.FinishedAt != nil
	})
	finished, err := svc.Run(ctx, triggered.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != scheduler.RunSuccess {
		t.Fatalf("status %q (error: %v)", finished.Status, finished.Error)
	}
	var progress maintenance.Progress
	if err := json.Unmarshal(finished.Progress, &progress); err != nil {
		t.Fatalf("progress %s: %v", finished.Progress, err)
	}
	if progress.ProcessedInstruments != 1 || progress.TotalInstruments != 1 {
		t.Errorf("progress %+v, want the executor's counters", progress)
	}

	jobs, err := svc.Jobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.ID != created.ID {
			continue
		}
		if job.LastRun == nil || job.LastRun.Status != scheduler.RunSuccess {
			t.Fatalf("last_run %+v", job.LastRun)
		}
		return
	}
	t.Fatal("the created job is missing from the listing")
}

func TestLiveParallelExchangesAndMidRunWake(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	store := scheduler.NewPgStore(env.pool)
	svc := scheduler.NewService(store).WithNotifier(scheduler.NewRedisNotifier(env.rdb))

	codes := []string{scheduler.QuoteBybit, scheduler.QuoteFinam, scheduler.QuoteHyperliquid}
	jobs := map[string]scheduler.Job{}
	seconds := 3600
	later := time.Now().UTC().Add(time.Hour)
	for _, code := range codes {
		job, err := store.InsertJob(ctx, scheduler.Job{
			Name: "parallel " + code, JobType: code, Enabled: true,
			ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
			OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
			TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
			Params:    json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":7}`),
			NextRunAt: &later,
		})
		if err != nil {
			t.Fatal(err)
		}
		jobs[code] = job
	}

	entered := map[string]chan struct{}{
		scheduler.QuoteBybit:       make(chan struct{}, 1),
		scheduler.QuoteFinam:       make(chan struct{}, 1),
		scheduler.QuoteHyperliquid: make(chan struct{}, 1),
	}
	release := make(chan struct{})
	handlers := make([]maintenance.Handler, 0, len(codes))
	for _, code := range codes {
		handlers = append(handlers, &recorderHandler{code: code,
			run: func(ctx context.Context, _ maintenance.JobContext, _ maintenance.Reporter) (json.RawMessage, error) {
				select {
				case entered[code] <- struct{}{}:
				default:
				}
				select {
				case <-release:
					return json.RawMessage(`{"provider":"` + code + `"}`), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}})
	}
	env.startExecutorWith(t, "parallel-worker", time.Minute, maintenance.NewRegistry(handlers...))

	bybitRun, err := svc.RunNow(ctx, jobs[scheduler.QuoteBybit].ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered[scheduler.QuoteBybit]:
	case <-time.After(15 * time.Second):
		t.Fatal("the bybit run never entered its handler")
	}
	running, err := store.GetRun(ctx, bybitRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if running.Status != scheduler.RunRunning {
		t.Fatalf("bybit status %q, want it running while the other exchanges are triggered", running.Status)
	}

	finamRun, err := svc.RunNow(ctx, jobs[scheduler.QuoteFinam].ID)
	if err != nil {
		t.Fatal(err)
	}
	hyperRun, err := svc.RunNow(ctx, jobs[scheduler.QuoteHyperliquid].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := scheduler.NewRedisNotifier(env.rdb).Wake(ctx, "parallel_probe"); err != nil {
		t.Fatal(err)
	}

	runs := map[string]uuid.UUID{
		scheduler.QuoteBybit:       bybitRun.ID,
		scheduler.QuoteFinam:       finamRun.ID,
		scheduler.QuoteHyperliquid: hyperRun.ID,
	}
	for _, code := range []string{scheduler.QuoteFinam, scheduler.QuoteHyperliquid} {
		select {
		case <-entered[code]:
		case <-time.After(15 * time.Second):
			t.Fatalf("the %s run never entered its handler", code)
		}
	}
	for code, runID := range runs {
		got, err := store.GetRun(ctx, runID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != scheduler.RunRunning {
			t.Errorf("%s status %q, want all three running concurrently", code, got.Status)
		}
		if got.WorkerID == nil || *got.WorkerID != "parallel-worker" {
			t.Errorf("%s worker_id %v", code, got.WorkerID)
		}
	}

	close(release)
	waitForLive(t, "all three parallel runs to finish", func() bool {
		for _, runID := range runs {
			got, err := store.GetRun(ctx, runID)
			if err != nil || got.FinishedAt == nil {
				return false
			}
		}
		return true
	})
	for code, runID := range runs {
		got, err := store.GetRun(ctx, runID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != scheduler.RunSuccess {
			t.Errorf("%s status %q (error: %v), want success", code, got.Status, got.Error)
		}
	}
}

// waitForLive polls condition until it holds or the deadline passes.
func waitForLive(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func optInt(value int) scheduler.Optional[int] {
	raw, _ := json.Marshal(value)
	var optional scheduler.Optional[int]
	_ = optional.UnmarshalJSON(raw)
	return optional
}

func optRaw(raw string) scheduler.Optional[json.RawMessage] {
	var optional scheduler.Optional[json.RawMessage]
	_ = optional.UnmarshalJSON([]byte(raw))
	return optional
}
