-- Календарь бирж: выгружено из кластерной базы trading_helper (mydatabase),
-- схема trading_helper, на 2026-12-13. special_sessions и market_holidays
-- в источнике пусты, их заполняют по мере необходимости.
-- Сид идемпотентен и повторно применяется при каждом деплое.
BEGIN;

-- Биржи. timezone и is_24_7 обновляются из сида, остальное не трогаем.
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
    ('BYBIT', 'UTC', true),
    ('HYPERLIQUID', 'UTC', true),
    ('MOEX', 'Europe/Moscow', false),
    ('NASDAQ', 'America/New_York', false),
    ('NYSE', 'America/New_York', false)
ON CONFLICT (code) DO UPDATE
    SET timezone = EXCLUDED.timezone, is_24_7 = EXCLUDED.is_24_7;

-- Первая версия сида ставила MOEX с 10:00; настоящая сетка начинается в 09:50.
DELETE FROM backtestthis.trading_sessions
    WHERE exchange_code = 'MOEX' AND start_time = '10:00' AND end_time = '18:40';

-- Недельная сетка бирж. Ручные правки переживают деплой: конфликтующие строки
-- не перезаписываются.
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

COMMIT;
