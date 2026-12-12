BEGIN;

CREATE TABLE IF NOT EXISTS backtestthis.providers (
    code text PRIMARY KEY,
    name text NOT NULL,
    quote_load boolean NOT NULL DEFAULT false,
    trading_auth boolean NOT NULL DEFAULT false,
    service_required boolean NOT NULL DEFAULT false,
    default_currency text,
    history_depth_days integer
);

INSERT INTO backtestthis.providers (code, name, quote_load, trading_auth, service_required, default_currency) VALUES
    ('finam', 'Finam', true, true, true, 'RUB'),
    ('t-invest', 'T-Invest', true, true, true, 'RUB'),
    ('hyperliquid', 'Hyperliquid', true, true, false, 'USDC'),
    ('bybit', 'Bybit', true, false, false, NULL),
    ('tradingview', 'TradingView', false, false, false, NULL)
ON CONFLICT (code) DO NOTHING;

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

-- At most one active platform (service) connection per provider.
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

-- The columns the streamer reads for quote routes; nothing here is renamed.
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

-- The columns the streamer reads to resolve subscriptions.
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

INSERT INTO backtestthis.schema_migrations (version) VALUES ('004_providers');

COMMIT;
