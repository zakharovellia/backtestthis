// Executor-side store operations: claiming due work, holding a lease while
// running, recording progress, and recovering abandoned runs. They live
// beside the API store because both read and write the same two tables.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// runColumnsQualified prefixes every column of runColumns with one relation
// alias. UPDATE ... FROM ... RETURNING sees both relations, so an
// unqualified id there is ambiguous.
func runColumnsQualified(alias string) string {
	columns := make([]string, 0, 16)
	for _, column := range strings.Split(runColumns, ",") {
		columns = append(columns, alias+"."+strings.TrimSpace(column))
	}
	return strings.Join(columns, ", ")
}

// The statements that move runs between the queue and the executor: claim a
// pending run, and recover one whose lease expired.
var (
	claimSQL = `
		WITH due AS (
			SELECT id FROM job_runs
			WHERE status = 'pending'
			ORDER BY scheduled_for NULLS FIRST, created_at
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE job_runs r SET
			status = 'running',
			started_at = now(),
			worker_id = $1,
			heartbeat_at = now(),
			lease_until = now() + $3::interval
		FROM due
		WHERE r.id = due.id

		RETURNING ` + runColumnsQualified("r")

	reclaimSQL = `
		WITH stale AS (
			SELECT id FROM job_runs
			WHERE status = 'running' AND coalesce(lease_until, heartbeat_at) < now()
			ORDER BY coalesce(lease_until, heartbeat_at)
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE job_runs r SET
			status = 'pending',
			worker_id = NULL,
			heartbeat_at = NULL,
			lease_until = NULL,
			started_at = NULL,
			attempt = r.attempt + 1
		FROM stale
		WHERE r.id = stale.id
		RETURNING ` + runColumnsQualified("r")
)

// ClaimedRun is a run the executor now owns together with the job definition
// it must execute. The job row is a snapshot: a concurrent edit of the job
// does not change the parameters of a run already claimed.
type ClaimedRun struct {
	Run Run
	Job Job
}

// EnqueueDueRuns inserts a pending run for every enabled job whose
// next_run_at has passed and which has no active run, then advances the
// job's next_run_at past the fired slot. The whole sweep runs in one
// transaction so two executors reconciling at once cannot enqueue the same
// slot twice: the job row is locked, re-checked, and the next_run_at it
// defines decides the second caller's outcome.
//
// An expired once schedule disables the job instead of rescheduling it. A
// job at most one slot behind fires once for the missed slot. A job further
// behind honours its misfire policy: run_once still fires once, while skip
// drops the missed window entirely, so a container that was down for a day
// does not replay a day of hourly slots.
func (s *PgStore) EnqueueDueRuns(ctx context.Context, now time.Time) ([]Job, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT `+jobColumns+` FROM scheduled_jobs
		WHERE deleted_at IS NULL AND enabled AND next_run_at IS NOT NULL AND next_run_at <= $1
		ORDER BY next_run_at
		FOR UPDATE SKIP LOCKED`, now)
	if err != nil {
		return nil, err
	}
	due := []Job{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	fired := []Job{}
	for _, job := range due {
		next, fire, enabled, err := nextScheduleAfter(&job, now)
		if err != nil {
			return nil, err
		}
		var inserted Run
		var lastRunAt *time.Time
		if fire {
			inserted, err = insertRunRow(ctx, tx, Run{
				JobID:        job.ID,
				Status:       RunPending,
				Trigger:      TriggerSchedule,
				Attempt:      1,
				ScheduledFor: job.NextRunAt,
			}, true)
			// An active run means the previous slot is still executing: this
			// slot is dropped, and next_run_at still advances so the job does
			// not spin on the same slot.
			if err != nil && !errors.Is(err, ErrActiveRun) {
				return nil, err
			}
			lastRunAt = runInsertedAt(inserted, err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE scheduled_jobs SET next_run_at = $2, enabled = $3, last_run_at = coalesce($4, last_run_at),
			updated_at = now()
			WHERE id = $1`, job.ID, next, enabled, lastRunAt); err != nil {
			return nil, err
		}
		if inserted.ID != uuid.Nil {
			fired = append(fired, job)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return fired, nil
}

// runInsertedAt returns the run's scheduled slot as the job's last_run_at,
// or nil when the slot was skipped for overlap.
func runInsertedAt(run Run, err error) *time.Time {
	if err != nil || run.ScheduledFor == nil {
		return nil
	}
	return run.ScheduledFor
}

// nextScheduleAfter computes the next_run_at of a job whose slot is being
// handled and reports whether that slot fires at all, plus whether the job
// stays enabled. A once job has no next slot and is disabled.
//
// Firing is capped at one run per sweep: whatever the policy, the next slot
// lands strictly after now, so a long gap cannot produce a burst of runs.
// The policy decides whether a gap of more than one slot still fires the one
// catch-up run: run_once does, skip drops it.
func nextScheduleAfter(job *Job, now time.Time) (next *time.Time, fire, enabled bool, err error) {
	if job.ScheduleKind == KindOnce {
		return nil, true, false, nil
	}
	from := now
	next, err = ComputeNextRun(job.ScheduleKind, job.CronExpr, job.Timezone, job.IntervalSeconds, job.RunAt, nil, &from)
	if err != nil {
		return nil, false, true, fmt.Errorf("reschedule %s: %w", job.Name, err)
	}
	fire = true
	if job.MisfirePolicy == MisfireSkip && job.NextRunAt != nil {
		// The slot right after the missed one: when it is already in the past,
		// more than one slot was missed and skip drops the whole window.
		afterMissed, err := ComputeNextRun(job.ScheduleKind, job.CronExpr, job.Timezone,
			job.IntervalSeconds, job.RunAt, job.NextRunAt, &from)
		if err == nil && afterMissed != nil && !afterMissed.After(now) {
			fire = false
		}
	}
	return next, fire, true, nil
}

