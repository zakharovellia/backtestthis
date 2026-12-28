-- Единственная миграция: полная схема и данные платформы. Накатывается при
-- каждом запуске migrate и идемпотентно доводит и свежую, и ранее
-- инициализированную базу до одной и той же схемы. Секретов подключений здесь
-- нет, их пользователь вводит в интерфейсе.
BEGIN;

-- Сериализуем параллельные применения миграции (тесты и несколько контейнеров).
DO $$ BEGIN PERFORM pg_advisory_xact_lock(775511); END $$;

CREATE SCHEMA IF NOT EXISTS backtestthis;

CREATE TABLE IF NOT EXISTS backtestthis.schema_migrations (
    version text PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS backtestthis.users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider text NOT NULL,
    provider_user_id text NOT NULL,
    login text NOT NULL,
    name text,
    avatar_url text,
    role text NOT NULL DEFAULT 'trader' CHECK (role IN ('admin', 'trader', 'researcher')),
    is_allowed boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    UNIQUE (provider, provider_user_id)
);

CREATE TABLE IF NOT EXISTS backtestthis.sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    user_agent text,
    ip text
);

CREATE INDEX IF NOT EXISTS sessions_user_id_idx ON backtestthis.sessions (user_id);

CREATE TABLE IF NOT EXISTS backtestthis.service_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    label text NOT NULL,
    token_hash text NOT NULL UNIQUE,
    scopes text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);

CREATE TABLE IF NOT EXISTS backtestthis.exchanges (
    code text PRIMARY KEY,
    timezone text NOT NULL,
    is_24_7 boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS backtestthis.trading_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_code text NOT NULL REFERENCES backtestthis.exchanges (code),
    weekday smallint NOT NULL CHECK (weekday BETWEEN 1 AND 7),
    start_time time,
    end_time time,
    UNIQUE (exchange_code, weekday, start_time)
);

CREATE TABLE IF NOT EXISTS backtestthis.special_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_code text NOT NULL REFERENCES backtestthis.exchanges (code),
    session_date date NOT NULL,
    start_time time,
    end_time time,
    is_closed boolean NOT NULL DEFAULT false,
    UNIQUE (exchange_code, session_date)
);

CREATE TABLE IF NOT EXISTS backtestthis.market_holidays (
    exchange_code text NOT NULL REFERENCES backtestthis.exchanges (code),
    holiday_date date NOT NULL,
    holiday_name text,
    PRIMARY KEY (exchange_code, holiday_date)
);

CREATE TABLE IF NOT EXISTS backtestthis.symbols (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_code text NOT NULL REFERENCES backtestthis.exchanges (code),
    symbol text NOT NULL,
    type text,
    country text,
    tick_size double precision CHECK (tick_size > 0),
    point_value double precision CHECK (point_value > 0),
    lot_size double precision CHECK (lot_size > 0),
    is_active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (exchange_code, symbol)
);

CREATE INDEX IF NOT EXISTS symbols_symbol_idx ON backtestthis.symbols (symbol);

CREATE TABLE IF NOT EXISTS backtestthis.quotes (
    symbol_id uuid NOT NULL REFERENCES backtestthis.symbols (id) ON DELETE CASCADE,
    "interval" text NOT NULL CHECK ("interval" IN ('1min', '1D')),
    datetime timestamptz NOT NULL,
    open numeric,
    high numeric,
    low numeric,
    close numeric,
    volume numeric,
    PRIMARY KEY (symbol_id, "interval", datetime)
);

-- The primary key index already covers the per-symbol scans the code makes,
-- including ORDER BY datetime DESC (btree scans backwards). The separate
-- descending index was an exact duplicate that doubled index maintenance and
-- disk use on a table of hundreds of millions of minute bars.
DROP INDEX IF EXISTS backtestthis.quotes_symbol_interval_datetime_idx;

-- Bounds of the Parquet partitions: the newest and oldest stored instant of a
-- symbol and interval. The bars themselves live in Parquet files; this small
-- table is the index the loader, the streamer and the API read instead of
-- opening partition footers on every request. The catalog keeps symbol_id, so
-- a partition directory is named <exchange>/<interval>/<symbol> in the files.
CREATE TABLE IF NOT EXISTS backtestthis.quote_bounds (
    symbol_id uuid NOT NULL REFERENCES backtestthis.symbols (id) ON DELETE CASCADE,
    "interval" text NOT NULL CHECK ("interval" IN ('1min', '1D')),
    oldest timestamptz NOT NULL,
    newest timestamptz NOT NULL,
    PRIMARY KEY (symbol_id, "interval")
);

CREATE TABLE IF NOT EXISTS backtestthis.instrument_templates (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    name text NOT NULL,
    instruments jsonb NOT NULL DEFAULT '[]',
    is_system boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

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

CREATE TABLE IF NOT EXISTS backtestthis.providers (
    code text PRIMARY KEY,
    name text NOT NULL,
    quote_load boolean NOT NULL DEFAULT false,
    trading_auth boolean NOT NULL DEFAULT false,
    service_required boolean NOT NULL DEFAULT false,
    default_currency text,
    history_depth_days integer
);

CREATE TABLE IF NOT EXISTS backtestthis.provider_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code text NOT NULL REFERENCES backtestthis.providers (code),
    user_id uuid REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    label text NOT NULL,
    settings jsonb NOT NULL DEFAULT '{}',
    is_active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS provider_connections_service_active_idx
    ON backtestthis.provider_connections (provider_code)
    WHERE user_id IS NULL AND is_active;

CREATE INDEX IF NOT EXISTS provider_connections_user_idx
    ON backtestthis.provider_connections (user_id);

CREATE TABLE IF NOT EXISTS backtestthis.provider_connection_secrets (
    connection_id uuid NOT NULL REFERENCES backtestthis.provider_connections (id) ON DELETE CASCADE,
    field_key text NOT NULL,
    key_version smallint NOT NULL DEFAULT 1,
    nonce bytea NOT NULL,
    ciphertext bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, field_key)
);

CREATE TABLE IF NOT EXISTS backtestthis.provider_endpoints (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code text NOT NULL REFERENCES backtestthis.providers (code),
    channel text NOT NULL CHECK (channel IN ('quotes', 'history', 'trading')),
    protocol text,
    url text NOT NULL,
    is_active boolean NOT NULL DEFAULT true
);

CREATE UNIQUE INDEX IF NOT EXISTS provider_endpoints_active_idx
    ON backtestthis.provider_endpoints (provider_code, channel)
    WHERE is_active;

CREATE TABLE IF NOT EXISTS backtestthis.provider_exchanges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_code text NOT NULL REFERENCES backtestthis.exchanges (code),
    channel text NOT NULL DEFAULT 'quotes',
    provider_code text NOT NULL REFERENCES backtestthis.providers (code),
    priority integer NOT NULL DEFAULT 100,
    is_active boolean NOT NULL DEFAULT true,
    UNIQUE (exchange_code, channel, provider_code)
);

CREATE TABLE IF NOT EXISTS backtestthis.provider_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id uuid NOT NULL REFERENCES backtestthis.provider_connections (id) ON DELETE CASCADE,
    provider_code text NOT NULL REFERENCES backtestthis.providers (code),
    external_account_id text NOT NULL,
    label text NOT NULL,
    currency text NOT NULL,
    is_active boolean NOT NULL DEFAULT true,
    risk_pct numeric(5,2) NOT NULL DEFAULT 1.0 CHECK (risk_pct > 0 AND risk_pct <= 100),
    max_daily_loss_pct numeric(5,2) CHECK (max_daily_loss_pct > 0 AND max_daily_loss_pct <= 100),
    max_positions integer CHECK (max_positions >= 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_code, external_account_id)
);

CREATE INDEX IF NOT EXISTS provider_accounts_connection_idx
    ON backtestthis.provider_accounts (connection_id);

CREATE TABLE IF NOT EXISTS backtestthis.execution_settings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES backtestthis.provider_accounts (id),
    is_active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id)
);

CREATE TABLE IF NOT EXISTS backtestthis.symbol_provider_mappings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    symbol_id uuid NOT NULL REFERENCES backtestthis.symbols (id) ON DELETE CASCADE,
    provider_code text NOT NULL REFERENCES backtestthis.providers (code),
    external_symbol text NOT NULL,
    external_market text,
    is_active boolean NOT NULL DEFAULT true,
    valid_from date NOT NULL DEFAULT current_date,
    valid_to date,
    UNIQUE (symbol_id, provider_code, external_symbol)
);

