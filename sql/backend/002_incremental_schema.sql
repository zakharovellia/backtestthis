-- Догоняющая миграция: всё, что после выпуска платформы добавили правкой
-- самого 001_init.sql. apply.sh пропускает файл, чья версия уже записана в
-- schema_migrations, поэтому живая база, накатившая старый 001_init, новых
-- правок из него никогда не получала: таблицы индикаторов, стратегий и
-- бектестов, колонки аренды прогона, search_path базы. Здесь те же изменения
-- вынесены отдельным номером, чтобы свежая база и уже инициализированная
-- сходились к одной схеме. Файл идемпотентен: повторный запуск ничего не меняет.
BEGIN;

-- Сериализуем параллельные применения миграции (тесты и несколько контейнеров).
DO $$ BEGIN PERFORM pg_advisory_xact_lock(775511); END $$;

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
-- Пользовательские индикаторы, стратегии, задачи кодинг-агента и бектесты (Rust runtime).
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
    timeframes text[] NOT NULL DEFAULT '{}',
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
    timeframe text,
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
    timeframe text NOT NULL,
    date_from timestamptz NOT NULL,
    date_to timestamptz NOT NULL,
    initial_capital double precision NOT NULL CHECK (initial_capital > 0),
    position_size_pct double precision NOT NULL CHECK (position_size_pct > 0),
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
    wave_segments_truncated boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS backtestthis.backtest_trades (
    run_id uuid NOT NULL REFERENCES backtestthis.backtest_runs (id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    side text NOT NULL CHECK (side IN ('long', 'short')),
    qty double precision NOT NULL,
    entry_time timestamptz NOT NULL,
    entry_price double precision NOT NULL,
    entry_reason text NOT NULL DEFAULT '',
    exit_time timestamptz NOT NULL,
    exit_price double precision NOT NULL,
    exit_reason text NOT NULL DEFAULT '',
    pnl_abs double precision NOT NULL,
    pnl_pct double precision NOT NULL,
    bars integer,
    mae_pct double precision,
    mfe_pct double precision,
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
    ADD COLUMN IF NOT EXISTS timeframe text NOT NULL DEFAULT '5min',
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

-- Старые отдельные номера, которые эти же изменения когда-то применяли: после
-- слияния в 001_init их файлов больше нет, а записи в журнале остались.
DELETE FROM backtestthis.schema_migrations
    WHERE version IN ('002_bybit_instruments_endpoint', '003_maintenance', '004_finam_assets');

INSERT INTO backtestthis.schema_migrations (version) VALUES ('002_incremental_schema')
ON CONFLICT (version) DO NOTHING;

COMMIT;
