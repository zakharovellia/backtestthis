BEGIN;

CREATE TABLE IF NOT EXISTS backtestthis.strategy_runtime (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    name text NOT NULL,
    status text NOT NULL DEFAULT 'stopped',
    paused boolean NOT NULL DEFAULT false,
    heartbeat_at timestamptz,
    error text,
    requires_manual boolean NOT NULL DEFAULT false,
    instruments jsonb NOT NULL DEFAULT '[]',
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS backtestthis.strategy_pnl_points (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id uuid NOT NULL REFERENCES backtestthis.strategy_runtime (id) ON DELETE CASCADE,
    at timestamptz NOT NULL,
    pnl_pct numeric NOT NULL
);

CREATE INDEX IF NOT EXISTS strategy_pnl_points_strategy_at_idx
    ON backtestthis.strategy_pnl_points (strategy_id, at);

CREATE TABLE IF NOT EXISTS backtestthis.positions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    status text NOT NULL,
    symbol text NOT NULL,
    strategy_id uuid REFERENCES backtestthis.strategy_runtime (id) ON DELETE SET NULL,
    strategy_name text NOT NULL,
    side text NOT NULL,
    qty numeric NOT NULL,
    entry_price numeric NOT NULL,
    current_price numeric,
    pnl numeric,
    stop_loss numeric,
    take_profit numeric,
    stopped boolean NOT NULL DEFAULT false,
    opened_at timestamptz NOT NULL,
    requires_manual boolean NOT NULL DEFAULT false
);

CREATE INDEX IF NOT EXISTS positions_strategy_id_idx
    ON backtestthis.positions (strategy_id);

CREATE TABLE IF NOT EXISTS backtestthis.execution_journal (
    id bigserial PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('event', 'order', 'closed')),
    strategy_id uuid REFERENCES backtestthis.strategy_runtime (id) ON DELETE SET NULL,
    symbol text,
    message text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS execution_journal_created_id_idx
    ON backtestthis.execution_journal (created_at DESC, id DESC);

INSERT INTO backtestthis.schema_migrations (version) VALUES ('007_live');

COMMIT;
