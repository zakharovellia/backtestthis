#!/usr/bin/env bash
# End-to-end proof of the market module against real PostgreSQL and Redis.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/e2e.sh"

trap 'e2e_cleanup' EXIT

e2e_start_db
e2e_apply_migrations
e2e_build

e2e_run_backend \
  -e HTTP_ADDR=":$E2E_BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$E2E_PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$E2E_REDIS_PORT/0" \
  -e PROVIDER_SECRETS_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

sqlq() { docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA "$@"; }
redis() { docker exec "$E2E_REDIS_CONTAINER" redis-cli "$@"; }

BASE="http://localhost:$E2E_BACKEND_PORT"

ADMIN_TOKEN='market-admin-session-token-012345678'
SVC_TOKEN='market-service-token-0123456789ab'
ADMIN_HASH=$(printf '%s' "$ADMIN_TOKEN" | sha256sum | cut -d' ' -f1)
SVC_HASH=$(printf '%s' "$SVC_TOKEN" | sha256sum | cut -d' ' -f1)

sqlq <<'SQL'
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
	('MOEX', 'Europe/Moscow', false),
	('SPB', 'Europe/Moscow', false),
	('CRYPTO', 'UTC', true)
ON CONFLICT (code) DO UPDATE SET timezone = EXCLUDED.timezone, is_24_7 = EXCLUDED.is_24_7;
DELETE FROM backtestthis.trading_sessions;
DELETE FROM backtestthis.special_sessions;
DELETE FROM backtestthis.market_holidays;
INSERT INTO backtestthis.trading_sessions (exchange_code, weekday, start_time, end_time)
	SELECT 'MOEX', w, '10:00', '18:40' FROM generate_series(1, 5) AS w;
INSERT INTO backtestthis.trading_sessions (exchange_code, weekday, start_time, end_time)
	VALUES ('SPB', 1, '22:00', '02:00');
INSERT INTO backtestthis.special_sessions (exchange_code, session_date, start_time, end_time, is_closed)
	VALUES ('MOEX', '2026-12-05', '10:00', '14:00', false);
INSERT INTO backtestthis.market_holidays (exchange_code, holiday_date, holiday_name)
	VALUES ('MOEX', '2026-12-31', 'Новый год');
INSERT INTO backtestthis.symbols (exchange_code, symbol, type, country, is_active) VALUES
	('MOEX', 'SBER', 'stock', 'RU', true),
	('MOEX', 'GAZP', 'stock', 'RU', true),
	('MOEX', 'OLD', 'stock', 'RU', false),
	('SPB', 'SBER', 'stock', 'RU', true),
	('CRYPTO', 'BTCUSDT', 'crypto', NULL, true);
INSERT INTO backtestthis.quotes (symbol_id, "interval", datetime, open, high, low, close, volume)
	SELECT s.id, '1min', t, v.o, v.h, v.l, v.c, v.vv
	FROM backtestthis.symbols s,
		(VALUES
			('2026-12-04 07:00:00+00'::timestamptz, 0, 0.5, -0.5, 0, 1),
			('2026-12-04 07:01:00+00'::timestamptz, 1, 1.5, 0.5, 1, 2),
			('2026-12-04 07:02:00+00'::timestamptz, 2, 2.5, 1.5, 2, 3),
			('2026-12-04 07:03:00+00'::timestamptz, 3, 3.5, 2.5, 3, 4),
			('2026-12-04 07:04:00+00'::timestamptz, 4, 4.5, 3.5, 4, 5),
			('2026-12-04 07:05:00+00'::timestamptz, 5, 5.5, 4.5, 5, 6),
			('2026-12-04 07:06:00+00'::timestamptz, 6, 6.5, 5.5, 6, 7),
			('2026-12-04 07:07:00+00'::timestamptz, 7, 7.5, 6.5, 7, 8),
			('2026-12-04 07:08:00+00'::timestamptz, 8, 8.5, 7.5, 8, 9),
			('2026-12-04 07:09:00+00'::timestamptz, 9, 9.5, 8.5, 9, 10)
		) AS v(t, o, h, l, c, vv)
	WHERE s.symbol = 'SBER' AND s.exchange_code = 'MOEX';