CREATE INDEX IF NOT EXISTS symbol_provider_mappings_symbol_idx
    ON backtestthis.symbol_provider_mappings (symbol_id);

CREATE INDEX IF NOT EXISTS symbol_provider_mappings_provider_idx
    ON backtestthis.symbol_provider_mappings (provider_code);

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
    "trigger" text NOT NULL CHECK ("trigger" IN ('schedule', 'manual', 'continue')),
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

-- Продолжение (trigger = 'continue') исполнитель ставит сам, когда прогон
-- упёрся в свой таймаут с недогруженным курсором. Ограничение уже созданной
-- таблицы обновляется отдельно: CREATE TABLE IF NOT EXISTS её не трогает.
ALTER TABLE backtestthis.job_runs DROP CONSTRAINT IF EXISTS job_runs_trigger_check;
ALTER TABLE backtestthis.job_runs
    ADD CONSTRAINT job_runs_trigger_check CHECK ("trigger" IN ('schedule', 'manual', 'continue'));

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

-- Реестр провайдеров: возможности заданы кодом, строки нужны для ссылок.
INSERT INTO backtestthis.providers (code, name, quote_load, trading_auth, service_required, default_currency) VALUES
    ('finam', 'Finam', true, true, true, 'RUB'),
    ('t-invest', 'T-Invest', true, true, true, 'RUB'),
    ('hyperliquid', 'Hyperliquid', true, true, false, 'USDC'),
    ('bybit', 'Bybit', true, false, false, NULL),
    ('tradingview', 'TradingView', false, false, false, NULL)
ON CONFLICT (code) DO NOTHING;

-- Биржи. Время и режим работы уточняются из данных платформы.
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
    ('BYBIT', 'UTC', true),
    ('HYPERLIQUID', 'UTC', true),
    ('MOEX', 'Europe/Moscow', false),
    ('NASDAQ', 'America/New_York', false),
    ('NYSE', 'America/New_York', false)
ON CONFLICT (code) DO UPDATE
    SET timezone = EXCLUDED.timezone, is_24_7 = EXCLUDED.is_24_7;

-- Ранняя версия схемы ставила MOEX с открытием в 10:00, рабочая сетка в 09:50.
DELETE FROM backtestthis.trading_sessions
    WHERE exchange_code = 'MOEX' AND start_time = '10:00' AND end_time = '18:40';

-- Недельная сетка бирж: основная и вечерняя сессии. Конфликтующие строки
-- не перезаписываются, поэтому ручные правки расписания переживут деплой.
INSERT INTO backtestthis.trading_sessions (exchange_code, weekday, start_time, end_time) VALUES
    ('MOEX', 1, '09:50', '18:40'), ('MOEX', 1, '19:00', '23:50'),
    ('MOEX', 2, '09:50', '18:40'), ('MOEX', 2, '19:00', '23:50'),
    ('MOEX', 3, '09:50', '18:40'), ('MOEX', 3, '19:00', '23:50'),
    ('MOEX', 4, '09:50', '18:40'), ('MOEX', 4, '19:00', '23:50'),
    ('MOEX', 5, '09:50', '18:40'), ('MOEX', 5, '19:00', '23:50'),
    ('NASDAQ', 1, '09:30', '16:00'), ('NASDAQ', 2, '09:30', '16:00'),
    ('NASDAQ', 3, '09:30', '16:00'), ('NASDAQ', 4, '09:30', '16:00'),
    ('NASDAQ', 5, '09:30', '16:00'),
    ('NYSE', 1, '09:30', '16:00'), ('NYSE', 2, '09:30', '16:00'),
    ('NYSE', 3, '09:30', '16:00'), ('NYSE', 4, '09:30', '16:00'),
    ('NYSE', 5, '09:30', '16:00')
ON CONFLICT (exchange_code, weekday, start_time) DO NOTHING;

-- Праздничные неторговые дни бирж (2024–2027). Конфликты не перезаписываются.
INSERT INTO backtestthis.market_holidays (exchange_code, holiday_date, holiday_name) VALUES
    -- MOEX (основные официальные неторговые праздники РФ)
    ('MOEX', '2024-01-01', 'New Year'), ('MOEX', '2024-01-02', 'New Year Holiday'),
    ('MOEX', '2024-01-08', 'Orthodox Christmas Holiday'), ('MOEX', '2024-02-23', 'Defender of the Fatherland Day'),
    ('MOEX', '2024-03-08', 'International Women''s Day'), ('MOEX', '2024-05-01', 'Spring and Labour Day'),
    ('MOEX', '2024-05-09', 'Victory Day'), ('MOEX', '2024-06-12', 'Russia Day'),
    ('MOEX', '2024-11-04', 'Unity Day'),
    ('MOEX', '2025-01-01', 'New Year'), ('MOEX', '2025-01-02', 'New Year Holiday'),
    ('MOEX', '2025-01-07', 'Orthodox Christmas'), ('MOEX', '2025-05-01', 'Spring and Labour Day'),
    ('MOEX', '2025-05-09', 'Victory Day'), ('MOEX', '2025-06-12', 'Russia Day'),
    ('MOEX', '2025-11-04', 'Unity Day'),
    ('MOEX', '2026-01-01', 'New Year'), ('MOEX', '2026-01-02', 'New Year Holiday'),
    ('MOEX', '2026-01-07', 'Orthodox Christmas'), ('MOEX', '2026-02-23', 'Defender of the Fatherland Day'),
    ('MOEX', '2026-03-09', 'International Women''s Day Observed'), ('MOEX', '2026-05-01', 'Spring and Labour Day'),
    ('MOEX', '2026-05-11', 'Victory Day Observed'), ('MOEX', '2026-06-12', 'Russia Day'),
    ('MOEX', '2026-11-04', 'Unity Day'), ('MOEX', '2026-12-31', 'New Year''s Eve'),
    ('MOEX', '2027-01-01', 'New Year'), ('MOEX', '2027-01-04', 'New Year Holiday'),
    ('MOEX', '2027-01-07', 'Orthodox Christmas'), ('MOEX', '2027-02-23', 'Defender of the Fatherland Day'),
    ('MOEX', '2027-03-08', 'International Women''s Day'), ('MOEX', '2027-05-03', 'Spring and Labour Day Observed'),
    ('MOEX', '2027-05-10', 'Victory Day Observed'), ('MOEX', '2027-06-14', 'Russia Day Observed'),
    ('MOEX', '2027-11-04', 'Unity Day'),
    -- NYSE (2024–2027)
    ('NYSE', '2024-01-01', 'New Year''s Day'), ('NYSE', '2024-01-15', 'MLK Day'),
    ('NYSE', '2024-02-19', 'Presidents'' Day'), ('NYSE', '2024-03-29', 'Good Friday'),
    ('NYSE', '2024-05-27', 'Memorial Day'), ('NYSE', '2024-06-19', 'Juneteenth'),
    ('NYSE', '2024-07-04', 'Independence Day'), ('NYSE', '2024-09-02', 'Labor Day'),
    ('NYSE', '2024-11-28', 'Thanksgiving'), ('NYSE', '2024-12-25', 'Christmas'),
    ('NYSE', '2025-01-01', 'New Year''s Day'), ('NYSE', '2025-01-09', 'National Day of Mourning'),
    ('NYSE', '2025-01-20', 'MLK Day'), ('NYSE', '2025-02-17', 'Presidents'' Day'),
    ('NYSE', '2025-04-18', 'Good Friday'), ('NYSE', '2025-05-26', 'Memorial Day'),
    ('NYSE', '2025-06-19', 'Juneteenth'), ('NYSE', '2025-07-04', 'Independence Day'),
    ('NYSE', '2025-09-01', 'Labor Day'), ('NYSE', '2025-11-27', 'Thanksgiving'),
    ('NYSE', '2025-12-25', 'Christmas'),
    ('NYSE', '2026-01-01', 'New Year''s Day'), ('NYSE', '2026-01-19', 'MLK Day'),
    ('NYSE', '2026-02-16', 'Presidents'' Day'), ('NYSE', '2026-04-03', 'Good Friday'),
    ('NYSE', '2026-05-25', 'Memorial Day'), ('NYSE', '2026-06-19', 'Juneteenth'),
    ('NYSE', '2026-07-03', 'Independence Day Observed'), ('NYSE', '2026-09-07', 'Labor Day'),
    ('NYSE', '2026-11-26', 'Thanksgiving'), ('NYSE', '2026-12-25', 'Christmas'),
    ('NYSE', '2027-01-01', 'New Year''s Day'), ('NYSE', '2027-01-18', 'MLK Day'),
    ('NYSE', '2027-02-15', 'Presidents'' Day'), ('NYSE', '2027-03-26', 'Good Friday'),
    ('NYSE', '2027-05-31', 'Memorial Day'), ('NYSE', '2027-06-18', 'Juneteenth Observed'),
    ('NYSE', '2027-07-05', 'Independence Day Observed'), ('NYSE', '2027-09-06', 'Labor Day'),
    ('NYSE', '2027-11-25', 'Thanksgiving'), ('NYSE', '2027-12-24', 'Christmas Observed'),
    -- NASDAQ (2024–2027, совпадает с NYSE)
    ('NASDAQ', '2024-01-01', 'New Year''s Day'), ('NASDAQ', '2024-01-15', 'MLK Day'),
    ('NASDAQ', '2024-02-19', 'Presidents'' Day'), ('NASDAQ', '2024-03-29', 'Good Friday'),
    ('NASDAQ', '2024-05-27', 'Memorial Day'), ('NASDAQ', '2024-06-19', 'Juneteenth'),
    ('NASDAQ', '2024-07-04', 'Independence Day'), ('NASDAQ', '2024-09-02', 'Labor Day'),
    ('NASDAQ', '2024-11-28', 'Thanksgiving'), ('NASDAQ', '2024-12-25', 'Christmas'),
    ('NASDAQ', '2025-01-01', 'New Year''s Day'), ('NASDAQ', '2025-01-09', 'National Day of Mourning'),
    ('NASDAQ', '2025-01-20', 'MLK Day'), ('NASDAQ', '2025-02-17', 'Presidents'' Day'),
    ('NASDAQ', '2025-04-18', 'Good Friday'), ('NASDAQ', '2025-05-26', 'Memorial Day'),
    ('NASDAQ', '2025-06-19', 'Juneteenth'), ('NASDAQ', '2025-07-04', 'Independence Day'),
    ('NASDAQ', '2025-09-01', 'Labor Day'), ('NASDAQ', '2025-11-27', 'Thanksgiving'),
    ('NASDAQ', '2025-12-25', 'Christmas'),
    ('NASDAQ', '2026-01-01', 'New Year''s Day'), ('NASDAQ', '2026-01-19', 'MLK Day'),
    ('NASDAQ', '2026-02-16', 'Presidents'' Day'), ('NASDAQ', '2026-04-03', 'Good Friday'),
    ('NASDAQ', '2026-05-25', 'Memorial Day'), ('NASDAQ', '2026-06-19', 'Juneteenth'),
    ('NASDAQ', '2026-07-03', 'Independence Day Observed'), ('NASDAQ', '2026-09-07', 'Labor Day'),
    ('NASDAQ', '2026-11-26', 'Thanksgiving'), ('NASDAQ', '2026-12-25', 'Christmas'),
    ('NASDAQ', '2027-01-01', 'New Year''s Day'), ('NASDAQ', '2027-01-18', 'MLK Day'),
    ('NASDAQ', '2027-02-15', 'Presidents'' Day'), ('NASDAQ', '2027-03-26', 'Good Friday'),
    ('NASDAQ', '2027-05-31', 'Memorial Day'), ('NASDAQ', '2027-06-18', 'Juneteenth Observed'),
    ('NASDAQ', '2027-07-05', 'Independence Day Observed'), ('NASDAQ', '2027-09-06', 'Labor Day'),
    ('NASDAQ', '2027-11-25', 'Thanksgiving'), ('NASDAQ', '2027-12-24', 'Christmas Observed')
