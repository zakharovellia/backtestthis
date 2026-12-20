package scheduler_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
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

	if _, err := store.EnqueueDueRuns(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, total, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10}); err != nil {
		t.Fatal(err)
	} else if total != 1 {
		t.Errorf("second sweep enqueued again: runs %d, want 1", total)
	}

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

func TestPgClaimNextRunIsAtomicAcrossWorkers(t *testing.T) {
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
			for {
				claim, ok, err := claimer.ClaimNextRun(ctx, worker, time.Minute, nil)
				if err != nil {
					t.Errorf("claim: %v", err)
					return
				}
				if !ok {
					return
				}
				mu.Lock()
				if owner, taken := owned[claim.Run.ID]; taken {
					t.Errorf("run %s claimed by both %s and %s", claim.Run.ID, owner, worker)
				}
				owned[claim.Run.ID] = worker
				mu.Unlock()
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

func TestPgClaimNextRunTakesOldestPendingFirst(t *testing.T) {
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
	second, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule,
		Attempt: 1, ScheduledFor: &newer,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	claim, ok, err := store.ClaimNextRun(ctx, "worker", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || claim.Run.ID != first.ID {
		t.Fatalf("first claim ok=%v run %s, want the oldest slot %s", ok, claim.Run.ID, first.ID)
	}
	if claim.Job.JobType != scheduler.QuoteFinam {
		t.Errorf("claim carries job type %q", claim.Job.JobType)
	}
	next, ok, err := store.ClaimNextRun(ctx, "worker", time.Minute, nil)
	if err != nil || !ok || next.Run.ID != second.ID {
		t.Fatalf("second claim ok=%v run %s err=%v, want %s", ok, next.Run.ID, err, second.ID)
	}
	if _, ok, err := store.ClaimNextRun(ctx, "worker", time.Minute, nil); err != nil || ok {
		t.Errorf("claim on an empty queue ok=%v err=%v, want false", ok, err)
	}
}

func TestPgClaimNextRunSkipsBusyJobTypes(t *testing.T) {
	store, _ := newPgExecutorStore(t)
	ctx := t.Context()
	bybitJob := seedDueJob(t, store, "busy-bybit", scheduler.QuoteBybit)
	finamJob := seedDueJob(t, store, "free-finam", scheduler.QuoteFinam)
	older := time.Now().UTC().Add(-2 * time.Hour)
	newer := time.Now().UTC().Add(-time.Hour)
	busy, err := store.InsertRun(ctx, scheduler.Run{
		JobID: bybitJob.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule,
		Attempt: 1, ScheduledFor: &older,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	free, err := store.InsertRun(ctx, scheduler.Run{
		JobID: finamJob.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule,
		Attempt: 1, ScheduledFor: &newer,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	claim, ok, err := store.ClaimNextRun(ctx, "worker", time.Minute, []string{scheduler.QuoteBybit})
	if err != nil {
		t.Fatal(err)
	}
	if !ok || claim.Run.ID != free.ID || claim.Job.JobType != scheduler.QuoteFinam {
		t.Fatalf("claim ok=%v run %s type %q, want the finam run %s", ok, claim.Run.ID, claim.Job.JobType, free.ID)
	}
	skipped, err := store.GetRun(ctx, busy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if skipped.Status != scheduler.RunPending || skipped.LeaseUntil != nil || skipped.WorkerID != nil {
		t.Errorf("busy run %+v, want it left pending and unleased", skipped)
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
	if _, ok, err := store.ClaimNextRun(ctx, "owner", time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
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
	if _, _, err := store.ClaimNextRun(ctx, "owner", time.Minute, nil); err != nil {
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
	if _, _, err := store.ClaimNextRun(ctx, "owner", time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	progress := json.RawMessage(`{"total_instruments":3,"processed_instruments":1,"candles_loaded":120,"current_symbol":"BTC"}`)
	checkpoint := json.RawMessage(`{"processed":1,"candles":120}`)
	if ok, err := store.SaveProgress(ctx, run.ID, "owner", time.Minute, scheduler.ProgressUpdate{
		Progress: progress, Checkpoint: checkpoint,
	}); err != nil || !ok {
		t.Fatalf("save progress ok=%v err=%v", ok, err)
	}
	if ok, err := store.SaveProgress(ctx, run.ID, "stranger", time.Minute, scheduler.ProgressUpdate{Progress: progress}); err != nil || ok {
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
	if _, ok, err := store.ClaimNextRun(ctx, "dead", time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if ok, err := store.SaveProgress(ctx, run.ID, "dead", time.Minute, scheduler.ProgressUpdate{
		Progress: json.RawMessage(`{"processed_instruments":2}`), Checkpoint: json.RawMessage(`{"processed":2,"candles":40}`),
	}); err != nil || !ok {
		t.Fatalf("seed checkpoint ok=%v err=%v", ok, err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET lease_until = now() - interval '1 minute', heartbeat_at = now() - interval '1 minute'
		 WHERE id = $1::uuid`, run.ID.String()); err != nil {
		t.Fatal(err)
	}

	recovery, err := store.RecoverStaleRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.Requeued != 1 || recovery.Exhausted != 0 {
		t.Fatalf("recovery %+v, want the stale run requeued", recovery)
	}
	recovered, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != scheduler.RunPending || recovered.WorkerID != nil {
		t.Errorf("recovered run %+v, want pending and unowned", recovered)
	}
	if recovered.Attempt != 2 {
		t.Errorf("attempt %d, want 2", recovered.Attempt)
	}

	claimed, ok, err := store.ClaimNextRun(ctx, "healthy", time.Minute, nil)
	if err != nil || !ok {
		t.Fatalf("reclaim ok=%v err=%v", ok, err)
	}
	assertJSONEqual(t, "checkpoint", claimed.Run.Checkpoint, json.RawMessage(`{"processed":2,"candles":40}`))
	if claimed.Run.WorkerID == nil || *claimed.Run.WorkerID != "healthy" {
		t.Errorf("worker %v, want healthy", claimed.Run.WorkerID)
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
	if _, _, err := store.ClaimNextRun(ctx, "live-worker", time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	recovery, err := store.RecoverStaleRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.Requeued != 0 || recovery.Exhausted != 0 {
		t.Errorf("recovery %+v, want no live lease touched", recovery)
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

func TestPgEnqueueDueRunsInheritsCheckpoint(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "inherits", scheduler.QuoteHyperliquid)
	previous, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
		Checkpoint: json.RawMessage(`{"processed":4,"candles":80}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET status = 'success', finished_at = now() WHERE id = $1`, previous.ID); err != nil {
		t.Fatal(err)
	}

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].ID != job.ID {
		t.Fatalf("fired %v, want the due job", fired)
	}
	runs, _, err := store.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.Trigger == scheduler.TriggerSchedule {
			assertJSONEqual(t, "scheduled checkpoint", run.Checkpoint, json.RawMessage(`{"processed":4,"candles":80}`))
			return
		}
	}
	t.Fatal("the sweep enqueued no scheduled run")
}

func TestPgEnqueueDueRunsKeepsOnceJobWhileActiveRun(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	runAt := time.Now().UTC().Add(-time.Minute)
	job, err := store.InsertJob(ctx, scheduler.Job{
		Name: "once-behind-run", JobType: scheduler.QuoteFinam, Enabled: true, ScheduleKind: scheduler.KindOnce,
		RunAt: &runAt, OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: json.RawMessage(`{}`), NextRunAt: &runAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	active, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunRunning, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	fired, err := store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 0 {
		t.Fatalf("fired %v, want the slot deferred behind the active run", fired)
	}
	refreshed, err := store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !refreshed.Enabled || refreshed.NextRunAt == nil || !refreshed.NextRunAt.Equal(*job.NextRunAt) {
		t.Errorf("job enabled=%v next_run_at=%v, want the slot kept for a later sweep", refreshed.Enabled, refreshed.NextRunAt)
	}

	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET status = 'success', finished_at = now() WHERE id = $1`, active.ID); err != nil {
		t.Fatal(err)
	}
	fired, err = store.EnqueueDueRuns(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].ID != job.ID {
		t.Fatalf("fired %v, want the deferred once job", fired)
	}
	refreshed, err = store.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Enabled || refreshed.NextRunAt != nil {
		t.Errorf("once job enabled=%v next_run_at=%v after firing, want disabled", refreshed.Enabled, refreshed.NextRunAt)
	}
}

func TestPgRecoverStaleRunsExhaustsMaxAttempts(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "exhausted", scheduler.QuoteBybit)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: job.MaxAttempts,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextRun(ctx, "dead", time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET lease_until = now() - interval '1 minute' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}

	recovery, err := store.RecoverStaleRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.Exhausted != 1 || recovery.Requeued != 0 {
		t.Fatalf("recovery %+v, want the last attempt exhausted", recovery)
	}

	failed, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != scheduler.RunError || failed.FinishedAt == nil {
		t.Errorf("run %+v, want error with finished_at", failed)
	}
	if failed.LeaseUntil != nil {
		t.Errorf("lease %v, want cleared", failed.LeaseUntil)
	}
	if failed.Error == nil || !strings.Contains(*failed.Error, "попытки исчерпаны") {
		t.Errorf("error %v, want the exhaustion message", failed.Error)
	}
	if failed.WorkerID == nil || *failed.WorkerID != "dead" || failed.StartedAt == nil || failed.HeartbeatAt == nil {
		t.Errorf("run %+v, want the dead owner's fields preserved", failed)
	}
	if failed.Attempt != job.MaxAttempts {
		t.Errorf("attempt %d, want %d", failed.Attempt, job.MaxAttempts)
	}
	var details struct {
		Code    string `json:"code"`
		JobType string `json:"job_type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(failed.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", failed.ErrorDetails, err)
	}
	if details.Code != "attempts_exhausted" || details.JobType != scheduler.QuoteBybit || details.Message == "" {
		t.Errorf("error_details %+v, want code attempts_exhausted for %s", details, scheduler.QuoteBybit)
	}
}

func TestPgSaveProgressExtendsLease(t *testing.T) {
	store, pool := newPgExecutorStore(t)
	ctx := t.Context()
	job := seedDueJob(t, store, "lease-renewed", scheduler.QuoteFinam)
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextRun(ctx, "owner", time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET lease_until = now() + interval '5 seconds' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}

	if ok, err := store.SaveProgress(ctx, run.ID, "owner", time.Hour, scheduler.ProgressUpdate{
		Progress: json.RawMessage(`{"candles_loaded":1}`),
	}); err != nil || !ok {
		t.Fatalf("save progress ok=%v err=%v", ok, err)
	}
	renewed, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.LeaseUntil == nil || !renewed.LeaseUntil.After(time.Now().UTC().Add(30*time.Minute)) {
		t.Errorf("lease %v, want it extended by the progress write", renewed.LeaseUntil)
	}
}
