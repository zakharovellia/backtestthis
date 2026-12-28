// Executor-side store operations: claiming due work, holding a lease while
// running, recording progress, and recovering abandoned runs. They live
// beside the API store because both read and write the same two tables.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// runColumnsQualified and jobColumnsQualified prefix every column of one
// relation with its alias. A join returning both relations needs the
// qualification: an unqualified id would be ambiguous.
func runColumnsQualified(alias string) string { return qualifyColumns(runColumns, alias) }

func jobColumnsQualified(alias string) string { return qualifyColumns(jobColumns, alias) }

func qualifyColumns(columns, alias string) string {
	qualified := make([]string, 0, 16)
	for _, column := range strings.Split(columns, ",") {
		qualified = append(qualified, alias+"."+strings.TrimSpace(column))
	}
	return strings.Join(qualified, ", ")
}

// The statements that move runs between the queue and the executor: claim
// the next pending run together with its job, and recover the runs whose
// lease expired. Both lock with SKIP LOCKED so concurrent executors never
// block on the row another one holds.
var claimNextSQL = `
	WITH due AS (
		SELECT r.id FROM job_runs r
		JOIN scheduled_jobs j ON j.id = r.job_id
		WHERE r.status = 'pending'
			AND j.job_type <> ALL($3::text[])
		ORDER BY r.scheduled_for NULLS FIRST, r.created_at
		LIMIT 1
		FOR UPDATE OF r SKIP LOCKED
	)
	UPDATE job_runs r SET
		status = 'running',
		started_at = now(),
		worker_id = $1,
		heartbeat_at = now(),
		lease_until = now() + $2::interval
	FROM due, scheduled_jobs j
	WHERE r.id = due.id AND j.id = r.job_id
	RETURNING ` + runColumnsQualified("r") + `, ` + jobColumnsQualified("j")

// recoverLimit bounds one recovery sweep: a crashed fleet must not hold
// row locks on unbounded work at once.
const recoverLimit = 100

const recoverSQL = `
	WITH stale AS (
		SELECT r.id,
			r.attempt >= j.max_attempts AS exhausted,
			j.job_type,
			'аренда прогона истекла, попытки исчерпаны (' || r.attempt || ' из ' || j.max_attempts || ')' AS message
		FROM job_runs r
		JOIN scheduled_jobs j ON j.id = r.job_id
		WHERE r.status = 'running'
			AND (r.lease_until < now()
				OR (r.lease_until IS NULL AND coalesce(r.heartbeat_at, r.started_at, r.created_at) < now()))
		ORDER BY coalesce(r.lease_until, r.heartbeat_at, r.started_at, r.created_at)
		LIMIT $1
		FOR UPDATE OF r SKIP LOCKED
	)
	UPDATE job_runs r SET
		status = CASE WHEN stale.exhausted THEN 'error' ELSE 'pending' END,
		finished_at = CASE WHEN stale.exhausted THEN now() ELSE r.finished_at END,
		lease_until = NULL,
		error = CASE WHEN stale.exhausted THEN stale.message ELSE r.error END,
		error_details = CASE WHEN stale.exhausted
			THEN jsonb_build_object('code', 'attempts_exhausted', 'job_type', stale.job_type, 'message', stale.message)
			ELSE r.error_details END,
		worker_id = CASE WHEN stale.exhausted THEN r.worker_id ELSE NULL END,
		heartbeat_at = CASE WHEN stale.exhausted THEN r.heartbeat_at ELSE NULL END,
		started_at = CASE WHEN stale.exhausted THEN r.started_at ELSE NULL END,
		attempt = CASE WHEN stale.exhausted THEN r.attempt ELSE r.attempt + 1 END
	FROM stale
	WHERE r.id = stale.id
	RETURNING r.status`

