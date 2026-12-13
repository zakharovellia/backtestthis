-- Данные провайдеров для рабочего запуска: адреса, биржи и маршруты котировок.
-- Ключи и токены здесь НЕ лежат, подключение с секретом создаётся в интерфейсе.
-- Сид идемпотентен и повторно применяется при каждом деплое.
BEGIN;

-- Биржи, на которые ссылаются маршруты и каталог инструментов.
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
    ('MOEX', 'Europe/Moscow', false),
    ('HYPERLIQUID', 'UTC', true),
    ('BYBIT', 'UTC', true)
ON CONFLICT (code) DO NOTHING;

-- Плановая сетка MOEX: основная и вечерняя сессии по будням.
-- Сверьте с тарифом брокера, расписание правится в этой же таблице.
INSERT INTO backtestthis.trading_sessions (exchange_code, weekday, start_time, end_time) VALUES
    ('MOEX', 1, '10:00', '18:40'), ('MOEX', 1, '19:00', '23:50'),
    ('MOEX', 2, '10:00', '18:40'), ('MOEX', 2, '19:00', '23:50'),
    ('MOEX', 3, '10:00', '18:40'), ('MOEX', 3, '19:00', '23:50'),
    ('MOEX', 4, '10:00', '18:40'), ('MOEX', 4, '19:00', '23:50'),
    ('MOEX', 5, '10:00', '18:40'), ('MOEX', 5, '19:00', '23:50')
ON CONFLICT (exchange_code, weekday, start_time) DO NOTHING;

-- quotes это поток, history для догрузки истории, trading для проб и состояния счёта.
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
    ('finam', 'quotes', 'ws', 'wss://api.finam.ru/ws'),
    ('finam', 'history', 'rest', 'https://api.finam.ru'),
    ('finam', 'trading', 'rest', 'https://api.finam.ru'),
    ('t-invest', 'trading', 'rest', 'https://invest-public-api.tinkoff.ru/rest'),
    ('hyperliquid', 'quotes', 'ws', 'wss://api.hyperliquid.xyz/ws'),
    ('hyperliquid', 'history', 'rest', 'https://api.hyperliquid.xyz/info'),
    ('hyperliquid', 'trading', 'rest', 'https://api.hyperliquid.xyz/info'),
    ('bybit', 'quotes', 'ws', 'wss://stream.bybit.com/v5/public/linear'),
    ('bybit', 'history', 'rest', 'https://api.bybit.com')
ON CONFLICT (provider_code, channel) WHERE is_active DO NOTHING;

-- Маршруты котировок: какую биржу ведёт какой провайдер и с каким приоритетом.
-- t-invest в маршрутах отсутствует: у стримера нет его адаптера, адрес нужен
-- только для проб и синхронизации инструментов в бекенде.
INSERT INTO backtestthis.provider_exchanges (exchange_code, channel, provider_code, priority) VALUES
    ('MOEX', 'quotes', 'finam', 100),
    ('HYPERLIQUID', 'quotes', 'hyperliquid', 100),
    ('BYBIT', 'quotes', 'bybit', 100)
ON CONFLICT (exchange_code, channel, provider_code) DO NOTHING;

COMMIT;
