BEGIN;

CREATE TABLE IF NOT EXISTS backtestthis.account_snapshots (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES backtestthis.provider_accounts (id) ON DELETE CASCADE,
    equity numeric,
    day_pnl numeric,
    open_pnl numeric,
    margin_pct numeric,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS account_snapshots_account_created_idx
    ON backtestthis.account_snapshots (account_id, created_at DESC);

INSERT INTO backtestthis.schema_migrations (version) VALUES ('006_account');

COMMIT;
