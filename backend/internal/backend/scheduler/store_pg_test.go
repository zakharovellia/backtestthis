package scheduler_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the scheduler tables. Without the variable the tests skip;
// apply sql/backend/005_scheduler.sql first so the backtestthis schema has
// the scheduler tables.
func newPgStore(t *testing.T) (*scheduler.PgStore, *pgxpool.Pool) {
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
		t.Skipf("scheduler tables are missing (apply 005_scheduler.sql): %v", err)
	}
	return scheduler.NewPgStore(pool), pool
}

func TestPgInsertJobDuplicateName(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	first, err := store.InsertJob(ctx, intervalJob("Same Name"))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == uuid.Nil || first.CreatedAt.IsZero() {
		t.Errorf("inserted job %+v", first)
	}
	if _, err := store.InsertJob(ctx, intervalJob("same name")); err != scheduler.ErrDuplicateName {
		t.Errorf("duplicate err %v, want ErrDuplicateName", err)
	}
	if _, err := store.InsertJob(ctx, intervalJob("other")); err != nil {
		t.Fatal(err)
	}
}

func TestPgUpdateJobOptimisticLock(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("locked"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE scheduled_jobs SET updated_at = '2026-12-01T10:00:00.123+00' WHERE id = $1`, job.ID); err != nil {
		t.Fatal(err)
	}

	job.Name = "renamed"
	fresh, err := store.UpdateJob(ctx, job, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("second-precision lock rejected: %v", err)
	}
	if fresh.Name != "renamed" {
		t.Errorf("name %q", fresh.Name)
	}
	if _, err := store.UpdateJob(ctx, job, time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)); err != scheduler.ErrStaleUpdate {
		t.Errorf("stale err %v, want ErrStaleUpdate", err)
	}
	if _, err := store.UpdateJob(ctx, intervalJob("renamed"), time.Time{}); err != scheduler.ErrNotFound {
		t.Errorf("uuid-keyed update err %v, want ErrNotFound", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE scheduled_jobs SET deleted_at = now() WHERE id = $1`, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateJob(ctx, job, fresh.UpdatedAt); err != scheduler.ErrNotFound {
		t.Errorf("deleted update err %v, want ErrNotFound", err)
	}
}

func TestPgGetJobMissingAndDeleted(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	if _, err := store.GetJob(ctx, uuid.New()); err != scheduler.ErrNotFound {
		t.Errorf("absent job err %v, want ErrNotFound", err)
	}
	job, err := store.InsertJob(ctx, intervalJob("visible"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetJob(ctx, job.ID); err != scheduler.ErrNotFound {
		t.Errorf("deleted job err %v, want ErrNotFound", err)
	}
}

func TestPgDeleteJobCancelsRuns(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("doomed"))
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunSuccess, Trigger: scheduler.TriggerSchedule}, false); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	var deletedAt *time.Time
	if err := pool.QueryRow(ctx,
		`SELECT enabled, deleted_at FROM scheduled_jobs WHERE id = $1`, job.ID).Scan(&enabled, &deletedAt); err != nil {
		t.Fatal(err)
	}
	if enabled || deletedAt == nil {
		t.Errorf("soft delete left enabled=%v deleted_at=%v", enabled, deletedAt)
	}
	var status string
	var finishedAt *time.Time
	if err := pool.QueryRow(ctx,
		`SELECT status, finished_at FROM job_runs WHERE id = $1`, pending.ID).Scan(&status, &finishedAt); err != nil {
		t.Fatal(err)
	}
	if status != scheduler.RunCancelled || finishedAt == nil {
		t.Errorf("pending run status=%q finished_at=%v", status, finishedAt)
	}
	if err := store.DeleteJob(ctx, job.ID); err != nil {
		t.Errorf("second delete err %v, want nil", err)
	}
	if err := store.DeleteJob(ctx, uuid.New()); err != nil {
		t.Errorf("absent delete err %v, want nil", err)
	}
}

func TestPgInsertRunOverlap(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("busy"))
	if err != nil {
		t.Fatal(err)
	}
	scheduledFor := time.Now().UTC().Truncate(time.Second)
	run, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1, ScheduledFor: &scheduledFor}, true)
	if err != nil {
		t.Fatal(err)
	}
	if run.CreatedAt.IsZero() || run.Attempt != 1 || run.ScheduledFor == nil {
		t.Errorf("inserted run %+v", run)
	}
	if string(run.Result) != "{}" {
		t.Errorf("run result %s, want the {} column default", run.Result)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, true); err != scheduler.ErrActiveRun {
		t.Errorf("overlap err %v, want ErrActiveRun", err)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, false); err != nil {
		t.Errorf("allow-overlap insert err %v", err)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, true); err != scheduler.ErrActiveRun {
		t.Errorf("second active run still blocks err %v", err)
	}
}

