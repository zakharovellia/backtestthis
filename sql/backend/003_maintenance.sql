-- Исполнитель фоновых заданий (контейнер maintenance) работает с теми же
-- таблицами scheduled_jobs и job_runs, что и API расписаний: отдельная
-- схема дала бы второй источник правды. Здесь добавлено то, чего не хватало
-- исполнителю: прогресс, чекпоинт для идемпотентного продолжения, аренда
-- строки прогона (воркер, heartbeat, lease_until) и индекс для выборки
-- должных заданий. Файл идемпотентен: повторный запуск ничего не меняет.
BEGIN;

ALTER TABLE backtestthis.job_runs
    ADD COLUMN IF NOT EXISTS progress jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS checkpoint jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS error_details jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS worker_id text,
    ADD COLUMN IF NOT EXISTS heartbeat_at timestamptz,
    ADD COLUMN IF NOT EXISTS lease_until timestamptz;

-- Захват прогона берёт самую раннюю pending-строку; просроченную аренду
-- ищут по lease_until среди running.
CREATE INDEX IF NOT EXISTS job_runs_pending_idx
    ON backtestthis.job_runs (scheduled_for, created_at)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS job_runs_running_lease_idx
    ON backtestthis.job_runs (lease_until)
    WHERE status = 'running';

-- Сверка должных заданий читает next_run_at только у живых включённых строк.
CREATE INDEX IF NOT EXISTS scheduled_jobs_due_idx
    ON backtestthis.scheduled_jobs (next_run_at)
    WHERE deleted_at IS NULL AND enabled;

INSERT INTO backtestthis.schema_migrations (version) VALUES ('003_maintenance')
ON CONFLICT (version) DO NOTHING;

COMMIT;
