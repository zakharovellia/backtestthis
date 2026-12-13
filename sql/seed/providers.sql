-- Данные провайдеров: адреса, маршруты котировок. Взяты из кластерной базы
-- trading_helper и приведены к каналам, которыми пользуется backend:
-- quotes это поток, history для догрузки, trading для REST-проб и чтения
-- состояния счёта (клиенты добавляют к базовому адресу свой путь).
-- Ключи и токены здесь НЕ лежат, подключение с секретом создаётся в интерфейсе.
-- Сид идемпотентен и повторно применяется при каждом деплое.
BEGIN;

-- Биржи заводятся сидом calendars.sql, он применяется раньше по имени файла.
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

-- Маршруты: какой провайдер ведёт биржу и с каким приоритетом. Приоритеты,
-- выставленные вручную, сохраняются.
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

COMMIT;