func TestPgInsertRunOverlapConcurrent(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("racy"))
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	results := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			_, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending,
				Trigger: scheduler.TriggerManual, Attempt: 1}, true)
			results <- err
		}()
	}
	close(start)
	successes, conflicts := 0, 0
	for i := 0; i < workers; i++ {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, scheduler.ErrActiveRun):
			conflicts++
		default:
			t.Fatalf("unexpected insert error %v", err)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Errorf("concurrent forbid runs: %d succeeded, %d conflicted, want 1/%d", successes, conflicts, workers-1)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_runs WHERE job_id = $1`, job.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("job_runs rows %d, want 1", count)
	}
}

func TestPgListJobsSortAndLastRun(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	expr := "0 0 3 * * *"
	tz := "Europe/Moscow"
	sysB := scheduler.Job{Name: "sys-b", JobType: scheduler.QuoteFinam, Enabled: true, IsSystem: true,
		ScheduleKind: scheduler.KindCron, CronExpr: &expr, Timezone: &tz,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireRunOnce,
		TimeoutSeconds: 3600, MaxAttempts: 3, Params: []byte(`{}`)}
	seconds := 300
	sysA := scheduler.Job{Name: "sys-a", JobType: scheduler.QuoteHyperliquid, Enabled: true, IsSystem: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, Params: []byte(`{}`)}
	for _, job := range []scheduler.Job{sysB, sysA} {
		if _, err := store.InsertJob(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.InsertJob(ctx, intervalJob("zeta"))
	if err != nil {
		t.Fatal(err)
	}
	upper, err := store.InsertJob(ctx, intervalJob("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: upper.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, false); err != nil {
		t.Fatal(err)
	}

	jobs, err := store.ListJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{"sys-a", "sys-b", "alpha", "zeta"}
	if len(jobs) != len(wantOrder) {
		t.Fatalf("jobs %d, want %d (%v)", len(jobs), len(wantOrder), jobs)
	}
	for i, want := range wantOrder {
		if jobs[i].Name != want {
			t.Errorf("position %d: %q, want %q", i, jobs[i].Name, want)
		}
	}
	if jobs[2].LastRun == nil || jobs[2].LastRun.Status != scheduler.RunPending {
		t.Errorf("alpha last_run %+v", jobs[2].LastRun)
	}
	if jobs[3].LastRun != nil {
		t.Errorf("zeta last_run %+v, want none", jobs[3].LastRun)
	}
}

func TestPgListRunsFilterPaginationTotal(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("paged"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.InsertJob(ctx, intervalJob("other"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := store.InsertRun(ctx, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := store.InsertRun(ctx, scheduler.Run{JobID: other.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual}, false); err != nil {
		t.Fatal(err)
	}

	runs, total, err := store.ListRuns(ctx, scheduler.RunsFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || len(runs) != 4 {
		t.Fatalf("total %d runs %d, want 4/4", total, len(runs))
	}
	for i := 1; i < len(runs); i++ {
		if runs[i-1].CreatedAt.Before(runs[i].CreatedAt) {
			t.Errorf("runs not sorted desc at %d", i)
		}
	}

	jobID := job.ID
	runs, total, err = store.ListRuns(ctx, scheduler.RunsFilter{JobID: &jobID, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(runs) != 2 {
		t.Errorf("job filter total %d len %d, want 3/2", total, len(runs))
	}
	runs, total, err = store.ListRuns(ctx, scheduler.RunsFilter{JobID: &jobID, Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(runs) != 1 {
		t.Errorf("offset page total %d len %d, want 3/1", total, len(runs))
	}
	cancelled := scheduler.RunCancelled
	runs, total, err = store.ListRuns(ctx, scheduler.RunsFilter{Status: &cancelled, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 || len(runs) != 0 {
		t.Errorf("cancelled filter total %d len %d, want 0/0", total, len(runs))
	}
	runs, total, err = store.ListRuns(ctx, scheduler.RunsFilter{JobID: &jobID, Limit: 50, Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(runs) != 0 {
		t.Errorf("offset past the end total %d len %d, want 3/0", total, len(runs))
	}
}

func TestPgInsertRunInheritsCheckpoint(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("resumed"))
	if err != nil {
		t.Fatal(err)
	}
	previous, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
		Checkpoint: json.RawMessage(`{"processed":5}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET status = 'error', finished_at = now() WHERE id = $1`, previous.ID); err != nil {
		t.Fatal(err)
	}

	next, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, "inherited checkpoint", next.Checkpoint, json.RawMessage(`{"processed":5}`))
}

func TestPgInsertRunSeedsEmptyCheckpointAfterCancelled(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("cancelled-only"))
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
		Checkpoint: json.RawMessage(`{"processed":7}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE job_runs SET status = 'cancelled', finished_at = now() WHERE id = $1`, cancelled.ID); err != nil {
		t.Fatal(err)
	}

	next, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, "checkpoint after only a cancelled run", next.Checkpoint, json.RawMessage(`{}`))
}

func TestPgInsertRunResetsPoisonCheckpointAfterExhaustionOrPanic(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	for _, code := range []string{"attempts_exhausted", "handler_panic"} {
		job, err := store.InsertJob(ctx, intervalJob("poison-"+code))
		if err != nil {
			t.Fatal(err)
		}
		earlier, err := store.InsertRun(ctx, scheduler.Run{
			JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: 1,
			Checkpoint: json.RawMessage(`{"symbol":"POISON"}`),
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx,
			`UPDATE job_runs SET status = 'success', finished_at = now() WHERE id = $1`, earlier.ID); err != nil {
			t.Fatal(err)
		}
		poisoned, err := store.InsertRun(ctx, scheduler.Run{
			JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: 3,
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx,
			`UPDATE job_runs SET status = 'error', finished_at = now(),
				error_details = jsonb_build_object('code', $2::text)
			WHERE id = $1`, poisoned.ID, code); err != nil {
			t.Fatal(err)
		}

		next, err := store.InsertRun(ctx, scheduler.Run{
			JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerSchedule, Attempt: 1,
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		assertJSONEqual(t, "checkpoint after "+code, next.Checkpoint, json.RawMessage(`{}`))
	}
}

func TestPgDeleteJobClearsActiveRunLease(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := context.Background()
	job, err := store.InsertJob(ctx, intervalJob("delete-clears-lease"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.InsertRun(ctx, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextRun(ctx, "worker-1", time.Minute, nil); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if err := store.DeleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != scheduler.RunCancelled || cancelled.LeaseUntil != nil {
		t.Errorf("deleted job run status=%q lease_until=%v, want cancelled with nil lease",
			cancelled.Status, cancelled.LeaseUntil)
	}
}
