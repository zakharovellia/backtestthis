-- Единственная стартовая миграция: схема и данные, с которыми платформа
-- работает сразу после docker compose up. Данные провайдеров и календаря
-- выгружены из рабочей базы платформы. Секретов подключений здесь нет,
-- их пользователь вводит в интерфейсе. Файл идемпотентен: повторный запуск
-- ничего не ломает и не перезаписывает ручные правки расписаний.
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

INSERT INTO backtestthis.schema_migrations (version) VALUES ('001_init')
ON CONFLICT (version) DO NOTHING;

COMMIT;