INSERT INTO backtestthis.quotes (symbol_id, "interval", datetime, open, high, low, close, volume)
	SELECT s.id, '1D', '2026-12-03 00:00:00+00'::timestamptz, 1, 2, 0.5, 1.5, 100
	FROM backtestthis.symbols s
	WHERE s.symbol = 'SBER' AND s.exchange_code = 'MOEX';
SQL

sqlq -c "INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed)
	VALUES ('github', 'market-admin', 'market-admin', 'admin', true)" >/dev/null
sqlq -c "INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '$ADMIN_HASH', now() + interval '1 day' FROM backtestthis.users WHERE login = 'market-admin'" >/dev/null
sqlq -c "INSERT INTO backtestthis.service_tokens (label, token_hash, scopes)
	VALUES ('e2e-market', '$SVC_HASH', '{market:read}')" >/dev/null

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
SVC=(-H "Authorization: Bearer $SVC_TOKEN")

T0=$(date -u -d '2026-12-04 07:00:00' +%s)
redis ZADD "live:bars:SBER:1min" $((T0 + 300)) \
	'{"datetime":"2026-12-04T07:05:00Z","open":50,"high":60,"low":40,"close":999,"volume":1}' >/dev/null
redis ZADD "live:bars:SBER:1min" $((T0 + 600)) \
	'{"datetime":"2026-12-04T07:10:00Z","open":10,"high":11,"low":9,"close":10.5,"volume":3}' >/dev/null
redis ZADD "live:bars:SBER:1min" $((T0 + 660)) \
	'{"datetime":"2026-12-04T07:11:00Z","open":10.5,"high":12,"low":10,"close":11.5,"volume":4}' >/dev/null
redis SET live:open:SBER \
	'{"bar":{"datetime":"2026-12-04T07:12:00Z","open":11,"high":12,"low":10.5,"close":11.8,"volume":2},"updated_at":"2026-12-04T07:12:30Z","closed":false}' >/dev/null
redis HSET market:turnover_7d MOEX:SBER 1234567.89 CRYPTO:BTCUSDT 999 >/dev/null

# 1. catalog order, inactive filtering, turnover enrichment
req GET "$BASE/api/GetSymbols" "${ADMIN[@]}"
expect_status "1 get symbols" 200
SYMBOLS=$(grep -o '"symbol":"[^"]*"' "$BODY" | cut -d'"' -f4 | tr '\n' ' ')
[ "$SYMBOLS" = "BTCUSDT GAZP SBER SBER " ] || fail "1 catalog order: $SYMBOLS"
expect_body "1 sber turnover" '"turnover_7d":1234567.89'
expect_body "1 btc turnover" '"turnover_7d":999'
NULLS=$(grep -o '"turnover_7d":null' "$BODY" | wc -l)
[ "$NULLS" = "2" ] || fail "1 expected 2 null turnovers, got $NULLS"
if grep -q 'strategy_id' "$BODY"; then fail "1 strategy_id leaked"; fi
pass "1 GetSymbols sorts by (exchange, symbol) and enriches turnover"

req GET "$BASE/api/GetSymbols?include_inactive=true" "${ADMIN[@]}"
expect_status "1b include inactive" 200
SYMBOLS=$(grep -o '"symbol":"[^"]*"' "$BODY" | cut -d'"' -f4 | tr '\n' ' ')
[ "$SYMBOLS" = "BTCUSDT GAZP OLD SBER SBER " ] || fail "1b inactive filtering: $SYMBOLS"
NULLS=$(grep -o '"turnover_7d":null' "$BODY" | wc -l)
[ "$NULLS" = "3" ] || fail "1b expected 3 null turnovers, got $NULLS"
pass "1b include_inactive=true adds the inactive row"

# 2. MOEX Friday hours: 10:00-18:40 local is 07:00-15:40 UTC
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-04" "${ADMIN[@]}"
expect_status "2 friday hours" 200
expect_body "2 friday start" '"trading_start_utc":"2026-12-04T07:00:00Z"'
expect_body "2 friday end" '"trading_end_utc":"2026-12-04T15:40:00Z"'
expect_body "2 friday exchange" '"exchange_timezone":"Europe/Moscow"'
expect_body "2 friday trading" '"is_trading_day":true'
pass "2 GetTradingHours MOEX Friday grid in UTC"

