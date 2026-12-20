package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store persists scheduled jobs and their runs.
type Store interface {
	ListJobs(ctx context.Context) ([]Job, error)
	GetJob(ctx context.Context, id uuid.UUID) (Job, error)
	InsertJob(ctx context.Context, job Job) (Job, error)
	UpdateJob(ctx context.Context, job Job, expectedUpdatedAt time.Time) (Job, error)
	DeleteJob(ctx context.Context, id uuid.UUID) error
	InsertRun(ctx context.Context, run Run, forbidOverlap bool) (Run, error)
	ListRuns(ctx context.Context, filter RunsFilter) ([]Run, int, error)
	GetRun(ctx context.Context, id uuid.UUID) (Run, error)
	CancelRun(ctx context.Context, id uuid.UUID) (Run, error)
}

// ExecutorStore is the maintenance executor's store surface: the due-work
// sweep, one-run claims under a lease, and the ownership-checked writes of a
// running run.
type ExecutorStore interface {
	EnqueueDueRuns(ctx context.Context, now time.Time) ([]Job, error)
	// ClaimNextRun takes the oldest pending run whose job type is not in
	// skipTypes, the types this executor already has in flight.
	ClaimNextRun(ctx context.Context, workerID string, lease time.Duration, skipTypes []string) (ClaimedRun, bool, error)
	RecoverStaleRuns(ctx context.Context) (Recovery, error)
	Heartbeat(ctx context.Context, runID uuid.UUID, workerID string, lease time.Duration) (bool, error)
	SaveProgress(ctx context.Context, runID uuid.UUID, workerID string, lease time.Duration, update ProgressUpdate) (bool, error)
	FinishRun(ctx context.Context, runID uuid.UUID, workerID string, outcome RunOutcome) (bool, error)
}

// Recovery counts what one stale-lease sweep did: runs put back in the queue
// and runs that already spent their last attempt.
type Recovery struct {
	Requeued  int
	Exhausted int
}

const jobColumns = `id, name, description, job_type, enabled, is_system, schedule_kind, cron_expr, timezone,
	interval_seconds, run_at, overlap_policy, misfire_policy, timeout_seconds, max_attempts, params,
	next_run_at, last_run_at, deleted_at, created_at, updated_at`

const runColumns = `id, job_id, status, "trigger", attempt, scheduled_for, started_at, finished_at, error, result,
	progress, checkpoint, error_details, worker_id, heartbeat_at, lease_until, created_at`

// uniqueViolation is the PostgreSQL error code for unique constraint
// violations, here the case-insensitive job name index.
const uniqueViolation = "23505"

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

var (
	_ Store         = (*PgStore)(nil)
	_ ExecutorStore = (*PgStore)(nil)
)

// ListJobs reads every non-deleted job with its last run, system first,
// then by lower(name).
func (s *PgStore) ListJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+jobColumns+` FROM scheduled_jobs
		WHERE deleted_at IS NULL
		ORDER BY is_system DESC, lower(name)`)
	if err != nil {
		return nil, err
	}
	jobs := []Job{}
	ids := []uuid.UUID{}
	var scanErr error
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			scanErr = err
			break
		}
		jobs = append(jobs, job)
		ids = append(ids, job.ID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if len(jobs) == 0 {
		return jobs, nil
	}
	runRows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (job_id) `+runColumns+` FROM job_runs
		WHERE job_id = ANY($1)
		ORDER BY job_id, created_at DESC, id DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer runRows.Close()
	lastByJob := map[uuid.UUID]Run{}
	for runRows.Next() {
		run, err := scanRun(runRows)
		if err != nil {
			return nil, err
		}
		lastByJob[run.JobID] = run
	}
	if err := runRows.Err(); err != nil {
		return nil, err
	}
	for i := range jobs {
		if run, ok := lastByJob[jobs[i].ID]; ok {
			jobs[i].LastRun = &run
		}
	}
	return jobs, nil
}

// GetJob reads one non-deleted job by id.
func (s *PgStore) GetJob(ctx context.Context, id uuid.UUID) (Job, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM scheduled_jobs WHERE id = $1 AND deleted_at IS NULL`, id)
	job, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	return job, nil
}

// InsertJob inserts a job row; a name collision with a live job reports
// ErrDuplicateName.
func (s *PgStore) InsertJob(ctx context.Context, job Job) (Job, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO scheduled_jobs
			(name, description, job_type, enabled, is_system, schedule_kind, cron_expr, timezone, interval_seconds,
			run_at, overlap_policy, misfire_policy, timeout_seconds, max_attempts, params, next_run_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING `+jobColumns,
		job.Name, job.Description, job.JobType, job.Enabled, job.IsSystem, job.ScheduleKind, job.CronExpr, job.Timezone,
		job.IntervalSeconds, job.RunAt, job.OverlapPolicy, job.MisfirePolicy, job.TimeoutSeconds,
		job.MaxAttempts, job.Params, job.NextRunAt)
	created, err := scanJob(row)
	if err != nil {
		return Job{}, mapInsertError(err)
	}
	return created, nil
}

