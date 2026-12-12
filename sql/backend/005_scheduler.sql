BEGIN;

CREATE TABLE IF NOT EXISTS backtestthis.scheduled_jobs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    job_type text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    is_system boolean NOT NULL DEFAULT false,
    schedule_kind text NOT NULL CHECK (schedule_kind IN ('cron', 'interval', 'once')),
    cron_expr text,
    timezone text,
    interval_seconds integer,
    run_at timestamptz,
    overlap_policy text NOT NULL DEFAULT 'forbid' CHECK (overlap_policy IN ('forbid', 'allow')),
    misfire_policy text NOT NULL DEFAULT 'skip' CHECK (misfire_policy IN ('skip', 'run_once')),
    timeout_seconds integer NOT NULL,
    max_attempts integer NOT NULL,
    params jsonb NOT NULL DEFAULT '{}',
    next_run_at timestamptz,
    last_run_at timestamptz,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS scheduled_jobs_name_unique
    ON backtestthis.scheduled_jobs (lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS backtestthis.job_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id uuid NOT NULL REFERENCES backtestthis.scheduled_jobs (id),
    status text NOT NULL CHECK (status IN ('pending', 'running', 'success', 'error', 'timeout', 'cancelled')),
    "trigger" text NOT NULL CHECK ("trigger" IN ('schedule', 'manual')),
    attempt integer NOT NULL DEFAULT 1,
    scheduled_for timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    error text,
    result jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS job_runs_job_id_created_at_idx
    ON backtestthis.job_runs (job_id, created_at DESC);

INSERT INTO backtestthis.schema_migrations (version) VALUES ('005_scheduler');

COMMIT;