# 3. Saturday special session overrides the empty grid
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-05" "${ADMIN[@]}"
expect_status "3 saturday special" 200
expect_body "3 special start" '"trading_start_utc":"2026-12-05T07:00:00Z"'
expect_body "3 special end" '"trading_end_utc":"2026-12-05T11:00:00Z"'
pass "3 GetTradingHours MOEX Saturday special session"

# 4. Sunday is closed
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-06" "${ADMIN[@]}"
expect_status "4 sunday closed" 200
expect_body "4 no start" '"trading_start_utc":null'
expect_body "4 no end" '"trading_end_utc":null'
expect_body "4 not trading" '"is_trading_day":false'
expect_body "4 zero sessions" '"sessions_count":0'
pass "4 GetTradingHours MOEX Sunday closed"

# 5. the holiday closes the date and carries its name
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-31" "${ADMIN[@]}"
expect_status "5 holiday" 200
expect_body "5 holiday flag" '"is_holiday":true'
expect_body "5 holiday name" '"holiday_name":"Новый год"'
expect_body "5 holiday closed" '"is_trading_day":false'
pass "5 GetTradingHours MOEX New Year holiday"

# 6. SPB crossing window counts for the date it ends on
req GET "$BASE/api/GetTradingHours?symbol=SBER&exchange=SPB&date=2026-12-08" "${ADMIN[@]}"
expect_status "6 spb tuesday" 200
expect_body "6 crossing start" '"trading_start_utc":"2026-12-07T19:00:00Z"'
expect_body "6 crossing end" '"trading_end_utc":"2026-12-07T23:00:00Z"'
expect_body "6 crossing count" '"sessions_count":1'
pass "6 GetTradingHours SPB midnight-crossing window"

req GET "$BASE/api/GetTradingHours?symbol=SBER&exchange=SPB&date=2026-12-07" "${ADMIN[@]}"
expect_status "6b spb monday" 200
expect_body "6b monday closed" '"is_trading_day":false'
pass "6b GetTradingHours SPB Monday reports no session of its own"

# 7. the 24/7 exchange always opens on the UTC day
req GET "$BASE/api/GetTradingHours?symbol=BTCUSDT&date=2026-12-04" "${ADMIN[@]}"
expect_status "7 crypto 24x7" 200
expect_body "7 crypto start" '"trading_start_utc":"2026-12-04T00:00:00Z"'
expect_body "7 crypto end" '"trading_end_utc":"2026-12-04T23:59:59Z"'
expect_body "7 crypto count" '"sessions_count":1'
pass "7 GetTradingHours CRYPTO round the clock"

# 8. batch map over three dates and the 366-day cap
req GET "$BASE/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2026-12-04&date_to=2026-12-06" "${ADMIN[@]}"
expect_status "8 batch" 200
for date in 2026-12-04 2026-12-05 2026-12-06; do
	expect_body "8 batch key $date" "\"$date\":{"
done
req GET "$BASE/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2025-01-01&date_to=2026-12-02" "${ADMIN[@]}"
expect_status "8b batch over 366 days" 422
expect_body "8b batch text" "Диапазон дат больше 366 дней"
pass "8 GetTradingHoursBatch maps dates and caps the range"

# 9. FetchQuotes merges the hot tail under the stored history
req GET "$BASE/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T06:00:00Z&date_to=2026-12-04T08:00:00Z" "${ADMIN[@]}"
expect_status "9 fetch quotes" 200
BARS=$(grep -o '"datetime":"2026-12-04T07:[0-9][0-9]:00Z"' "$BODY" | wc -l)
[ "$BARS" = "12" ] || fail "9 expected 12 bars, got $BARS"
expect_body "9 stored wins the conflict" '"datetime":"2026-12-04T07:05:00Z","open":5,"high":5.5,"low":4.5,"close":5,"volume":6'
expect_body "9 hot tail last bar" '"datetime":"2026-12-04T07:11:00Z","open":10.5,"high":12,"low":10,"close":11.5,"volume":4'
if grep -q '"close":999' "$BODY"; then fail "9 hot conflict leaked"; fi
if grep -q '07:12:00Z' "$BODY"; then fail "9 forming snapshot leaked into history"; fi
pass "9 FetchQuotes 1min merges stored rows and the hot tail"

