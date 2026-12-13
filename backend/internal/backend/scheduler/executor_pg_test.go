package scheduler_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// newPgExecutorStore connects like newPgStore but leaves the scheduler tables
// empty for the executor tests, which seed their own rows.
func newPgExecutorStore(t *testing.T) (*scheduler.PgStore, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(url)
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
		t.Skipf("scheduler tables are missing (apply the migrations): %v", err)
	}
	return scheduler.NewPgStore(pool), pool
}

// seedDueJob stores an enabled interval job that is due now.
func seedDueJob(t *testing.T, store *scheduler.PgStore, name, jobType string) scheduler.Job {
	t.Helper()
	seconds := 300
	due := time.Now().UTC().Add(-time.Minute)
	job, err := store.InsertJob(t.Context(), scheduler.Job{
		Name: name, JobType: jobType, Enabled: true, ScheduleKind: scheduler.KindInterval,
		IntervalSeconds: &seconds, OverlapPolicy: scheduler.PolicyForbid,
		MisfirePolicy: scheduler.MisfireSkip, TimeoutSeconds: 300, MaxAttempts: 3,
		Params: json.RawMessage(`{}`), NextRunAt: &due,
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestPgMigrationAddsExecutorColumns(t *testing.T) {
	_, pool := newPgExecutorStore(t)
	ctx := t.Context()
	for _, column := range []string{
		"progress", "checkpoint", "error_details", "worker_id", "heartbeat_at", "lease_until",
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'backtestthis' AND table_name = 'job_runs' AND column_name = $1)`,
			column).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if !present {
			t.Errorf("job_runs.%s missing", column)
		}
	}
	// The migration records its version once, and is safe to re-apply.
	var applied int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM schema_migrations WHERE version = '003_maintenance'`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Errorf("003_maintenance rows %d, want 1", applied)
	}
}

func TestPgEnqueueDueRunsIsIdempotent(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "bybit-due", scheduler.QuoteBybit)

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].ID != job.ID {
		t.Fatalf("fired %v, want the due job", fired)
	}
	runs, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || runs[0].Trigger != scheduler.TriggerSchedule || runs[0].Status != scheduler.RunPending {
		t.Fatalf("runs %d %+v", total, runs)
	}
	if runs[0].ScheduledFor == nil {
		t.Error("scheduled run has no scheduled_for")
	}

	// A second sweep must not enqueue the same slot again.
	if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10}); err != nil {
		t.Fatal(err)
	} else if total != 1 {
		t.Errorf("second sweep enqueued again: runs %d, want 1", total)
	}

	// The slot advance leaves next_run_at in the future, so the job is no
	// longer due.
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.NextRunAt == nil || !refreshed.NextRunAt.After(time.Now().UTC()) {
		t.Errorf("next_run_at %v, want the future", refreshed.NextRunAt)
	}
}

func TestPgEnqueueDueRunsSkipsDisabledAndUndue(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	disabled := seedDueJob(t, store, "disabled", scheduler.QuoteFinam)
	job, err := store.GetJob(ctx, disabled.ID)
	if err != nil {
		t.Fatal(err)
	}
	job.Enabled = false
	if _, err := store.UpdateJob(ctx, job, job.UpdatedAt.Truncate(time.Second)); err != nil {
		t.Fatalf("disable: %v", err)
	}

	later := time.Now().UTC().Add(time.Hour)
	seconds := 300
	if _, err := store.InsertJob(ctx, scheduler.Job{
		Name: "later", JobType: scheduler.QuoteHyperliquid, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: json.RawMessage(`{}`), NextRunAt: &later,
	}); err != nil {
		t.Fatal(err)
	}

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 0 {
		t.Errorf("fired %v, want none", fired)
	}
}

func TestPgEnqueueDueRunsSkipsSlotWhileActiveRun(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "busy", scheduler.QuoteBybit)
	if _, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunRunning, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false); err != nil {
		t.Fatal(err)
	}

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 0 {
		t.Errorf("fired %v, want none while a run is active", fired)
	}
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.NextRunAt == nil || !refreshed.NextRunAt.After(time.Now().UTC()) {
		t.Errorf("next_run_at %v, want the slot skipped but the schedule advanced", refreshed.NextRunAt)
	}
}

