-- Листинг инструментов Bybit идёт через публичный REST market API, а
-- fetchInstruments разрешает адрес из provider_endpoints по каналу trading.
-- У 001_init строка bybit/trading отсутствовала, поэтому синхронизация
-- каталога падала с ErrNotConfigured. Отдельная миграция, а не правка
-- 001_init: применённая версия из schema_migrations пропускается, и живая
-- база иначе не получила бы новую строку. Файл идемпотентен.
BEGIN;

INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
    ('bybit', 'trading', 'rest', 'https://api.bybit.com')
ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
    SET url = EXCLUDED.url, protocol = EXCLUDED.protocol;

INSERT INTO backtestthis.schema_migrations (version) VALUES ('002_bybit_instruments_endpoint')
ON CONFLICT (version) DO NOTHING;

COMMIT;
