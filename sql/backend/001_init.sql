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

CREATE INDEX IF NOT EXISTS quotes_symbol_interval_datetime_idx
    ON backtestthis.quotes (symbol_id, "interval", datetime DESC);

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
    wave_segments jsonb NOT NULL DEFAULT '[]',
    wave_segments_truncated boolean NOT NULL DEFAULT false,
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

-- Базовый кастомный индикатор «Волны Кречетова» (точный порт trading_helper/krechetov_waves.py).
-- Создаётся один раз (ON CONFLICT DO NOTHING), пользовательские версии не перезаписываются.
DO $$
DECLARE
    v_ind_id uuid;
    v_hash text := 'krechetov_waves_v1_trading_helper_port';
    v_src text := $LUA$
local M = {}

M.meta = {
    code = "krechetov_waves",
    name = "Волны Кречетова",
    description = "Паттерн волн Кречетова (p1-n1-p2-n2): зигзаг, линия входа p1-p2 и линия шеи p1-n2.",
    scale = "price",
    output_type = "segments",
    outputs = { "segments" },
    min_bars = 60,
    params = {
        { name = "window", type = "int", default = 3, min = 1, max = 20 },
        { name = "trend_lookback_bars", type = "int", default = 60, min = 10, max = 500 },
        { name = "min_trend_pct", type = "float", default = 0.02, min = 0.0, max = 1.0 },
        { name = "wave2_ratio", type = "float", default = 1.0, min = 0.1, max = 5.0 },
        { name = "max_wait_bars", type = "int", default = 150, min = 5, max = 1000 },
        { name = "entry_trigger", type = "enum", default = "touch", enum = { "touch", "break" } },
    },
}

local function trend_ok(state)
    if #state.trend < state.trend_lookback_bars then
        return false
    end
    local max_high = -math.huge
    local min_low = math.huge
    for i = 1, #state.trend do
        local candle = state.trend[i]
        if candle.high > max_high then max_high = candle.high end
        if candle.low < min_low then min_low = candle.low end
    end
    if min_low <= 0 then
        return false
    end
    return (max_high - min_low) / min_low >= state.min_trend_pct
end

local function line_value_at(p1, p2, ts)
    local dt = p2.ts - p1.ts
    if dt <= 0 then
        return nil
    end
    local slope = (p2.price - p1.price) / dt
    return p1.price + slope * (ts - p1.ts)
end

local function reset_short(state)
    state.short_p1 = nil
    state.short_n1 = nil
    state.short_p2 = nil
    state.short_n2 = nil
    state.short_armed = false
    state.short_armed_bars = 0
    state.short_armed_ts = nil
end

local function reset_long(state)
    state.long_p1 = nil
    state.long_n1 = nil
    state.long_p2 = nil
    state.long_n2 = nil
    state.long_armed = false
    state.long_armed_bars = 0
    state.long_armed_ts = nil
end

local function update_short_setup(state, bar)
    if state.swing_high_confirmed then
        local point = state.last_swing_high
        if state.short_armed then
            reset_short(state)
            if trend_ok(state) then state.short_p1 = point end
        elseif state.short_p1 == nil then
            if trend_ok(state) then state.short_p1 = point end
        elseif state.short_n1 == nil then
            if point.price > state.short_p1.price then state.short_p1 = point end
        elseif state.short_p2 == nil then
            if point.price > state.short_p1.price then
                state.short_p2 = point
            elseif point.price < state.short_p1.price then
                if trend_ok(state) then state.short_p1 = point else state.short_p1 = nil end
                state.short_n1 = nil
            end
        else
            if point.price > state.short_p2.price then
                state.short_p2 = point
            elseif point.price < state.short_p2.price then
                reset_short(state)
                if trend_ok(state) then state.short_p1 = point end
            end
        end
    end
    if state.swing_low_confirmed then
        local point = state.last_swing_low
        if state.short_armed then
            -- keep armed setup until invalidated or triggered
        elseif state.short_p2 ~= nil then
            if point.price > state.short_n1.price then
                state.short_n2 = point
                state.short_armed = true
                state.short_armed_bars = 0
                state.short_armed_ts = bar.ts_epoch
            else
                reset_short(state)
            end
        elseif state.short_n1 ~= nil then
            state.short_n1 = point
        elseif state.short_p1 ~= nil then
            state.short_n1 = point
        end
    end
end