ON CONFLICT (exchange_code, holiday_date) DO NOTHING;

-- Укороченные торговые сессии США (закрытие в 13:00 ET).
INSERT INTO backtestthis.special_sessions (exchange_code, session_date, start_time, end_time, is_closed) VALUES
    ('NYSE', '2024-07-03', '09:30', '13:00', false), ('NYSE', '2024-11-29', '09:30', '13:00', false),
    ('NYSE', '2024-12-24', '09:30', '13:00', false),
    ('NYSE', '2025-07-03', '09:30', '13:00', false), ('NYSE', '2025-11-28', '09:30', '13:00', false),
    ('NYSE', '2025-12-24', '09:30', '13:00', false),
    ('NYSE', '2026-11-27', '09:30', '13:00', false), ('NYSE', '2026-12-24', '09:30', '13:00', false),
    ('NYSE', '2027-11-26', '09:30', '13:00', false),
    ('NASDAQ', '2024-07-03', '09:30', '13:00', false), ('NASDAQ', '2024-11-29', '09:30', '13:00', false),
    ('NASDAQ', '2024-12-24', '09:30', '13:00', false),
    ('NASDAQ', '2025-07-03', '09:30', '13:00', false), ('NASDAQ', '2025-11-28', '09:30', '13:00', false),
    ('NASDAQ', '2025-12-24', '09:30', '13:00', false),
    ('NASDAQ', '2026-11-27', '09:30', '13:00', false), ('NASDAQ', '2026-12-24', '09:30', '13:00', false),
    ('NASDAQ', '2027-11-26', '09:30', '13:00', false)
ON CONFLICT (exchange_code, session_date) DO NOTHING;

-- Адреса провайдеров. backend использует quotes как поток, history как базу
-- для догрузки, trading как базу для REST-проб и чтения состояния счёта:
-- клиенты сами добавляют путь, например /info или /v1/sessions.
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
    ('finam', 'quotes', 'ws', 'wss://api.finam.ru/ws'),
    ('finam', 'history', 'rest', 'https://api.finam.ru'),
    ('finam', 'trading', 'rest', 'https://api.finam.ru'),
    ('t-invest', 'trading', 'rest', 'https://invest-public-api.tbank.ru/rest'),
    ('hyperliquid', 'quotes', 'ws', 'wss://api.hyperliquid.xyz/ws'),
    ('hyperliquid', 'history', 'rest', 'https://api.hyperliquid.xyz/info'),
    ('hyperliquid', 'trading', 'rest', 'https://api.hyperliquid.xyz'),
    ('bybit', 'quotes', 'ws', 'wss://stream.bybit.com/v5/public/linear'),
    ('bybit', 'history', 'rest', 'https://api.bybit.com'),
    ('tradingview', 'history', 'ws', 'wss://data.tradingview.com/socket.io/websocket')
ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
    SET url = EXCLUDED.url, protocol = EXCLUDED.protocol;

-- Маршруты: какой провайдер ведёт биржу. Приоритеты, выставленные вручную,
-- сохраняются.
INSERT INTO backtestthis.provider_exchanges (exchange_code, channel, provider_code, priority) VALUES
    ('BYBIT', 'history', 'bybit', 100),
    ('BYBIT', 'quotes', 'bybit', 100),
    ('HYPERLIQUID', 'history', 'hyperliquid', 100),
    ('HYPERLIQUID', 'instruments', 'hyperliquid', 100),
    ('HYPERLIQUID', 'quotes', 'hyperliquid', 100),
    ('HYPERLIQUID', 'trading', 'hyperliquid', 100),
    ('MOEX', 'history', 'finam', 100),
    ('MOEX', 'quotes', 'finam', 100),
    ('MOEX', 'trading', 'finam', 100),
    ('MOEX', 'history', 't-invest', 200),
    ('MOEX', 'trading', 't-invest', 200),
    ('NASDAQ', 'history', 'tradingview', 100),
    ('NASDAQ', 'quotes', 'finam', 100),
    ('NASDAQ', 'trading', 'finam', 100),
    ('NYSE', 'history', 'tradingview', 100),
    ('NYSE', 'quotes', 'finam', 100),
    ('NYSE', 'trading', 'finam', 100)
ON CONFLICT (exchange_code, channel, provider_code) DO NOTHING;