// UpdateJob writes the full job row back under an optimistic lock: the
// stored updated_at must match the client's value at second precision, the
// contract's timestamp precision. A stale value reports ErrStaleUpdate, a
// missing or deleted job ErrNotFound, a name collision ErrDuplicateName.
func (s *PgStore) UpdateJob(ctx context.Context, job Job, expectedUpdatedAt time.Time) (Job, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE scheduled_jobs SET
			name = $2, description = $3, enabled = $4, schedule_kind = $5, cron_expr = $6, timezone = $7,
			interval_seconds = $8, run_at = $9, overlap_policy = $10, misfire_policy = $11,
			params = $12, next_run_at = $13, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL AND date_trunc('second', updated_at) = $14
		RETURNING `+jobColumns,
		job.ID, job.Name, job.Description, job.Enabled, job.ScheduleKind, job.CronExpr, job.Timezone,
		job.IntervalSeconds, job.RunAt, job.OverlapPolicy, job.MisfirePolicy, job.Params,
		job.NextRunAt, expectedUpdatedAt)
	updated, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE id = $1 AND deleted_at IS NULL)`,
			job.ID).Scan(&exists); err != nil {
			return Job{}, err
		}
		if exists {
			return Job{}, ErrStaleUpdate
		}
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, mapInsertError(err)
	}
	return updated, nil
}

// DeleteJob soft-deletes a job and cancels its pending and running runs in
// one transaction. Missing and already deleted jobs delete as no-ops.
func (s *PgStore) DeleteJob(ctx context.Context, id uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		UPDATE scheduled_jobs
		SET deleted_at = now(), enabled = false, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE job_runs
		SET status = 'cancelled', finished_at = now(), lease_until = NULL
		WHERE job_id = $1 AND status IN ('pending', 'running')`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// querier is the QueryRow surface shared by the pool and a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// InsertRun inserts a run row. With forbidOverlap set, the active-run check
// and the insert run in one transaction that locks the job row first, so
// concurrent manual runs of a forbid job serialize instead of racing past
// the check. Without it, inserts are unconditional.
func (s *PgStore) InsertRun(ctx context.Context, run Run, forbidOverlap bool) (Run, error) {
	if !forbidOverlap {
		return insertRunRow(ctx, s.pool, run, false)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback(ctx)
	var locked bool
	err = tx.QueryRow(ctx,
		`SELECT true FROM scheduled_jobs WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		run.JobID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	inserted, err := insertRunRow(ctx, tx, run, true)
	if err != nil {
		return Run{}, err
	}
	return inserted, tx.Commit(ctx)
}

// insertRunRow inserts the run; with checkActive set, no row returns when
// the job already has a pending or running run. A run with no checkpoint of
// its own inherits the latest finished non-cancelled run's cursor, so a new
// attempt resumes where the previous one stopped; with no such run the {}
// default stays. Progress, result, error, worker_id, and the lease fields
// keep their defaults until an executor claims and writes the run.
func insertRunRow(ctx context.Context, db querier, run Run, checkActive bool) (Run, error) {
	args := []any{run.JobID, run.Status, run.Trigger, run.Attempt, run.ScheduledFor}
	checkpoint := `coalesce((
			SELECT CASE
				WHEN coalesce(previous.error_details->>'code', '') IN ('attempts_exhausted', 'handler_panic')
					THEN '{}'::jsonb
				ELSE previous.checkpoint
			END
			FROM job_runs previous
			WHERE previous.job_id = $1 AND previous.status IN ('success', 'error', 'timeout')
			ORDER BY previous.created_at DESC, previous.id DESC
			LIMIT 1), '{}'::jsonb)`
	if len(run.Checkpoint) > 0 {
		checkpoint = `$6::jsonb`
		args = append(args, string(run.Checkpoint))
	}
	query := `
		INSERT INTO job_runs (job_id, status, "trigger", attempt, scheduled_for, checkpoint)
		SELECT $1, $2, $3, $4, $5, ` + checkpoint
	if checkActive {
		query += `
		WHERE NOT EXISTS (
			SELECT 1 FROM job_runs WHERE job_id = $1 AND status IN ('pending', 'running')
		)`
	}
	query += `
		RETURNING ` + runColumns
	row := db.QueryRow(ctx, query, args...)
	inserted, err := scanRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrActiveRun
	}
	if err != nil {
		return Run{}, err
	}
	return inserted, nil
}

// ListRuns reads runs newest first with the total count over the filter.
func (s *PgStore) ListRuns(ctx context.Context, filter RunsFilter) ([]Run, int, error) {
	where := " WHERE TRUE"
	args := []any{}
	if filter.JobID != nil {
		args = append(args, *filter.JobID)
		where += fmt.Sprintf(" AND job_id = $%d", len(args))
	}
	if filter.Status != nil {
		args = append(args, *filter.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM job_runs`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, filter.Limit, filter.Offset)
	rows, err := s.pool.Query(ctx, `
		SELECT `+runColumns+`
		FROM job_runs`+where+`
		ORDER BY created_at DESC, id DESC
		LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, 0, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return runs, total, nil
}

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.Name, &j.Description, &j.JobType, &j.Enabled, &j.IsSystem, &j.ScheduleKind,
		&j.CronExpr, &j.Timezone, &j.IntervalSeconds, &j.RunAt, &j.OverlapPolicy, &j.MisfirePolicy,
		&j.TimeoutSeconds, &j.MaxAttempts, &j.Params, &j.NextRunAt, &j.LastRunAt, &j.DeletedAt,
		&j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return Job{}, err
	}
	return j, nil
}

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.JobID, &r.Status, &r.Trigger, &r.Attempt, &r.ScheduledFor,
		&r.StartedAt, &r.FinishedAt, &r.Error, &r.Result, &r.Progress, &r.Checkpoint,
		&r.ErrorDetails, &r.WorkerID, &r.HeartbeatAt, &r.LeaseUntil, &r.CreatedAt)
	if err != nil {
		return Run{}, err
	}
	return r, nil
}

// mapInsertError converts a unique violation on the job name to
// ErrDuplicateName and passes everything else through.
func mapInsertError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrDuplicateName
	}
	return err
}