# 10. derived intervals aggregate the stored minutes only
req GET "$BASE/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z&interval=5min" "${ADMIN[@]}"
expect_status "10 five minutes" 200
BARS=$(grep -o '"datetime"' "$BODY" | wc -l)
[ "$BARS" = "2" ] || fail "10 expected 2 buckets, got $BARS"
expect_body "10 first bucket" '"datetime":"2026-12-04T07:00:00Z","open":0,"high":4.5,"low":-0.5,"close":4,"volume":15'
expect_body "10 second bucket" '"datetime":"2026-12-04T07:05:00Z","open":5,"high":9.5,"low":4.5,"close":9,"volume":40'
pass "10 FetchQuotes 5min aggregates stored minutes"

# 11. interval and size validation
req GET "$BASE/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z&interval=7min" "${ADMIN[@]}"
expect_status "11 bad interval" 422
expect_body "11 interval text" "Неизвестный интервал: 7min"
req GET "$BASE/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-01T00:00:00Z&date_to=2026-12-12T00:00:00Z" "${ADMIN[@]}"
expect_status "11b over the bar limit" 422
expect_body "11b limit text" "Слишком большой диапазон: больше 10 000 баров"
pass "11 FetchQuotes rejects unknown intervals and oversized ranges"

# 12. ambiguity names both exchanges; the exchange resolves it
req GET "$BASE/api/GetTradingHours?symbol=SBER" "${ADMIN[@]}"
expect_status "12 ambiguous" 422
expect_body "12 moex listed" "MOEX"
expect_body "12 spb listed" "SPB"
req GET "$BASE/api/GetLastQuote?symbol=SBER" "${ADMIN[@]}"
expect_status "12b ambiguous last quote" 422
req GET "$BASE/api/GetLastQuote?symbol=SBER&exchange=MOEX" "${ADMIN[@]}"
expect_status "12c resolved last quote" 200
pass "12 ambiguous symbol answers 422 with the exchange list"

# 13. unknown symbol
req GET "$BASE/api/GetTradingHours?symbol=NOPE" "${ADMIN[@]}"
expect_status "13 unknown" 404
expect_body "13 unknown text" "Символ не найден"
pass "13 unknown symbol answers 404"

# 14. GetLastQuote with and without the forming bar
req GET "$BASE/api/GetLastQuote?symbol=SBER&exchange=MOEX" "${ADMIN[@]}"
expect_status "14 last quote" 200
expect_body "14 hot tail quote" '"quote":{"datetime":"2026-12-04T07:11:00Z","open":10.5,"high":12,"low":10,"close":11.5,"volume":4}'
expect_body "14 not forming" '"forming":false'
req GET "$BASE/api/GetLastQuote?symbol=SBER&exchange=MOEX&include_forming=true" "${ADMIN[@]}"
expect_status "14b forming quote" 200
expect_body "14b forming bar" '"datetime":"2026-12-04T07:12:00Z","open":11,"high":12,"low":10.5,"close":11.8,"volume":2'
expect_body "14b forming flag" '"forming":true'
pass "14 GetLastQuote picks the hot tail and the forming bar"

# 15. Redis failure degrades to the stored history
docker stop "$E2E_REDIS_CONTAINER" >/dev/null
req GET "$BASE/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T06:00:00Z&date_to=2026-12-04T08:00:00Z" "${ADMIN[@]}"
expect_status "15 redis down" 200
BARS=$(grep -o '"datetime":"2026-12-04T07:[0-9][0-9]:00Z"' "$BODY" | wc -l)
[ "$BARS" = "10" ] || fail "15 expected 10 stored bars without Redis, got $BARS"
req GET "$BASE/api/GetSymbols" "${ADMIN[@]}"
expect_status "15b symbols without redis" 200
pass "15 a dead Redis never breaks stored history"

# 16. anonymous and bearer access
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-04"
expect_status "16 anonymous" 401
expect_header "16 WWW-Authenticate" "WWW-Authenticate: Bearer"
req GET "$BASE/api/GetTradingHours?symbol=GAZP&date=2026-12-04" "${SVC[@]}"
expect_status "16b bearer" 200
pass "16 market routes accept sessions and service tokens"

echo "E2E OK: all market checks passed"
