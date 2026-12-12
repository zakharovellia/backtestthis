BEGIN;

CREATE SCHEMA IF NOT EXISTS backtestthis;

CREATE TABLE IF NOT EXISTS backtestthis.instrument_templates (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    name text NOT NULL,
    instruments jsonb NOT NULL DEFAULT '[]',
    is_system boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A template name is unique per owner, case-insensitively. System
-- templates carry no user_id and stay outside the constraint.
CREATE UNIQUE INDEX IF NOT EXISTS instrument_templates_user_name_idx
    ON backtestthis.instrument_templates (user_id, lower(name))
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS instrument_templates_is_system_idx
    ON backtestthis.instrument_templates (is_system);

CREATE TABLE IF NOT EXISTS backtestthis.session_notes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    note_date date NOT NULL,
    symbol text,
    author_user_id uuid NOT NULL REFERENCES backtestthis.users (id),
    author text NOT NULL,
    note_text text NOT NULL,
    tags text[] NOT NULL DEFAULT '{}',
    rating smallint CHECK (rating BETWEEN 1 AND 5),
    day_type text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS session_notes_note_date_idx
    ON backtestthis.session_notes (note_date DESC, created_at DESC);

INSERT INTO backtestthis.schema_migrations (version) VALUES ('003_workspace');

COMMIT;
