BEGIN;

CREATE SCHEMA IF NOT EXISTS trading_helper;

CREATE TABLE IF NOT EXISTS trading_helper.schema_migrations (
    version text PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS trading_helper.users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider text NOT NULL,
    provider_user_id text NOT NULL,
    login text NOT NULL,
    name text,
    avatar_url text,
    role text NOT NULL DEFAULT 'trader' CHECK (role IN ('admin', 'trader', 'researcher')),
    is_allowed boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    UNIQUE (provider, provider_user_id)
);

CREATE TABLE IF NOT EXISTS trading_helper.sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES trading_helper.users (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    user_agent text,
    ip text
);

CREATE TABLE IF NOT EXISTS trading_helper.service_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    label text NOT NULL,
    token_hash text NOT NULL UNIQUE,
    scopes text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);

CREATE INDEX IF NOT EXISTS sessions_user_id_idx ON trading_helper.sessions (user_id);

INSERT INTO trading_helper.schema_migrations (version) VALUES ('001_auth');

COMMIT;