local function update_long_setup(state, bar)
    if state.swing_low_confirmed then
        local point = state.last_swing_low
        if state.long_armed then
            reset_long(state)
            if trend_ok(state) then state.long_p1 = point end
        elseif state.long_p1 == nil then
            if trend_ok(state) then state.long_p1 = point end
        elseif state.long_n1 == nil then
            if point.price < state.long_p1.price then state.long_p1 = point end
        elseif state.long_p2 == nil then
            if point.price < state.long_p1.price then
                state.long_p2 = point
            elseif point.price > state.long_p1.price then
                if trend_ok(state) then state.long_p1 = point else state.long_p1 = nil end
                state.long_n1 = nil
            end
        else
            if point.price < state.long_p2.price then
                state.long_p2 = point
            elseif point.price > state.long_p2.price then
                reset_long(state)
                if trend_ok(state) then state.long_p1 = point end
            end
        end
    end
    if state.swing_high_confirmed then
        local point = state.last_swing_high
        if state.long_armed then
            -- keep armed setup until invalidated or triggered
        elseif state.long_p2 ~= nil then
            if point.price < state.long_n1.price then
                state.long_n2 = point
                state.long_armed = true
                state.long_armed_bars = 0
                state.long_armed_ts = bar.ts_epoch
            else
                reset_long(state)
            end
        elseif state.long_n1 ~= nil then
            state.long_n1 = point
        elseif state.long_p1 ~= nil then
            state.long_n1 = point
        end
    end
end

local function evaluate_short_trigger(state, bar)
    local pending = state.short_trigger
    if pending == nil then return nil end
    pending.bars = pending.bars + 1
    if pending.bars > state.max_wait_bars then
        state.short_trigger = nil
        return nil
    end
    local line = line_value_at(pending.p1, pending.p2, bar.ts_epoch)
    local neck = line_value_at(pending.p1, pending.n2, bar.ts_epoch)
    if line == nil or neck == nil or bar.low < neck then
        state.short_trigger = nil
        return nil
    end
    if bar.low > pending.trigger then return nil end
    state.short_trigger = nil
    return {
        side = "short",
        entry_price = math.min(pending.trigger, bar.open),
        wave = line, neck = neck,
        p1 = { ts = pending.p1.ts, price = pending.p1.price },
        n1 = { ts = pending.n1.ts, price = pending.n1.price },
        p2 = { ts = pending.p2.ts, price = pending.p2.price },
        n2 = { ts = pending.n2.ts, price = pending.n2.price },
        armed_ts = pending.armed_ts,
        trigger_price = pending.trigger,
        trigger_ts = pending.touch_ts,
    }
end

local function evaluate_long_trigger(state, bar)
    local pending = state.long_trigger
    if pending == nil then return nil end
    pending.bars = pending.bars + 1
    if pending.bars > state.max_wait_bars then
        state.long_trigger = nil
        return nil
    end
    local line = line_value_at(pending.p1, pending.p2, bar.ts_epoch)
    local neck = line_value_at(pending.p1, pending.n2, bar.ts_epoch)
    if line == nil or neck == nil or bar.high > neck then
        state.long_trigger = nil
        return nil
    end
    if bar.high < pending.trigger then return nil end
    state.long_trigger = nil
    return {
        side = "long",
        entry_price = math.max(pending.trigger, bar.open),
        wave = line, neck = neck,
        p1 = { ts = pending.p1.ts, price = pending.p1.price },
        n1 = { ts = pending.n1.ts, price = pending.n1.price },
        p2 = { ts = pending.p2.ts, price = pending.p2.price },
        n2 = { ts = pending.n2.ts, price = pending.n2.price },
        armed_ts = pending.armed_ts,
        trigger_price = pending.trigger,
        trigger_ts = pending.touch_ts,
    }
end

