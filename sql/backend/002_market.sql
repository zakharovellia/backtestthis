BEGIN;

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

INSERT INTO backtestthis.schema_migrations (version) VALUES ('002_market');

COMMIT;