-- Telegram-привязка пользователя: live-подтверждения приходят в чат.
ALTER TABLE backtestthis.users
    ADD COLUMN IF NOT EXISTS telegram_chat_id bigint,
    ADD COLUMN IF NOT EXISTS telegram_username text;

CREATE UNIQUE INDEX IF NOT EXISTS users_telegram_chat_id_uq
    ON backtestthis.users (telegram_chat_id)
    WHERE telegram_chat_id IS NOT NULL;

-- Исполнитель расписаний: выборка должных включённых заданий.
CREATE INDEX IF NOT EXISTS scheduled_jobs_due_idx
    ON backtestthis.scheduled_jobs (next_run_at)
    WHERE deleted_at IS NULL AND enabled;

-- Аренда прогона задания: прогресс, чекпоинт для идемпотентного продолжения,
-- воркер, heartbeat и срок аренды.
ALTER TABLE backtestthis.job_runs
    ADD COLUMN IF NOT EXISTS progress jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS checkpoint jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS error_details jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS worker_id text,
    ADD COLUMN IF NOT EXISTS heartbeat_at timestamptz,
    ADD COLUMN IF NOT EXISTS lease_until timestamptz;

CREATE INDEX IF NOT EXISTS job_runs_pending_idx
    ON backtestthis.job_runs (scheduled_for, created_at)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS job_runs_running_lease_idx
    ON backtestthis.job_runs (lease_until)
    WHERE status = 'running';

-- Пользовательские индикаторы, стратегии, задачи кодинг-агента и бектесты.
CREATE TABLE IF NOT EXISTS backtestthis.indicators (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9_]{1,63}$'),
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    owner_user_id uuid REFERENCES backtestthis.users (id) ON DELETE SET NULL,
    is_public boolean NOT NULL DEFAULT false,
    active_version_hash text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS indicators_owner_idx
    ON backtestthis.indicators (owner_user_id);

CREATE INDEX IF NOT EXISTS indicators_public_idx
    ON backtestthis.indicators (is_public)
    WHERE is_public;

CREATE TABLE IF NOT EXISTS backtestthis.indicator_versions (
    version_hash text PRIMARY KEY,
    indicator_id uuid NOT NULL REFERENCES backtestthis.indicators (id) ON DELETE CASCADE,
    source text NOT NULL,
    language text NOT NULL DEFAULT 'luau' CHECK (language IN ('luau')),
    scale text NOT NULL CHECK (scale IN ('price', 'separate')),
    output_type text NOT NULL CHECK (output_type IN ('line', 'histogram', 'band', 'composite', 'segments')),
    outputs jsonb NOT NULL DEFAULT '[]',
    params_schema jsonb NOT NULL DEFAULT '[]',
    min_bars integer NOT NULL DEFAULT 0 CHECK (min_bars >= 0),
    resolved_deps jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS indicator_versions_indicator_created_idx
    ON backtestthis.indicator_versions (indicator_id, created_at DESC);

CREATE TABLE IF NOT EXISTS backtestthis.strategies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    owner_user_id uuid REFERENCES backtestthis.users (id) ON DELETE SET NULL,
    is_public boolean NOT NULL DEFAULT false,
    active_version_hash text,
    is_live_trading_on boolean NOT NULL DEFAULT false,
    is_execution_on boolean NOT NULL DEFAULT false,
    is_active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS strategies_owner_idx
    ON backtestthis.strategies (owner_user_id);

CREATE INDEX IF NOT EXISTS strategies_public_idx
    ON backtestthis.strategies (is_public)
    WHERE is_public AND is_active;

CREATE TABLE IF NOT EXISTS backtestthis.strategy_versions (
    version_hash text PRIMARY KEY,
    strategy_id uuid NOT NULL REFERENCES backtestthis.strategies (id) ON DELETE CASCADE,
    source text NOT NULL,
    language text NOT NULL DEFAULT 'luau' CHECK (language IN ('luau')),
    warmup_bars integer NOT NULL DEFAULT 0 CHECK (warmup_bars >= 0),
    params_schema jsonb NOT NULL DEFAULT '[]',
    indicators_manifest jsonb NOT NULL DEFAULT '[]',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS strategy_versions_strategy_created_idx
    ON backtestthis.strategy_versions (strategy_id, created_at DESC);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'indicators_active_version_fk'
          AND connamespace = 'backtestthis'::regnamespace
    ) THEN
        ALTER TABLE backtestthis.indicators
            ADD CONSTRAINT indicators_active_version_fk
            FOREIGN KEY (active_version_hash)
            REFERENCES backtestthis.indicator_versions (version_hash)
            ON DELETE SET NULL
            DEFERRABLE INITIALLY DEFERRED;
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'strategies_active_version_fk'
          AND connamespace = 'backtestthis'::regnamespace
    ) THEN
        ALTER TABLE backtestthis.strategies
            ADD CONSTRAINT strategies_active_version_fk
            FOREIGN KEY (active_version_hash)
            REFERENCES backtestthis.strategy_versions (version_hash)
            ON DELETE SET NULL
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS backtestthis.strategy_generations (
    task_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    strategy_id uuid REFERENCES backtestthis.strategies (id) ON DELETE SET NULL,
    symbol text,
    prompt text NOT NULL,
    external_task_key text,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'error', 'refused', 'cancelled')),
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    max_attempts integer NOT NULL DEFAULT 3 CHECK (max_attempts >= 1),
    draft jsonb,
    error jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS strategy_generations_user_created_idx
    ON backtestthis.strategy_generations (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS strategy_generations_pending_idx
    ON backtestthis.strategy_generations (created_at)
    WHERE status IN ('pending', 'running');

CREATE TABLE IF NOT EXISTS backtestthis.backtest_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id uuid,
    batch_ordinal integer,
    user_id uuid NOT NULL REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    strategy_id uuid REFERENCES backtestthis.strategies (id) ON DELETE SET NULL,
    strategy_name text NOT NULL DEFAULT '',
    version_hash text NOT NULL REFERENCES backtestthis.strategy_versions (version_hash),
    symbol_id uuid NOT NULL REFERENCES backtestthis.symbols (id),
    timeframe text,
    date_from timestamptz NOT NULL,
    date_to timestamptz NOT NULL,
    initial_capital double precision NOT NULL CHECK (initial_capital > 0),
    position_size_pct double precision NOT NULL CHECK (position_size_pct > 0),
    risk_pct double precision CHECK (risk_pct IS NULL OR (risk_pct > 0 AND risk_pct <= 100)),
    commission_pct double precision NOT NULL DEFAULT 0 CHECK (commission_pct >= 0),
    slippage_pct double precision NOT NULL DEFAULT 0 CHECK (slippage_pct >= 0),
    params_snapshot jsonb NOT NULL DEFAULT '{}',
    resolved_deps jsonb NOT NULL DEFAULT '{}',
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'error', 'cancelled')),
    stage text,
    progress_completed integer NOT NULL DEFAULT 0,
    progress_total integer NOT NULL DEFAULT 0,
    net_profit_pct double precision,
    max_drawdown_pct double precision,
    sharpe double precision,
    trade_count integer,
    error text,
    worker_id text,
    heartbeat_at timestamptz,
    lease_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz
);

CREATE INDEX IF NOT EXISTS backtest_runs_pending_idx
    ON backtestthis.backtest_runs (created_at)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS backtest_runs_lease_idx
    ON backtestthis.backtest_runs (lease_until)
    WHERE status = 'running';