local function evaluate_short_touch(state, bar)
    if not state.short_armed then return nil end
    state.short_armed_bars = state.short_armed_bars + 1
    if state.short_p1 == nil or state.short_p2 == nil or state.short_n1 == nil or state.short_n2 == nil then
        reset_short(state); return nil
    end
    local line = line_value_at(state.short_p1, state.short_p2, bar.ts_epoch)
    local neck = line_value_at(state.short_p1, state.short_n2, bar.ts_epoch)
    if line == nil or neck == nil or state.short_armed_bars > state.max_wait_bars or bar.low < neck or bar.low > line then
        reset_short(state); return nil
    end
    if bar.high < line then return nil end
    local push1 = state.short_p2.price - state.short_n1.price
    local push2 = bar.high - state.short_n2.price
    if push1 <= 0 or push2 > push1 * state.wave2_ratio then
        reset_short(state); return nil
    end
    if state.entry_trigger == "break" then
        state.short_trigger = {
            trigger = bar.low, touch_ts = bar.ts_epoch, bars = 0,
            p1 = state.short_p1, n1 = state.short_n1, p2 = state.short_p2, n2 = state.short_n2,
            armed_ts = state.short_armed_ts,
        }
        reset_short(state)
        return nil
    end
    local signal = {
        side = "short", entry_price = bar.close, wave = line, neck = neck,
        p1 = { ts = state.short_p1.ts, price = state.short_p1.price },
        n1 = { ts = state.short_n1.ts, price = state.short_n1.price },
        p2 = { ts = state.short_p2.ts, price = state.short_p2.price },
        n2 = { ts = state.short_n2.ts, price = state.short_n2.price },
        armed_ts = state.short_armed_ts, trigger_price = line, trigger_ts = bar.ts_epoch,
    }
    reset_short(state)
    return signal
end

local function evaluate_long_touch(state, bar)
    if not state.long_armed then return nil end
    state.long_armed_bars = state.long_armed_bars + 1
    if state.long_p1 == nil or state.long_p2 == nil or state.long_n1 == nil or state.long_n2 == nil then
        reset_long(state); return nil
    end
    local line = line_value_at(state.long_p1, state.long_p2, bar.ts_epoch)
    local neck = line_value_at(state.long_p1, state.long_n2, bar.ts_epoch)
    if line == nil or neck == nil or state.long_armed_bars > state.max_wait_bars or bar.high > neck or bar.high < line then
        reset_long(state); return nil
    end
    if bar.low > line then return nil end
    local push1 = state.long_n1.price - state.long_p2.price
    local push2 = state.long_n2.price - bar.low
    if push1 <= 0 or push2 > push1 * state.wave2_ratio then
        reset_long(state); return nil
    end
    if state.entry_trigger == "break" then
        state.long_trigger = {
            trigger = bar.high, touch_ts = bar.ts_epoch, bars = 0,
            p1 = state.long_p1, n1 = state.long_n1, p2 = state.long_p2, n2 = state.long_n2,
            armed_ts = state.long_armed_ts,
        }
        reset_long(state)
        return nil
    end
    local signal = {
        side = "long", entry_price = bar.close, wave = line, neck = neck,
        p1 = { ts = state.long_p1.ts, price = state.long_p1.price },
        n1 = { ts = state.long_n1.ts, price = state.long_n1.price },
        p2 = { ts = state.long_p2.ts, price = state.long_p2.price },
        n2 = { ts = state.long_n2.ts, price = state.long_n2.price },
        armed_ts = state.long_armed_ts, trigger_price = line, trigger_ts = bar.ts_epoch,
    }
    reset_long(state)
    return signal
end

local function point(p)
    if p == nil then return nil end
    return { ts = p.ts, price = p.price }
end

local function setup_table(state, side, line, neck)
    if side == "short" then
        if not state.short_armed then return nil end
        return {
            armed = true, armed_bars = state.short_armed_bars,
            p1 = point(state.short_p1), n1 = point(state.short_n1),
            p2 = point(state.short_p2), n2 = point(state.short_n2),
            line_price = line, neck_price = neck,
        }
    end
    if not state.long_armed then return nil end
    return {
        armed = true, armed_bars = state.long_armed_bars,
        p1 = point(state.long_p1), n1 = point(state.long_n1),
        p2 = point(state.long_p2), n2 = point(state.long_n2),
        line_price = line, neck_price = neck,
    }
end

function M.init(ctx, params)
    local p = type(params) == "table" and params or ctx or {}
    return {
        window = math.floor(tonumber(p.window) or 3),
        trend_lookback_bars = math.floor(tonumber(p.trend_lookback_bars) or 60),
        min_trend_pct = tonumber(p.min_trend_pct) or 0.02,
        wave2_ratio = tonumber(p.wave2_ratio) or 1.0,
        max_wait_bars = math.floor(tonumber(p.max_wait_bars) or 150),
        entry_trigger = string.lower(tostring(p.entry_trigger or "touch")),
        trend = {}, swing_buffer = {},
        last_swing_high = nil, last_swing_low = nil,
        swing_high_confirmed = false, swing_low_confirmed = false,
        short_p1 = nil, short_n1 = nil, short_p2 = nil, short_n2 = nil,
        short_armed = false, short_armed_bars = 0, short_armed_ts = nil,
        long_p1 = nil, long_n1 = nil, long_p2 = nil, long_n2 = nil,
        long_armed = false, long_armed_bars = 0, long_armed_ts = nil,
        short_trigger = nil, long_trigger = nil,
    }