// scanClaimedRun reads one claim row: every run column followed by every job
// column, the order of both RETURNING lists.
func scanClaimedRun(row pgx.Row) (ClaimedRun, error) {
	var claimed ClaimedRun
	err := row.Scan(
		&claimed.Run.ID, &claimed.Run.JobID, &claimed.Run.Status, &claimed.Run.Trigger, &claimed.Run.Attempt,
		&claimed.Run.ScheduledFor, &claimed.Run.StartedAt, &claimed.Run.FinishedAt, &claimed.Run.Error,
		&claimed.Run.Result, &claimed.Run.Progress, &claimed.Run.Checkpoint, &claimed.Run.ErrorDetails,
		&claimed.Run.WorkerID, &claimed.Run.HeartbeatAt, &claimed.Run.LeaseUntil, &claimed.Run.CreatedAt,
		&claimed.Job.ID, &claimed.Job.Name, &claimed.Job.Description, &claimed.Job.JobType, &claimed.Job.Enabled,
		&claimed.Job.IsSystem, &claimed.Job.ScheduleKind, &claimed.Job.CronExpr, &claimed.Job.Timezone,
		&claimed.Job.IntervalSeconds, &claimed.Job.RunAt, &claimed.Job.OverlapPolicy, &claimed.Job.MisfirePolicy,
		&claimed.Job.TimeoutSeconds, &claimed.Job.MaxAttempts, &claimed.Job.Params, &claimed.Job.NextRunAt,
		&claimed.Job.LastRunAt, &claimed.Job.DeletedAt, &claimed.Job.CreatedAt, &claimed.Job.UpdatedAt)
	if err != nil {
		return ClaimedRun{}, err
	}
	return claimed, nil
}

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
		var lastRunAt *time.Time
		if fire {
			inserted, err := insertRunRow(ctx, tx, Run{
				JobID:        job.ID,
				Status:       RunPending,
				Trigger:      TriggerSchedule,
				Attempt:      1,
				ScheduledFor: job.NextRunAt,
			}, true)
			switch {
			case errors.Is(err, ErrActiveRun) && job.ScheduleKind == KindOnce:
				continue
			case errors.Is(err, ErrActiveRun):
			case err != nil:
				return nil, err
			default:
				lastRunAt = inserted.ScheduledFor
				fired = append(fired, job)
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE scheduled_jobs SET next_run_at = $2, enabled = $3, last_run_at = coalesce($4, last_run_at),
			updated_at = now()
			WHERE id = $1`, job.ID, next, enabled, lastRunAt); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return fired, nil
}

// ClaimNextRun marks the oldest pending run whose job type is not in
// skipTypes as running for workerID and returns it with its job definition.
// skipTypes carries the types this executor already has in flight, so a
// second run of the same exchange stays pending and lease-free until the
// first ends. A concurrent claimer skips the row this one locked, so two
// executors never own the same run. No runnable pending run reports false.
func (s *PgStore) ClaimNextRun(ctx context.Context, workerID string, lease time.Duration, skipTypes []string) (ClaimedRun, bool, error) {
	// pgx encodes nil as SQL NULL, and `job_type <> ALL(NULL)` matches no
	// row, so an empty filter must still be an empty array.
	if skipTypes == nil {
		skipTypes = []string{}
	}
	claimed, err := scanClaimedRun(s.pool.QueryRow(ctx, claimNextSQL, workerID, lease.String(), skipTypes))
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimedRun{}, false, nil
	}
	if err != nil {
		return ClaimedRun{}, false, err
	}
	return claimed, true, nil
}

// RecoverStaleRuns returns the runs whose lease expired to pending so the
// next claim picks them up, and bumps their attempt counter: the checkpoint
// still holds, so the next executor resumes instead of restarting. A run
// that already spent its last attempt is finished as an error instead of
// being requeued forever. Recovery counts what the one batched sweep did.
func (s *PgStore) RecoverStaleRuns(ctx context.Context) (Recovery, error) {
	rows, err := s.pool.Query(ctx, recoverSQL, recoverLimit)
	if err != nil {
		return Recovery{}, err
	}
	defer rows.Close()
	recovery := Recovery{}
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return Recovery{}, err
		}
		switch status {
		case RunPending:
			recovery.Requeued++
		case RunError:
			recovery.Exhausted++
		}
	}
	if err := rows.Err(); err != nil {
		return Recovery{}, err
	}
	return recovery, nil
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

// SaveProgress writes progress and checkpoint of an owned running run,
// renews its lease, and reports whether the executor still owns it.
func (s *PgStore) SaveProgress(ctx context.Context, runID uuid.UUID, workerID string, lease time.Duration, update ProgressUpdate) (bool, error) {
	progress, checkpoint := update.Progress, update.Checkpoint
	if len(progress) == 0 {
		progress = json.RawMessage(`{}`)
	}
	if len(checkpoint) == 0 {
		checkpoint = json.RawMessage(`{}`)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET progress = $3::jsonb, checkpoint = $4::jsonb, heartbeat_at = now(),
			lease_until = now() + $5::interval
		WHERE id = $1 AND worker_id = $2 AND status = 'running'`, runID, workerID, string(progress), string(checkpoint),
		lease.String())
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
	// ContinuationCheckpoint, when set on a successful or timed-out run,
	// queues one more run of the same job in the same transaction. A
	// resumable job that stopped before its work ended (the quote loader at
	// its time budget, or a container restart cutting a run short) hands its
	// cursor here, so a deep backfill runs on by itself instead of waiting
	// for an admin to press Run again.
	ContinuationCheckpoint json.RawMessage
}

// FinishRun writes the terminal state of an owned running run and clears its
// lease. A run already finished by someone else (cancelled, or recovered and
// run again) is left untouched and reports false.
//
// With ContinuationCheckpoint set the finish and the next pending run of the
// same job commit together: the continuation carries the cursor and starts
// with trigger "continue"; if the job already has an active run the
// continuation is skipped and the current run still finishes.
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
	if len(outcome.ContinuationCheckpoint) == 0 ||
		(outcome.Status != RunSuccess && outcome.Status != RunTimeout) {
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

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var jobID uuid.UUID
	err = tx.QueryRow(ctx, `
		UPDATE job_runs SET
			status = $3, result = $4::jsonb, error = $5, error_details = $6::jsonb, progress = $7::jsonb,
			finished_at = now(), lease_until = NULL, heartbeat_at = now()
		WHERE id = $1 AND worker_id = $2 AND status = 'running'
		RETURNING job_id`,
		runID, workerID, outcome.Status, string(result), outcome.Error, string(details), string(progress)).Scan(&jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := insertRunRow(ctx, tx, Run{
		JobID:      jobID,
		Status:     RunPending,
		Trigger:    TriggerContinue,
		Attempt:    1,
		Checkpoint: outcome.ContinuationCheckpoint,
	}, true); err != nil && !errors.Is(err, ErrActiveRun) {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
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