CREATE INDEX IF NOT EXISTS backtest_runs_user_created_idx
    ON backtestthis.backtest_runs (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS backtest_runs_strategy_idx
    ON backtestthis.backtest_runs (strategy_id, created_at DESC);

CREATE INDEX IF NOT EXISTS backtest_runs_batch_idx
    ON backtestthis.backtest_runs (batch_id, batch_ordinal)
    WHERE batch_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS backtestthis.backtest_reports (
    run_id uuid PRIMARY KEY REFERENCES backtestthis.backtest_runs (id) ON DELETE CASCADE,
    kpis jsonb NOT NULL DEFAULT '{}',
    equity jsonb NOT NULL DEFAULT '[]',
    monthly_returns jsonb NOT NULL DEFAULT '[]',
    pnl_histogram jsonb NOT NULL DEFAULT '[]',
    markers jsonb NOT NULL DEFAULT '[]',
    markers_truncated boolean NOT NULL DEFAULT false,
    drawings jsonb NOT NULL DEFAULT '[]',
    drawings_truncated boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS backtestthis.backtest_signals (
    run_id uuid NOT NULL REFERENCES backtestthis.backtest_runs (id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    "time" timestamptz NOT NULL,
    side text NOT NULL CHECK (side IN ('buy', 'sell')),
    action text NOT NULL CHECK (action IN ('open', 'add', 'reduce', 'close', 'reverse')),
    qty double precision NOT NULL,
    price double precision NOT NULL,
    position_side text NOT NULL CHECK (position_side IN ('flat', 'long', 'short')),
    position_qty double precision NOT NULL DEFAULT 0,
    avg_price double precision NOT NULL DEFAULT 0,
    stop_loss double precision,
    take_profit double precision,
    commission double precision NOT NULL DEFAULT 0,
    realized_pnl double precision NOT NULL DEFAULT 0,
    realized_pnl_pct double precision NOT NULL DEFAULT 0,
    reason text NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, ordinal)
);

CREATE TABLE IF NOT EXISTS backtestthis.backtest_events (
    run_id uuid NOT NULL REFERENCES backtestthis.backtest_runs (id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    "time" timestamptz NOT NULL,
    kind text NOT NULL,
    is_marker boolean NOT NULL DEFAULT false,
    side text NOT NULL CHECK (side IN ('long', 'short')),
    trade_ordinal integer,
    price double precision,
    stop_loss double precision,
    take_profit double precision,
    qty double precision,
    message text NOT NULL DEFAULT '',
    payload jsonb NOT NULL DEFAULT '{}',
    PRIMARY KEY (run_id, ordinal)
);

CREATE INDEX IF NOT EXISTS backtest_events_run_kind_idx
    ON backtestthis.backtest_events (run_id, kind, ordinal);

-- Live-рантайм стратегий: колонки версии, режима исполнения и параметров.
ALTER TABLE backtestthis.strategy_runtime
    ADD COLUMN IF NOT EXISTS strategy_id uuid REFERENCES backtestthis.strategies (id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS version_hash text REFERENCES backtestthis.strategy_versions (version_hash),
    ADD COLUMN IF NOT EXISTS account_id uuid REFERENCES backtestthis.provider_accounts (id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS execution_mode text NOT NULL DEFAULT 'confirm',
    ADD COLUMN IF NOT EXISTS params jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS resolved_deps jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS confirm_ttl_seconds integer NOT NULL DEFAULT 180,
    ADD COLUMN IF NOT EXISTS max_slippage_pct double precision NOT NULL DEFAULT 0.5,
    ADD COLUMN IF NOT EXISTS last_bar_at jsonb NOT NULL DEFAULT '{}';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'strategy_runtime_execution_mode_chk'
          AND connamespace = 'backtestthis'::regnamespace
    ) THEN
        ALTER TABLE backtestthis.strategy_runtime
            ADD CONSTRAINT strategy_runtime_execution_mode_chk
            CHECK (execution_mode IN ('notify_only', 'confirm', 'autopilot'));
    END IF;
END $$;

-- Live-сигналы и заявки: подтверждение в Telegram и исполнение на счёте.
CREATE TABLE IF NOT EXISTS backtestthis.live_signals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    signal_key text NOT NULL UNIQUE,
    strategy_runtime_id uuid NOT NULL REFERENCES backtestthis.strategy_runtime (id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES backtestthis.users (id) ON DELETE CASCADE,
    account_id uuid REFERENCES backtestthis.provider_accounts (id) ON DELETE SET NULL,
    symbol text NOT NULL,
    bar_time timestamptz NOT NULL,
    action text NOT NULL CHECK (action IN ('enter', 'exit', 'modify_sl_tp')),
    side text NOT NULL CHECK (side IN ('long', 'short')),
    order_type text NOT NULL DEFAULT 'market' CHECK (order_type IN ('market', 'limit', 'stop')),
    reference_price double precision NOT NULL,
    qty double precision,
    stop_loss double precision,
    take_profit double precision,
    reason text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN (
        'awaiting_confirm', 'confirmed', 'executed', 'skipped', 'expired', 'rejected', 'error'
    )),
    telegram_chat_id bigint,
    telegram_message_id bigint,
    error text,
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);

CREATE INDEX IF NOT EXISTS live_signals_pending_confirm_idx
    ON backtestthis.live_signals (expires_at)
    WHERE status = 'awaiting_confirm';

CREATE INDEX IF NOT EXISTS live_signals_runtime_created_idx
    ON backtestthis.live_signals (strategy_runtime_id, created_at DESC);

CREATE TABLE IF NOT EXISTS backtestthis.live_orders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_order_id text NOT NULL UNIQUE,
    signal_id uuid REFERENCES backtestthis.live_signals (id) ON DELETE SET NULL,
    strategy_runtime_id uuid REFERENCES backtestthis.strategy_runtime (id) ON DELETE SET NULL,
    account_id uuid NOT NULL REFERENCES backtestthis.provider_accounts (id),
    position_id uuid REFERENCES backtestthis.positions (id) ON DELETE SET NULL,
    symbol text NOT NULL,
    purpose text NOT NULL CHECK (purpose IN ('entry', 'exit', 'stop_loss', 'take_profit')),
    side text NOT NULL CHECK (side IN ('buy', 'sell')),
    order_type text NOT NULL CHECK (order_type IN ('market', 'limit', 'stop')),
    qty double precision NOT NULL,
    price double precision,
    filled_qty double precision NOT NULL DEFAULT 0,
    avg_fill_price double precision,
    external_order_id text,
    status text NOT NULL CHECK (status IN ('pending', 'open', 'filled', 'cancelled', 'rejected', 'error')),
    error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS live_orders_runtime_created_idx
    ON backtestthis.live_orders (strategy_runtime_id, created_at DESC);

-- Сохранённое состояние live-стратегии по инструменту (как StateManager в trading_helper):
-- первичное кэширование в Redis + резервное хранение в PostgreSQL.
CREATE TABLE IF NOT EXISTS backtestthis.strategy_state (
    strategy_runtime_id uuid NOT NULL REFERENCES backtestthis.strategy_runtime (id) ON DELETE CASCADE,
    symbol text NOT NULL,
    version_hash text NOT NULL DEFAULT '',
    state_data jsonb NOT NULL DEFAULT '{}',
    last_bar_ts timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (strategy_runtime_id, symbol)
);

-- Базовый кастомный индикатор «Волны Кречетова» (новый контракт indicator-runtime: meta + init + on_bar + draw).
-- Обновляет legacy-версию v1 автоматически; более свежие пользовательские версии не перезаписываются.
DO $$
DECLARE
    v_ind_id uuid;
    v_hash text := 'krechetov_waves_v2_on_bar';
    v_src text := $LUA$
-- Индикатор «Волны Кречетова» (новый контракт indicator-runtime: meta + init + on_bar + draw).
-- Реализует 4 правила построения из видео:
--   1. Прямой направленный вход (тренд) до точки 1 (отсев боковика).
--   2. Раскрывающийся клюв из точки 1:
--      - SHORT: линия входа 1->2 вверх (p2 > p1), целевая линия 1->n2 вниз/горизонт (n2 <= p1).
--      - LONG:  линия входа 1->2 вниз  (p2 < p1), целевая линия 1->n2 вверх/горизонт (n2 >= p1).
--   3. Затухание второго захода: push2 < push1 * wave2_ratio.
--   4. Два вида волн: «3 вершины/лоя» (kind=1) и «Голова и плечи» (kind=2,
--      левое плечо n0 меньше головы n1 + линия 1->2 слева упирается в цену).

meta = {
    code = "krechetov_waves",
    name = "Волны Кречетова",
    description = "Паттерн волн Кречетова («3 вершины/лоя» и «Голова и плечи»): зигзаг 1-n1-2-n2, луч входа 1->2->3 и целевой луч 1->n2.",
    scale = "price",
    min_bars = 50,
    params = {
        swing_window = 3,
        trend_bars = 60,
        min_trend_pct = 2.0,
        wave2_ratio = 1.0,
        max_wait_bars = 120,
        pattern_mode = "both",
    },
    outputs = {
        { key = "side", name = "Направление (+1/-1/0)" },
        { key = "wave", name = "Линия входа (1->2)" },
        { key = "neck", name = "Линия цели (1->n2)" },
        { key = "wave_slope", name = "Наклон wave (за час)" },
        { key = "neck_slope", name = "Наклон neck (за час)" },
        { key = "push1", name = "Первый заход" },
        { key = "n2_price", name = "Точка n2" },
        { key = "kind", name = "Тип (1=3V, 2=ГиП)" },
    },
}

local HOUR_MS = 3600000.0

local function line_at(a, b, ts)
    if a == nil or b == nil then return nil end
    local dt = b.ts - a.ts
    if dt <= 0 then return nil end
    return a.price + (b.price - a.price) * ((ts - a.ts) / dt)
end

local function slope_per_hour(a, b)
    if a == nil or b == nil then return 0.0 end
    local dt = b.ts - a.ts
    if dt <= 0 then return 0.0 end
    return (b.price - a.price) / (dt / HOUR_MS)
end

local function new_leg()
    return {
        p1 = nil, n1 = nil, p2 = nil, n2 = nil,
        kind = 0,          -- 1 = three_peaks, 2 = head_shoulders
        can_3v = false,
        can_hs = false,
        n0_price = nil,    -- экстремум левого плеча (для ГиП)
        left_ref = nil,    -- экстремум слева до p1 (проверка упора линии 1->2 в цену)
        armed = false,
        armed_bars = 0,
        touched = false,
        rays_drawn = false,
        prefix = nil,
    }
end

local function reset_leg(leg)
    leg.p1 = nil
    leg.n1 = nil
    leg.p2 = nil
    leg.n2 = nil
    leg.kind = 0
    leg.can_3v = false
    leg.can_hs = false
    leg.n0_price = nil
    leg.left_ref = nil
    leg.armed = false
    leg.armed_bars = 0
    leg.touched = false
    leg.rays_drawn = false
    leg.prefix = nil
end

local function allow_kind(mode, kind)
    if mode == "both" then return true end
    if mode == "three_peaks" then return kind == 1 end
    if mode == "head_shoulders" then return kind == 2 end
    return true
end

-- Проверяем предусловие «входа с тренда» до точки p1 (окно trend_bars свечей до p1, как в Python-версии).
-- Отсекает плоский боковик (размах < min_trend_pct) и классифицирует тип волны (1=3V, 2=ГиП).
local function check_entry_short(state, pt)
    local hist = state.hist
    local min_low, min_ts = math.huge, nil
    local max_high, max_ts = -math.huge, nil
    local count = 0
    for i = #hist, 1, -1 do
        local c = hist[i]
        if c.ts < pt.ts then
            count = count + 1
            if c.low < min_low then min_low = c.low; min_ts = c.ts end
            if c.high > max_high then max_high = c.high; max_ts = c.ts end
            if count >= state.trend_bars then break end
        end
    end
    if count < 10 or min_low <= 0 or max_high <= 0 then
        return false, false, nil, nil
    end
    local range_pct = ((max_high - min_low) / min_low) * 100.0
    if range_pct < state.min_trend_pct then
        return false, false, nil, nil
    end
    local is_hs = max_ts ~= nil and min_ts ~= nil and max_ts < min_ts and max_high >= pt.price
    local can_3v = allow_kind(state.pattern_mode, 1)
    local can_hs = allow_kind(state.pattern_mode, 2) and is_hs
    return can_3v, can_hs, min_low, max_high
end

local function check_entry_long(state, pt)
    local hist = state.hist
    local min_low, min_ts = math.huge, nil
    local max_high, max_ts = -math.huge, nil
    local count = 0
    for i = #hist, 1, -1 do
        local c = hist[i]
        if c.ts < pt.ts then
            count = count + 1
            if c.low < min_low then min_low = c.low; min_ts = c.ts end
            if c.high > max_high then max_high = c.high; max_ts = c.ts end
            if count >= state.trend_bars then break end
        end
    end
    if count < 10 or min_low <= 0 or max_high <= 0 then
        return false, false, nil, nil
    end
    local range_pct = ((max_high - min_low) / min_low) * 100.0
    if range_pct < state.min_trend_pct then
        return false, false, nil, nil
    end
    local is_hs = min_ts ~= nil and max_ts ~= nil and min_ts < max_ts and min_low <= pt.price
    local can_3v = allow_kind(state.pattern_mode, 1)
    local can_hs = allow_kind(state.pattern_mode, 2) and is_hs
    return can_3v, can_hs, max_high, min_low
end

local function start_short_p1(state, pt)
    local s = state.short
    local can_3v, can_hs, n0, left_hi = check_entry_short(state, pt)
    if can_3v or can_hs then
        s.p1 = pt
        s.can_3v = can_3v
        s.can_hs = can_hs
        s.n0_price = n0
        s.left_ref = left_hi
    end
end

local function start_long_p1(state, pt)
    local l = state.long
    local can_3v, can_hs, n0, left_lo = check_entry_long(state, pt)
    if can_3v or can_hs then
        l.p1 = pt
        l.can_3v = can_3v
        l.can_hs = can_hs
        l.n0_price = n0
        l.left_ref = left_lo
    end
end

local function emit_zigzag(state, leg, draw_out)
    if leg.p1 == nil or leg.n1 == nil or leg.p2 == nil or leg.n2 == nil then
        return
    end
    state.draw_seq = state.draw_seq + 1
    local prefix = "kw_" .. tostring(state.draw_seq)
    leg.prefix = prefix
    local zig_color = "rgba(180,192,212,0.75)"

    -- Зигзаг 1 -> n1 -> 2 -> n2 (рисуется один раз при взведении клюва)
    draw_out[#draw_out + 1] = { id = prefix .. "_z1", kind = "line", t1 = leg.p1.ts, p1 = leg.p1.price, t2 = leg.n1.ts, p2 = leg.n1.price, color = zig_color, style = "solid", label = "1" }
    draw_out[#draw_out + 1] = { id = prefix .. "_z2", kind = "line", t1 = leg.n1.ts, p1 = leg.n1.price, t2 = leg.p2.ts, p2 = leg.p2.price, color = zig_color, style = "solid" }
    draw_out[#draw_out + 1] = { id = prefix .. "_z3", kind = "line", t1 = leg.p2.ts, p1 = leg.p2.price, t2 = leg.n2.ts, p2 = leg.n2.price, color = zig_color, style = "solid", label = "2" }
end

local function emit_rays(state, leg, side, end_ts, draw_out)
    if leg.p1 == nil or leg.p2 == nil or leg.n2 == nil then
        return
    end
    local wave_end = line_at(leg.p1, leg.p2, end_ts)
    local neck_end = line_at(leg.p1, leg.n2, end_ts)
    if wave_end == nil or neck_end == nil then return end

    local prefix = leg.prefix
    if prefix == nil then
        state.draw_seq = state.draw_seq + 1
        prefix = "kw_" .. tostring(state.draw_seq)
        leg.prefix = prefix
    end
    local is_short = (side == "short")
    local wave_color = is_short and "#ff9f0a" or "#0a84ff"
    local neck_color = "#32d2ff"
    local kind_tag = (leg.kind == 2) and "ГиП" or "3V"

    -- Луч входа 1 -> 2 -> 3 (обновляется по стабильному id без дублирования)
    draw_out[#draw_out + 1] = { id = prefix .. "_w", kind = "line", t1 = leg.p1.ts, p1 = leg.p1.price, t2 = end_ts, p2 = wave_end, color = wave_color, style = "dashed", label = (is_short and "S " or "L ") .. kind_tag }
    -- Целевой луч 1 -> n2 -> end
    draw_out[#draw_out + 1] = { id = prefix .. "_n", kind = "line", t1 = leg.p1.ts, p1 = leg.p1.price, t2 = end_ts, p2 = neck_end, color = neck_color, style = "dotted" }
    leg.rays_drawn = true
end

local function short_on_high(state, pt, draw_out)
    local s = state.short
    if s.armed then
        if s.touched then
            emit_rays(state, s, "short", pt.ts, draw_out)
            reset_leg(s)
            start_short_p1(state, pt)
        end
    elseif s.p1 == nil then
        start_short_p1(state, pt)
    elseif s.n1 == nil then
        if pt.price > s.p1.price then start_short_p1(state, pt) end
    elseif s.p2 == nil then
        if pt.price > s.p1.price then
            s.p2 = pt
        elseif pt.price < s.p1.price then
            reset_leg(s)
            start_short_p1(state, pt)
        end
    else
        if pt.price > s.p2.price then
            s.p2 = pt
        elseif pt.price < s.p2.price then
            reset_leg(s)
            start_short_p1(state, pt)
        end
    end
end

local function short_on_low(state, pt, cur_ts, draw_out)
    local s = state.short
    if s.armed then
        return
    elseif s.p2 ~= nil then
        -- Правило 2 и 3: n2 > n1, n2 < p2, луч входа 1->2 круче целевого 1->n2 (клюв раскрывается), и затухание уже на n2.
        if s.n1 ~= nil and pt.price > s.n1.price and pt.price < s.p2.price then
            local push1 = s.p2.price - s.n1.price
            local wave_at_n2 = line_at(s.p1, s.p2, pt.ts)
            local w_slope = slope_per_hour(s.p1, s.p2)
            local n_slope = slope_per_hour(s.p1, pt)
            if push1 <= 0 or wave_at_n2 == nil or w_slope <= n_slope or (wave_at_n2 - pt.price) > push1 * state.wave2_ratio then
                reset_leg(s)
                return
            end
            -- Определяем вид паттерна: ГиП (левое плечо выше головы n1) или 3 вершины
            local is_hs = s.can_hs and s.n0_price ~= nil and s.n1.price <= s.n0_price
            if is_hs then
                s.kind = 2
            elseif s.can_3v then
                s.kind = 1
            else
                reset_leg(s)
                return
            end
            s.n2 = pt
            s.armed = true
            s.armed_bars = 0
            s.touched = false
            s.rays_drawn = false
            emit_zigzag(state, s, draw_out)
            emit_rays(state, s, "short", cur_ts + HOUR_MS * 12, draw_out)
        else
            reset_leg(s)
        end
    elseif s.p1 ~= nil then
        if s.n1 == nil or pt.price < s.n1.price then
            s.n1 = pt
        end
    end
end

local function long_on_low(state, pt, draw_out)
    local l = state.long
    if l.armed then
        if l.touched then
            emit_rays(state, l, "long", pt.ts, draw_out)
            reset_leg(l)
            start_long_p1(state, pt)
        end
    elseif l.p1 == nil then
        start_long_p1(state, pt)
    elseif l.n1 == nil then
        if pt.price < l.p1.price then start_long_p1(state, pt) end
    elseif l.p2 == nil then
        if pt.price < l.p1.price then
            l.p2 = pt
        elseif pt.price > l.p1.price then
            reset_leg(l)
            start_long_p1(state, pt)
        end
    else
        if pt.price < l.p2.price then
            l.p2 = pt
        elseif pt.price > l.p2.price then
            reset_leg(l)
            start_long_p1(state, pt)
        end
    end
end

local function long_on_high(state, pt, cur_ts, draw_out)
    local l = state.long
    if l.armed then
        return
    elseif l.p2 ~= nil then
        -- Правило 2 и 3: n2 < n1, n2 > p2, луч входа 1->2 круче вниз чем целевой 1->n2 (клюв раскрывается), и затухание уже на n2.
        if l.n1 ~= nil and pt.price < l.n1.price and pt.price > l.p2.price then
            local push1 = l.n1.price - l.p2.price
            local wave_at_n2 = line_at(l.p1, l.p2, pt.ts)
            local w_slope = slope_per_hour(l.p1, l.p2)
            local n_slope = slope_per_hour(l.p1, pt)
            if push1 <= 0 or wave_at_n2 == nil or w_slope >= n_slope or (pt.price - wave_at_n2) > push1 * state.wave2_ratio then
                reset_leg(l)
                return
            end
            -- Определяем вид паттерна: ГиП (левое плечо ниже головы n1) или 3 лоя
            local is_hs = l.can_hs and l.n0_price ~= nil and l.n1.price >= l.n0_price
            if is_hs then
                l.kind = 2
            elseif l.can_3v then
                l.kind = 1
            else
                reset_leg(l)
                return
            end
            l.n2 = pt
            l.armed = true
            l.armed_bars = 0
            l.touched = false
            l.rays_drawn = false
            emit_zigzag(state, l, draw_out)
            emit_rays(state, l, "long", cur_ts + HOUR_MS * 12, draw_out)
        else
            reset_leg(l)
        end
    elseif l.p1 ~= nil then
        if l.n1 == nil or pt.price > l.n1.price then
            l.n1 = pt
        end
    end
end

function init(params)
    local p = params or {}
    local sw = math.max(1, math.floor(tonumber(p.swing_window) or 3))
    local tb = math.max(10, math.floor(tonumber(p.trend_bars) or 60))
    return {
        swing_window = sw,
        trend_bars = tb,
        min_trend_pct = tonumber(p.min_trend_pct) or 2.0,
        wave2_ratio = tonumber(p.wave2_ratio) or 1.0,
        max_wait_bars = math.max(5, math.floor(tonumber(p.max_wait_bars) or 120)),
        pattern_mode = string.lower(tostring(p.pattern_mode or "both")),
        hist = {},
        swing_buf = {},
        short = new_leg(),
        long = new_leg(),
        draw_seq = 0,
    }
end

function on_bar(state, bar, inputs)
    local draw_out = {}

    -- 1. Сопровождаем уже взведённые клювы на текущем закрытом баре.
    local s = state.short
    if s.armed then
        s.armed_bars = s.armed_bars + 1
        local wave = line_at(s.p1, s.p2, bar.ts)
        local neck = line_at(s.p1, s.n2, bar.ts)
        local push1 = s.p2.price - s.n1.price
        local push2_wave = (wave ~= nil) and (wave - s.n2.price) or math.huge
        if wave == nil or neck == nil or s.armed_bars > state.max_wait_bars then
            emit_rays(state, s, "short", bar.ts, draw_out)
            reset_leg(s)
        elseif not s.touched and (push1 <= 0 or push2_wave > push1 * state.wave2_ratio) then
            -- Линия wave ушла слишком высоко: 2-й заход уже не может быть меньше 1-го -> сброс.
            emit_rays(state, s, "short", bar.ts, draw_out)
            reset_leg(s)
        elseif not s.touched and bar.low < neck then
            -- Пробили целевую линию раньше касания wave -> инвалидация.
            emit_rays(state, s, "short", bar.ts, draw_out)
            reset_leg(s)
        elseif bar.high >= wave then
            s.touched = true
            emit_rays(state, s, "short", bar.ts + HOUR_MS * 4, draw_out)
            if bar.low > wave then
                -- Свеча целиком закрылась над wave -> пробой клюва вверх, сброс.
                reset_leg(s)
            end
        elseif s.touched and bar.low <= neck then
            -- Цель достигнута!
            emit_rays(state, s, "short", bar.ts, draw_out)
            reset_leg(s)
        end
    end

    local l = state.long
    if l.armed then
        l.armed_bars = l.armed_bars + 1
        local wave = line_at(l.p1, l.p2, bar.ts)
        local neck = line_at(l.p1, l.n2, bar.ts)
        local push1 = l.n1.price - l.p2.price
        local push2_wave = (wave ~= nil) and (l.n2.price - wave) or math.huge
        if wave == nil or neck == nil or l.armed_bars > state.max_wait_bars then
            emit_rays(state, l, "long", bar.ts, draw_out)
            reset_leg(l)
        elseif not l.touched and (push1 <= 0 or push2_wave > push1 * state.wave2_ratio) then
            emit_rays(state, l, "long", bar.ts, draw_out)
            reset_leg(l)
        elseif not l.touched and bar.high > neck then
            emit_rays(state, l, "long", bar.ts, draw_out)
            reset_leg(l)
        elseif bar.low <= wave then
            l.touched = true
            emit_rays(state, l, "long", bar.ts + HOUR_MS * 4, draw_out)
            if bar.high < wave then
                reset_leg(l)
            end
        elseif l.touched and bar.high >= neck then
            emit_rays(state, l, "long", bar.ts, draw_out)
            reset_leg(l)
        end
    end

    -- 2. Обновляем историю и подтверждаем свинги (окно 2*swing_window + 1).
    local candle = { ts = bar.ts, high = bar.high, low = bar.low, close = bar.close }
    state.hist[#state.hist + 1] = candle
    local max_hist = state.trend_bars + 2 * state.swing_window + 5
    while #state.hist > max_hist do table.remove(state.hist, 1) end

    local buf = state.swing_buf
    local need = 2 * state.swing_window + 1
    buf[#buf + 1] = candle
    while #buf > need do table.remove(buf, 1) end

    if #buf == need then
        local mid = buf[state.swing_window + 1]
        local is_hi, is_lo = true, true
        for i = 1, need do
            if mid.high < buf[i].high then is_hi = false end
            if mid.low > buf[i].low then is_lo = false end
        end
        if is_hi then
            local pt = { ts = mid.ts, price = mid.high }
            short_on_high(state, pt, draw_out)
            long_on_high(state, pt, bar.ts, draw_out)
        end
        if is_lo then
            local pt = { ts = mid.ts, price = mid.low }
            short_on_low(state, pt, bar.ts, draw_out)
            long_on_low(state, pt, draw_out)
        end
    end

    -- 3. Формируем числовые выходы для стратегии (при совпадении приоритет SHORT).
    local out = { side = 0, kind = 0 }
    local active, active_side = nil, 0
    if state.short.armed then
        active, active_side = state.short, -1
    elseif state.long.armed then
        active, active_side = state.long, 1
    end

    if active ~= nil then
        local w = line_at(active.p1, active.p2, bar.ts)
        local n = line_at(active.p1, active.n2, bar.ts)
        if w ~= nil and n ~= nil then
            out.side = active_side
            out.wave = w
            out.neck = n
            out.wave_slope = slope_per_hour(active.p1, active.p2)
            out.neck_slope = slope_per_hour(active.p1, active.n2)
            out.push1 = math.abs(active.p2.price - active.n1.price)
            out.n2_price = active.n2.price
            out.kind = active.kind
        end
    end

    if #draw_out > 0 then
        out.draw = draw_out
    end
    return out
end
$LUA$;
BEGIN
    INSERT INTO backtestthis.indicators (code, name, description, is_public)
    VALUES (
        'krechetov_waves',
        'Волны Кречетова',
        'Паттерн волн Кречетова («3 вершины/лоя» и «Голова и плечи»): зигзаг 1-n1-2-n2, луч входа 1->2->3 и целевой луч 1->n2.',
        true
    )
    ON CONFLICT (code) DO NOTHING;

    SELECT id INTO v_ind_id FROM backtestthis.indicators WHERE code = 'krechetov_waves';
    IF v_ind_id IS NOT NULL THEN
        INSERT INTO backtestthis.indicator_versions
            (version_hash, indicator_id, source, language, scale, output_type, outputs, params_schema, min_bars)
        VALUES (
            v_hash,
            v_ind_id,
            v_src,
            'luau',
            'price',
            'segments',
            '[{"key":"wave","name":"Линия входа (1->2)"},{"key":"neck","name":"Линия цели (1->n2)"}]'::jsonb,
            '[
                {"name":"swing_window","type":"int","default":3,"min":1,"max":15},
                {"name":"trend_bars","type":"int","default":60,"min":10,"max":300},
                {"name":"min_trend_pct","type":"float","default":2.0,"min":0.2,"max":30.0},
                {"name":"wave2_ratio","type":"float","default":1.0,"min":0.1,"max":1.5},
                {"name":"max_wait_bars","type":"int","default":120,"min":5,"max":300},
                {"name":"pattern_mode","type":"enum","default":"both","enum":["both","three_peaks","head_shoulders"]}
            ]'::jsonb,
            50
        )
        ON CONFLICT (version_hash) DO UPDATE
        SET source = EXCLUDED.source,
            outputs = EXCLUDED.outputs,
            params_schema = EXCLUDED.params_schema,
            min_bars = EXCLUDED.min_bars;

        UPDATE backtestthis.indicators
        SET active_version_hash = v_hash
        WHERE id = v_ind_id
          AND (active_version_hash IS NULL OR active_version_hash = 'krechetov_waves_v1_trading_helper_port');
    END IF;
END $$;

-- Листинг инструментов Bybit идёт через публичный REST market API, а
-- fetchInstruments разрешает адрес из provider_endpoints по каналу trading.
-- Без этой строки синхронизация каталога падала с ErrNotConfigured.
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
    ('bybit', 'trading', 'rest', 'https://api.bybit.com')
ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
    SET url = EXCLUDED.url, protocol = EXCLUDED.protocol;

-- Каталог Финама хранит только акции основной площадки (EQUITIES) и фьючерсы
-- срочного рынка (FUTURES); если в старой базе остались другие классы, гасим их.
UPDATE backtestthis.symbol_provider_mappings m
SET is_active = false, valid_to = CURRENT_DATE
FROM backtestthis.symbols s
WHERE s.id = m.symbol_id
  AND m.provider_code = 'finam'
  AND m.is_active
  AND s.type IS NOT NULL
  AND s.type NOT IN ('EQUITIES', 'FUTURES');

UPDATE backtestthis.symbols s
SET is_active = false, updated_at = now()
WHERE s.exchange_code = 'MOEX'
  AND s.is_active
  AND s.type IS NOT NULL
  AND s.type NOT IN ('EQUITIES', 'FUTURES')
  AND NOT EXISTS (
    SELECT 1
    FROM backtestthis.symbol_provider_mappings m
    WHERE m.symbol_id = s.id AND m.is_active
  );

-- Единый search_path для подключений через pgbouncer и сервисы без явной схемы.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_db_role_setting s
        JOIN pg_database d ON d.oid = s.setdatabase
        WHERE d.datname = current_database()
          AND s.setrole = 0
          AND 'search_path=backtestthis, public' = ANY(s.setconfig)
    ) THEN
        EXECUTE format('ALTER DATABASE %I SET search_path TO backtestthis, public', current_database());
    END IF;
END $$;

-- Стратегия больше не имеет таймфрейма: бектест исполняется на M1, live
-- реагирует на тики. Для баз, созданных старыми версиями init, убираем
-- колонки и чистим сохранённые наборы инструментов.
UPDATE backtestthis.strategy_runtime
SET instruments = COALESCE(
        (SELECT jsonb_agg(
                    CASE WHEN jsonb_typeof(elem) = 'object'
                         THEN elem - 'timeframe'
                         ELSE elem
                    END)
         FROM jsonb_array_elements(instruments) AS elem),
        '[]'::jsonb)
WHERE jsonb_typeof(instruments) = 'array'
  AND EXISTS (
      SELECT 1 FROM jsonb_array_elements(instruments) AS elem
      WHERE jsonb_typeof(elem) = 'object' AND elem ? 'timeframe'
  );

ALTER TABLE backtestthis.strategy_versions
    DROP COLUMN IF EXISTS timeframes;

ALTER TABLE backtestthis.strategy_generations
    DROP COLUMN IF EXISTS timeframe;

ALTER TABLE backtestthis.backtest_runs
    ADD COLUMN IF NOT EXISTS timeframe text,
    ADD COLUMN IF NOT EXISTS risk_pct double precision CHECK (risk_pct IS NULL OR (risk_pct > 0 AND risk_pct <= 100));

DROP TABLE IF EXISTS backtestthis.backtest_trades;

ALTER TABLE backtestthis.strategy_runtime
    DROP COLUMN IF EXISTS timeframe;

ALTER TABLE backtestthis.symbols
    ADD COLUMN IF NOT EXISTS tick_size double precision CHECK (tick_size > 0),
    ADD COLUMN IF NOT EXISTS point_value double precision CHECK (point_value > 0),
    ADD COLUMN IF NOT EXISTS lot_size double precision CHECK (lot_size > 0);

ALTER TABLE backtestthis.backtest_reports
    ADD COLUMN IF NOT EXISTS drawings jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN IF NOT EXISTS drawings_truncated boolean NOT NULL DEFAULT false,
    DROP COLUMN IF EXISTS wave_segments,
    DROP COLUMN IF EXISTS wave_segments_truncated;

-- В журнале остаётся только единственная миграция 001_init.
DELETE FROM backtestthis.schema_migrations
    WHERE version <> '001_init';

INSERT INTO backtestthis.schema_migrations (version) VALUES ('001_init')
ON CONFLICT (version) DO NOTHING;

COMMIT;