end

function M.update(state, bar)
    state.swing_high_confirmed = false
    state.swing_low_confirmed = false
    state.trend[#state.trend + 1] = bar
    while #state.trend > state.trend_lookback_bars do table.remove(state.trend, 1) end
    state.swing_buffer[#state.swing_buffer + 1] = bar
    local swing_size = 2 * state.window + 1
    while #state.swing_buffer > swing_size do table.remove(state.swing_buffer, 1) end
    if #state.swing_buffer == swing_size then
        local mid = state.swing_buffer[state.window + 1]
        local lowest, highest = math.huge, -math.huge
        for i = 1, #state.swing_buffer do
            local c = state.swing_buffer[i]
            if c.low < lowest then lowest = c.low end
            if c.high > highest then highest = c.high end
        end
        if mid.low == lowest then
            state.last_swing_low = { ts = mid.ts_epoch, price = mid.low }
            state.swing_low_confirmed = true
        end
        if mid.high == highest then
            state.last_swing_high = { ts = mid.ts_epoch, price = mid.high }
            state.swing_high_confirmed = true
        end
    end
    update_short_setup(state, bar)
    update_long_setup(state, bar)
    local signals = {}
    local s1 = evaluate_short_trigger(state, bar); if s1 ~= nil then signals[#signals + 1] = s1 end
    local s2 = evaluate_long_trigger(state, bar); if s2 ~= nil then signals[#signals + 1] = s2 end
    local s3 = evaluate_short_touch(state, bar); if s3 ~= nil then signals[#signals + 1] = s3 end
    local s4 = evaluate_long_touch(state, bar); if s4 ~= nil then signals[#signals + 1] = s4 end
    local short_line, short_neck = nil, nil
    if state.short_armed then
        short_line = line_value_at(state.short_p1, state.short_p2, bar.ts_epoch)
        short_neck = line_value_at(state.short_p1, state.short_n2, bar.ts_epoch)
    end
    local long_line, long_neck = nil, nil
    if state.long_armed then
        long_line = line_value_at(state.long_p1, state.long_p2, bar.ts_epoch)
        long_neck = line_value_at(state.long_p1, state.long_n2, bar.ts_epoch)
    end
    return {
        swing_high = state.last_swing_high,
        swing_low = state.last_swing_low,
        short_setup = setup_table(state, "short", short_line, short_neck),
        long_setup = setup_table(state, "long", long_line, long_neck),
        short_trigger = state.short_trigger,
        long_trigger = state.long_trigger,
        signals = signals,
    }
end

return M
$LUA$;
BEGIN
    INSERT INTO backtestthis.indicators (code, name, description, is_public)
    VALUES (
        'krechetov_waves',
        'Волны Кречетова',
        'Паттерн волн Кречетова (p1-n1-p2-n2): зигзаг, линия входа p1-p2 и линия шеи p1-n2.',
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
            '[{"key":"segments","name":"Волны Кречетова"}]'::jsonb,
            '[
                {"name":"window","type":"int","default":3,"min":1,"max":20},
                {"name":"trend_lookback_bars","type":"int","default":60,"min":10,"max":500},
                {"name":"min_trend_pct","type":"float","default":0.02,"min":0.0,"max":1.0},
                {"name":"wave2_ratio","type":"float","default":1.0,"min":0.1,"max":5.0},
                {"name":"max_wait_bars","type":"int","default":150,"min":5,"max":1000},
                {"name":"entry_trigger","type":"enum","default":"touch","enum":["touch","break"]}
            ]'::jsonb,
            60
        )
        ON CONFLICT (version_hash) DO NOTHING;

        UPDATE backtestthis.indicators
        SET active_version_hash = v_hash
        WHERE id = v_ind_id AND active_version_hash IS NULL;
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
    ADD COLUMN IF NOT EXISTS drawings_truncated boolean NOT NULL DEFAULT false;

-- В журнале остаётся только единственная миграция 001_init.
DELETE FROM backtestthis.schema_migrations
    WHERE version <> '001_init';

INSERT INTO backtestthis.schema_migrations (version) VALUES ('001_init')
ON CONFLICT (version) DO NOTHING;

COMMIT;