// ClaimRuns marks up to limit pending runs as running for workerID and
// returns them with their job definitions, oldest slot first. A concurrent
// claimer skips the rows this one locked, so two executors never own the
// same run.
func (s *PgStore) ClaimRuns(ctx context.Context, workerID string, limit int, lease time.Duration) ([]ClaimedRun, error) {
	rows, err := s.pool.Query(ctx, claimSQL, workerID, limit, lease.String())
	if err != nil {
		return nil, err
	}
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return s.withJobs(ctx, runs)
}

// RecoverStaleRuns returns runs whose lease expired to pending, so the next
// claim picks them up, and bumps their attempt counter. A run returned here
// was owned by an executor that died: its checkpoint still holds, so the
// handler resumes instead of restarting.
func (s *PgStore) RecoverStaleRuns(ctx context.Context, limit int) ([]ClaimedRun, error) {
	rows, err := s.pool.Query(ctx, reclaimSQL, limit)
	if err != nil {
		return nil, err
	}
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return s.withJobs(ctx, runs)
}

// withJobs attaches the job definition to every run.
func (s *PgStore) withJobs(ctx context.Context, runs []Run) ([]ClaimedRun, error) {
	if len(runs) == 0 {
		return []ClaimedRun{}, nil
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.JobID)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM scheduled_jobs WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[uuid.UUID]Job{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		byID[job.ID] = job
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	claimed := make([]ClaimedRun, 0, len(runs))
	for _, run := range runs {
		job, ok := byID[run.JobID]
		if !ok {
			return nil, fmt.Errorf("run %s references a missing job %s", run.ID, run.JobID)
		}
		claimed = append(claimed, ClaimedRun{Run: run, Job: job})
	}
	return claimed, nil
}

// Heartbeat renews the lease of one owned run and reports whether the run
// is still owned by workerID and still running. False means another executor
// recovered it or it was cancelled: the executor must stop working on it.
func (s *PgStore) Heartbeat(ctx context.Context, runID uuid.UUID, workerID string, lease time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET heartbeat_at = now(), lease_until = now() + $3::interval
		WHERE id = $1 AND worker_id = $2 AND status = 'running'`, runID, workerID, lease.String())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ProgressUpdate is one progress write from a running executor.
type ProgressUpdate struct {
	Progress   json.RawMessage
	Checkpoint json.RawMessage
}

// SaveProgress writes progress and checkpoint of an owned running run and
// reports whether the executor still owns it.
func (s *PgStore) SaveProgress(ctx context.Context, runID uuid.UUID, workerID string, update ProgressUpdate) (bool, error) {
	progress, checkpoint := update.Progress, update.Checkpoint
	if len(progress) == 0 {
		progress = json.RawMessage(`{}`)
	}
	if len(checkpoint) == 0 {
		checkpoint = json.RawMessage(`{}`)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET progress = $3::jsonb, checkpoint = $4::jsonb, heartbeat_at = now()
		WHERE id = $1 AND worker_id = $2 AND status = 'running'`, runID, workerID, string(progress), string(checkpoint))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RunOutcome is the terminal state one executor writes for its run.
type RunOutcome struct {
	Status       string
	Result       json.RawMessage
	Error        *string
	ErrorDetails json.RawMessage
	Progress     json.RawMessage
}

// FinishRun writes the terminal state of an owned running run and clears its
// lease. A run already finished by someone else (cancelled, or recovered and
// run again) is left untouched and reports false.
func (s *PgStore) FinishRun(ctx context.Context, runID uuid.UUID, workerID string, outcome RunOutcome) (bool, error) {
	result := outcome.Result
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	progress := outcome.Progress
	if len(progress) == 0 {
		progress = json.RawMessage(`{}`)
	}
	details := outcome.ErrorDetails
	if len(details) == 0 {
		details = json.RawMessage(`{}`)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET
			status = $3, result = $4::jsonb, error = $5, error_details = $6::jsonb, progress = $7::jsonb,
			finished_at = now(), lease_until = NULL, heartbeat_at = now()
		WHERE id = $1 AND worker_id = $2 AND status = 'running'`,
		runID, workerID, outcome.Status, string(result), outcome.Error, string(details), string(progress))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// CancelRun moves a pending or running run to cancelled. A running run is
// cancelled under the executor: the status change makes its next heartbeat
// fail, and the executor stops. Cancelling an already finished run reports
// false.
func (s *PgStore) CancelRun(ctx context.Context, id uuid.UUID) (Run, error) {
	run, err := scanRun(s.pool.QueryRow(ctx, `
		UPDATE job_runs SET status = 'cancelled', finished_at = now(), lease_until = NULL
		WHERE id = $1 AND status IN ('pending', 'running')
		RETURNING `+runColumns, id))
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err2 := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM job_runs WHERE id = $1)`, id).Scan(&exists); err2 != nil {
			return Run{}, err2
		}
		if exists {
			return Run{}, ErrRunFinished
		}
		return Run{}, ErrRunNotFound
	}
	if err != nil {
		return Run{}, err
	}
	return run, nil
}

// GetRun reads one run by id.
func (s *PgStore) GetRun(ctx context.Context, id uuid.UUID) (Run, error) {
	run, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM job_runs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrRunNotFound
	}
	if err != nil {
		return Run{}, err
	}
	return run, nil
}