func TestPgEnqueueDueRunsDisablesExpiredOnceJob(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	runAt := time.Now().UTC().Add(-time.Minute)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "one-shot", JobType: scheduler.QuoteFinam, Enabled: true, ScheduleKind: scheduler.KindOnce,
		RunAt: &runAt, OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: json.RawMessage(`{}`), NextRunAt: &runAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Enabled {
		t.Error("a fired once job stays enabled")
	}
	if refreshed.NextRunAt != nil {
		t.Errorf("next_run_at %v, want none", refreshed.NextRunAt)
	}
	if _, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10}); err != nil {
		t.Fatal(err)
	} else if total != 1 {
		t.Errorf("runs %d, want the one slot to have fired", total)
	}
}

func TestPgClaimRunsIsAtomicAcrossWorkers(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	for i := 0; i < 6; i++ {
		seedDueJob(t, store, "job-"+uuid.NewString()[:8], scheduler.QuoteBybit)
	}
	if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	const workers = 4
	var mu sync.Mutex
	owned := map[uuid.UUID]string{}
	claimers := []*scheduler.PgStore{store}
	for i := 1; i < workers; i++ {
		clone, _ := newPgExecutorStoreFrom(t, store)
		claimers = append(claimers, clone)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, claimer := range claimers {
		worker := "worker-" + string(rune('a'+i))
		wg.Add(1)
		go func(claimer *scheduler.PgStore, worker string) {
			defer wg.Done()
			<-start
			claimed, err := claimer.ClaimRuns(ctx, worker, 10, time.Minute)
			if err != nil {
				t.Errorf("claim: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, claim := range claimed {
				if owner, taken := owned[claim.Run.ID]; taken {
					t.Errorf("run %s claimed by both %s and %s", claim.Run.ID, owner, worker)
				}
				owned[claim.Run.ID] = worker
			}
		}(claimer, worker)
	}
	close(start)
	wg.Wait()

	if len(owned) != 6 {
		t.Fatalf("claimed %d runs, want 6", len(owned))
	}
	for runID, worker := range owned {
		run, err := store.GetRun(ctx, runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != scheduler.RunRunning || run.WorkerID == nil || *run.WorkerID != worker {
			t.Errorf("run %s status %q worker %v, want running by %s", runID, run.Status, run.WorkerID, worker)
		}
		if run.LeaseUntil == nil || !run.LeaseUntil.After(time.Now().UTC()) {
			t.Errorf("run %s lease %v, want the future", runID, run.LeaseUntil)
		}
		if run.StartedAt == nil || run.HeartbeatAt == nil {
			t.Errorf("run %s started_at %v heartbeat_at %v", runID, run.StartedAt, run.HeartbeatAt)
		}
	}
}

// newPgExecutorStoreFrom opens one more pool onto the same test database,
// emulating a second executor container without truncating anything.
func newPgExecutorStoreFrom(t *testing.T, _ *scheduler.PgStore) (*scheduler.PgStore, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return scheduler.NewPgStore(pool), pool
}

func TestPgClaimRunsTakesOldestPendingFirst(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "ordered", scheduler.QuoteFinam)
	older := time.Now().UTC().Add(-2 * time.Hour)
	newer := time.Now().UTC().Add(-time.Hour)
	first, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule,
		Attempt: 1, ScheduledFor: &older,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule,
		Attempt: 1, ScheduledFor: &newer,
	}, false); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimRuns(ctx, "worker", 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Run.ID != first.ID {
		t.Fatalf("claimed %d runs, want the oldest slot %s", len(claimed), first.ID)
	}
	if claimed[0].Job.JobType != scheduler.QuoteFinam {
		t.Errorf("claim carries job type %q", claimed[0].Job.JobType)
	}
}

func TestPgHeartbeatKeepsOwnershipAndRefusesForeignRuns(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "leased", scheduler.QuoteBybit)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimRuns(ctx, "owner", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if ok, err := store.Heartbeat(ctx, run.ID, "owner", 2*time.Minute); err != nil || !ok {
		t.Fatalf("owner heartbeat ok=%v err=%v", ok, err)
	}
	if ok, err := store.Heartbeat(ctx, run.ID, "stranger", time.Minute); err != nil || ok {
		t.Errorf("foreign heartbeat ok=%v err=%v, want refused", ok, err)
	}
	refreshed, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.LeaseUntil == nil || refreshed.LeaseUntil.Before(time.Now().UTC().Add(time.Minute)) {
		t.Errorf("lease %v, want renewed", refreshed.LeaseUntil)
	}
}

func TestPgHeartbeatRefusesCancelledRun(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "cancelled", scheduler.QuoteFinam)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRuns(ctx, "owner", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CancelRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	ok, err := store.Heartbeat(ctx, run.ID, "owner", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Error("heartbeat succeeded for a cancelled run")
	}
}

func TestPgSaveProgressAndFinishRun(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "progress", scheduler.QuoteHyperliquid)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRuns(ctx, "owner", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	progress := json.RawMessage(`{"total_instruments":3,"processed_instruments":1,"candles_loaded":120,"current_symbol":"BTC"}`)
	checkpoint := json.RawMessage(`{"processed":1,"candles":120}`)
	if ok, err := store.SaveProgress(ctx, run.ID, "owner", scheduler.ProgressUpdate{
		Progress: progress, Checkpoint: checkpoint,
	}); err != nil || !ok {
		t.Fatalf("save progress ok=%v err=%v", ok, err)
	}
	if ok, err := store.SaveProgress(ctx, run.ID, "stranger", scheduler.ProgressUpdate{Progress: progress}); err != nil || ok {
		t.Errorf("foreign progress ok=%v err=%v, want refused", ok, err)
	}

	result := json.RawMessage(`{"candles_loaded":120}`)
	if ok, err := store.FinishRun(ctx, run.ID, "owner", scheduler.RunOutcome{
		Status: scheduler.RunSuccess, Result: result, Progress: progress,
	}); err != nil || !ok {
		t.Fatalf("finish ok=%v err=%v", ok, err)
	}
	if ok, err := store.FinishRun(ctx, run.ID, "owner", scheduler.RunOutcome{
		Status: scheduler.RunError,
	}); err != nil || ok {
		t.Errorf("second finish ok=%v err=%v, want refused", ok, err)
	}

	got, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != scheduler.RunSuccess || got.FinishedAt == nil || got.LeaseUntil != nil {
		t.Errorf("finished run %+v", got)
	}
	assertJSONEqual(t, "progress", got.Progress, progress)
	assertJSONEqual(t, "checkpoint", got.Checkpoint, checkpoint)
	assertJSONEqual(t, "result", got.Result, result)
}

func TestPgRecoverStaleRunsReturnsThemToPending(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "stale", scheduler.QuoteBybit)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRuns(ctx, "dead", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	// The dead executor saved a checkpoint before it died.
	if ok, err := store.SaveProgress(ctx, run.ID, "dead", scheduler.ProgressUpdate{
		Progress: json.RawMessage(`{"processed_instruments":2}`), Checkpoint: json.RawMessage(`{"processed":2,"candles":40}`),
	}); err != nil || !ok {
		t.Fatalf("seed checkpoint ok=%v err=%v", ok, err)
	}
	// Age the lease past expiry: the container that claimed it is gone.
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET lease_until = now() - interval '1 minute', heartbeat_at = now() - interval '1 minute'
		 WHERE id = $1::uuid`, run.ID.String()); err != nil {
		t.Fatal(err)
	}

	recovered, err := store.RecoverStaleRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 1 || recovered[0].Run.ID != run.ID {
		t.Fatalf("recovered %v, want the stale run", recovered)
	}
	if recovered[0].Run.Status != scheduler.RunPending || recovered[0].Run.WorkerID != nil {
		t.Errorf("recovered run %+v, want pending and unowned", recovered[0].Run)
	}
	if recovered[0].Run.Attempt != 2 {
		t.Errorf("attempt %d, want 2", recovered[0].Run.Attempt)
	}

	// The checkpoint survives recovery, so the rerun resumes.
	claimed, err := store.ClaimRuns(ctx, "healthy", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("reclaim: %v %v", claimed, err)
	}
	assertJSONEqual(t, "checkpoint", claimed[0].Run.Checkpoint, json.RawMessage(`{"processed":2,"candles":40}`))
	if claimed[0].Run.WorkerID == nil || *claimed[0].Run.WorkerID != "healthy" {
		t.Errorf("worker %v, want healthy", claimed[0].Run.WorkerID)
	}
}

func TestPgRecoverStaleRunsLeavesLiveLeasesAlone(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "live", scheduler.QuoteFinam)
	if _, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRuns(ctx, "live-worker", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.RecoverStaleRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 0 {
		t.Errorf("recovered %v, want no live lease touched", recovered)
	}
}

func TestPgCancelRunRefusesFinishedRun(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "cancel", scheduler.QuoteFinam)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := store.CancelRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != scheduler.RunCancelled || cancelled.FinishedAt == nil {
		t.Errorf("cancelled run %+v", cancelled)
	}
	if _, err := store.CancelRun(ctx, run.ID); err != scheduler.ErrRunFinished {
		t.Errorf("second cancel err %v, want ErrRunFinished", err)
	}
	if _, err := store.CancelRun(ctx, uuid.New()); err != scheduler.ErrRunNotFound {
		t.Errorf("absent cancel err %v, want ErrRunNotFound", err)
	}
}

func TestPgDuplicateWakeUpsConverge(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "duplicate-signal", scheduler.QuoteBybit)

	// Six reconciliations of the same due job, as a burst of duplicate
	// wake-up signals would cause, enqueue exactly one run.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
				t.Errorf("enqueue: %v", err)
			}
		}()
	}
	wg.Wait()

	_, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Errorf("runs %d after duplicate wake-ups, want 1", total)
	}
}

// assertJSONEqual compares two JSON documents by value: a jsonb column
// round-trips through PostgreSQL's own text form, which reorders keys.
func assertJSONEqual(t *testing.T, what string, got, want json.RawMessage) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("%s %s: %v", what, got, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("%s %s: %v", what, want, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("%s %s, want %s", what, got, want)
	}
}

func TestPgMisfireSkipDropsAWindowMissedByMoreThanOneSlot(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	// An hourly job last due yesterday: with skip, the whole missed window is
	// dropped and nothing runs.
	seconds := 3600
	missed := time.Now().UTC().Add(-24 * time.Hour)
	skipJob, err := store.InsertJob(ctx, scheduler.Job{
		Name: "hourly-skip", JobType: scheduler.QuoteBybit, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: json.RawMessage(`{}`), NextRunAt: &missed,
	})
	if err != nil {
		t.Fatal(err)
	}

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 0 {
		t.Errorf("fired %v, want the missed window dropped", fired)
	}
	if _, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &skipJob.ID, Limit: 10}); err != nil {
		t.Fatal(err)
	} else if total != 0 {
		t.Errorf("runs %d, want none", total)
	}
	refreshed, err := store.GetJob(ctx, skipJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.NextRunAt == nil || !refreshed.NextRunAt.After(time.Now().UTC()) {
		t.Errorf("next_run_at %v, want the future", refreshed.NextRunAt)
	}

	// The same gap with run_once fires exactly one catch-up run.
	missedRunOnce := time.Now().UTC().Add(-24 * time.Hour)
	runOnceJob, err := store.InsertJob(ctx, scheduler.Job{
		Name: "hourly-run-once", JobType: scheduler.QuoteFinam, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireRunOnce,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: json.RawMessage(`{}`), NextRunAt: &missedRunOnce,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Forget the skip job so the sweep only sees the run_once one.
	if _, err := pool.Exec(ctx, `UPDATE scheduled_jobs SET enabled = false WHERE id = $1::uuid`, skipJob.ID.String()); err != nil {
		t.Fatal(err)
	}
	fired, err = store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].ID != runOnceJob.ID {
		t.Fatalf("fired %v, want the run_once job", fired)
	}
	if _, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &runOnceJob.ID, Limit: 10}); err != nil {
		t.Fatal(err)
	} else if total != 1 {
		t.Errorf("run_once runs %d, want exactly one catch-up", total)
	}
}

func TestPgEnqueueDueRunsRecordsLastRunAt(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "last-run-at", scheduler.QuoteHyperliquid)
	if job.NextRunAt == nil {
		t.Fatal("the fixture has no next_run_at")
	}
	if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.LastRunAt == nil {
		t.Fatal("last_run_at stayed empty after the slot fired")
	}
	if !refreshed.LastRunAt.Equal(*job.NextRunAt) {
		t.Errorf("last_run_at %v, want the fired slot %v", refreshed.LastRunAt, job.NextRunAt)
	}
}
