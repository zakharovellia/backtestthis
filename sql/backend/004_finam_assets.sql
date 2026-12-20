-- Каталог Финама хранит только акции основной площадки (MISX, EQUITIES) и
-- фьючерсы срочного рынка (RTSX, FUTURES); остальные классы отбрасываются при
-- загрузке. Здесь гасятся уже накопленные строки других классов, чтобы они не
-- оставались в каталоге до следующей синхронизации. Файл идемпотентен.
BEGIN;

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

INSERT INTO backtestthis.schema_migrations (version) VALUES ('004_finam_assets')
ON CONFLICT (version) DO NOTHING;

COMMIT;
