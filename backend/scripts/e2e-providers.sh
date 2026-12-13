#!/usr/bin/env bash
# End-to-end proof of the providers module against real PostgreSQL and
# Redis, with the providerstub serving the provider APIs.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/e2e.sh"

STUB_CONTAINER="bt-e2e-providerstub"
STUB_PORT=8082
DEAD_PORT=8083
SECRET='e2e-finam-secret-token'

trap 'e2e_cleanup "$STUB_CONTAINER"' EXIT

e2e_start_db
e2e_apply_migrations
e2e_build

docker rm -f "$STUB_CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$STUB_CONTAINER" --network host -v "$E2E_BIN_DIR":/app:ro \
  -e STUB_FINAM_TOKEN="$SECRET" \
  alpine:3.20 /app/providerstub >/dev/null

e2e_run_backend \
  -e HTTP_ADDR=":$E2E_BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$E2E_PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$E2E_REDIS_PORT/0" \
  -e PROVIDER_SECRETS_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

sqlq() { docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA "$@"; }
redis_get() { docker exec "$E2E_REDIS_CONTAINER" redis-cli --raw GET "$1"; }

BASE="http://localhost:$E2E_BACKEND_PORT"
STUB="http://localhost:$STUB_PORT"

ADMIN_TOKEN='providers-admin-token-012345678'
TRADER_TOKEN='providers-trader-token-01234567'
TRADER2_TOKEN='providers-trader2-token-0123456'
ADMIN_HASH=$(printf '%s' "$ADMIN_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER_HASH=$(printf '%s' "$TRADER_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER2_HASH=$(printf '%s' "$TRADER2_TOKEN" | sha256sum | cut -d' ' -f1)

sqlq <<SQL
INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed)
	VALUES ('github', 'prov-admin-gh', 'prov-admin', 'admin', true),
	('github', 'prov-trader-gh', 'prov-trader', 'trader', true),
	('github', 'prov-trader2-gh', 'prov-trader2', 'trader', true);
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${ADMIN_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'prov-admin';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'prov-trader';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER2_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'prov-trader2';
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
	('MOEX', 'Europe/Moscow', false),
	('HYPERLIQUID', 'UTC', true) ON CONFLICT (code) DO NOTHING;
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
	('finam', 'quotes', 'ws', '$STUB/stub/quotes'),
	('finam', 'history', 'http', '$STUB'),
	('finam', 'trading', 'http', '$STUB'),
	('t-invest', 'trading', 'http', '$STUB'),
	('hyperliquid', 'trading', 'http', '$STUB'),
	('bybit', 'quotes', 'http', '$STUB/stub/quotes')
ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE SET url = EXCLUDED.url, protocol = EXCLUDED.protocol;
INSERT INTO backtestthis.provider_exchanges (exchange_code, channel, provider_code) VALUES
	('MOEX', 'quotes', 'finam'),
	('HYPERLIQUID', 'quotes', 'hyperliquid')
ON CONFLICT (exchange_code, channel, provider_code) DO UPDATE SET priority = EXCLUDED.priority;
SQL

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
TRADER=(-H "Cookie: bt_session=$TRADER_TOKEN")
TRADER2=(-H "Cookie: bt_session=$TRADER2_TOKEN")
CT=(-H 'Content-Type: application/json')

# 1. anonymous is unauthorized
req GET "$BASE/api/FetchProviderSettings"
expect_status "1 anonymous settings" 401
pass '1 anonymous GET /api/FetchProviderSettings -> 401'

# 2. settings catalog: five specs, dashboard-parseable fields
req GET "$BASE/api/FetchProviderSettings" "${TRADER[@]}"
expect_status "2 settings status" 200
for code in finam t-invest hyperliquid bybit tradingview; do
	expect_body "2 provider $code" "\"code\":\"$code\""
done
expect_body "2 finam field kind" '"kind":"secret"'
expect_body "2 finam label key" '"label_key":"set.prov.finam.token"'
grep -q '"code":"tradingview","name":"TradingView","quote_probe_supported":false' "$BODY" \
	|| fail "2 tradingview must not support quote probes"
pass '2 GET /api/FetchProviderSettings lists the five specs with fields'

# 3. trader creates a personal finam connection; the secret never returns
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"provider\":\"finam\",\"label\":\" Мой Finam \",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "3 trader save" 200
expect_body "3 trimmed label" '"label":"Мой Finam"'
expect_body "3 owner" '"owner":"prov-trader"'
expect_body "3 secret state" '"field_key":"token","has_value":true'
grep -qF "$SECRET" "$BODY" && fail "3 save response leaks the secret"
FINAM_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
STORED=$(sqlq -c "SELECT count(*) FROM backtestthis.provider_connection_secrets WHERE connection_id='$FINAM_ID' AND key_version=1")
[ "$STORED" = "1" ] || fail "3 secret row missing (key_version 1)"
pass '3 trader saves a personal finam connection; secret stored encrypted, not returned'

# 4. service connections: trader 403, admin ok, duplicate 409
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"hyperliquid","label":"Platform","is_service":true,"settings":{"account_address":"0xabc0000000000000000000000000000000000000"},"secrets":{"agent_private_key":"hl-key"}}'
expect_status "4 trader service connection" 403
pass '4a trader creating a service connection -> 403'

req POST "$BASE/api/SaveProviderConnection" "${ADMIN[@]}" "${CT[@]}" \
  -d '{"provider":"hyperliquid","label":"Platform","is_service":true,"settings":{"account_address":"0xabc0000000000000000000000000000000000000"},"secrets":{"agent_private_key":"hl-key"}}'
expect_status "4 admin service connection" 200
HL_SERVICE_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)

req POST "$BASE/api/SaveProviderConnection" "${ADMIN[@]}" "${CT[@]}" \
  -d '{"provider":"hyperliquid","label":"Platform 2","is_service":true,"settings":{"account_address":"0xabc0000000000000000000000000000000000000"},"secrets":{"agent_private_key":"hl-key"}}'
expect_status "4 duplicate service connection" 409
pass '4b admin creates the platform connection; a second active one -> 409'

req POST "$BASE/api/SaveProviderConnection" "${ADMIN[@]}" "${CT[@]}" \
  -d "{\"provider\":\"finam\",\"label\":\"Platform finam\",\"is_service\":true,\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "4 admin finam service connection" 200
grep -qF "$SECRET" "$BODY" && fail "4 finam service response leaks the secret"

# 5. edit rules: provider and is_service immutable, foreign 404
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"bybit\",\"label\":\"x\",\"is_service\":false,\"settings\":{},\"secrets\":{}}"
expect_status "5 provider change" 422
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"label\":\"x\",\"is_service\":true,\"settings\":{},\"secrets\":{}}"
expect_status "5 is_service change" 422
req POST "$BASE/api/SaveProviderConnection" "${TRADER2[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"label\":\"steal\",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"x\"}}"
expect_status "5 foreign connection" 404
pass '5 SaveProviderConnection edit rules: 422 immutable fields, 404 foreign'

# 6. secret merge: missing key keeps, empty clears, value replaces
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"label\":\"Мой Finam\",\"is_service\":false,\"settings\":{},\"secrets\":{}}"
expect_status "6 missing key keeps" 200
expect_body "6 kept secret state" '"field_key":"token","has_value":true'
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"label\":\"Мой Finam\",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"\"}}"
expect_status "6 empty clears" 200
expect_body "6 cleared secret state" '"field_key":"token","has_value":false'
grep -qF "$SECRET" "$BODY" && fail "6 response leaks the cleared secret"
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"label\":\"Мой Finam\",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "6 value restores" 200
pass '6 secret merge: missing keeps, empty clears, value re-stores'

# 7. draft probe with the stub: ok, latency, discovered accounts
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"finam","settings":{},"secrets":{"token":"'$SECRET'"}}'
expect_status "7 finam draft probe" 200
expect_body "7 probe ok" '"ok":true'
grep -q '"latency_ms":[0-9]' "$BODY" || fail "7 probe latency missing"
expect_body "7 discovered account" '"external_account_id":"FIN-1","label":"Основной","currency":"RUB"'
pass '7 draft probe against the finam stub -> 200 with latency and accounts'

# 8. saved probe by id; foreign id 404
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" -d "{\"id\":\"$FINAM_ID\"}"
expect_status "8 saved probe" 200
expect_body "8 saved probe ok" '"ok":true'
req POST "$BASE/api/TestProviderConnection" "${TRADER2[@]}" "${CT[@]}" -d "{\"id\":\"$FINAM_ID\"}"
expect_status "8 foreign saved probe" 404
pass '8 saved probe by id -> 200; foreign id -> 404'

# 9. provider refusal and unreachable stub
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"finam","settings":{},"secrets":{"token":"wrong-token"}}'
expect_status "9 provider refusal" 422
grep -qF "$SECRET" "$BODY" && fail "9 refusal detail leaks a secret"
sqlq -c "UPDATE backtestthis.provider_endpoints SET url='http://127.0.0.1:$DEAD_PORT' WHERE provider_code='finam' AND channel='trading'" >/dev/null
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"provider\":\"finam\",\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "9 unreachable stub" 503
DETAIL=$(grep -o '"detail":"[^"]*"' "$BODY" | head -1)
[ ${#DETAIL} -le 220 ] || fail "9 unreachable detail too long: $DETAIL"
grep -qF "$SECRET" "$BODY" && fail "9 unreachable detail leaks the secret"
sqlq -c "UPDATE backtestthis.provider_endpoints SET url='$STUB' WHERE provider_code='finam' AND channel='trading'" >/dev/null
pass '9 refusal -> 422, unreachable -> 503 with a short secret-free detail'

# 10. hyperliquid and t-invest probes through their isolated clients
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"hyperliquid","settings":{"account_address":"0xabc0000000000000000000000000000000000000"},"secrets":{"agent_private_key":"hl-key"}}'
expect_status "10 hyperliquid probe" 200
expect_body "10 hyperliquid account" '"external_account_id":"0xabc0000000000000000000000000000000000000","label":"0xabc0000000000000000000000000000000000000","currency":"USDC"'
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"t-invest","settings":{"profile":"prod"},"secrets":{"token":"tinvest-token"}}'
expect_status "10 t-invest probe" 200
expect_body "10 t-invest account" '"external_account_id":"TI-1"'
pass '10 hyperliquid and t-invest probes discover accounts'

# 11. trading-auth-unsupported targets answer 422
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d '{"provider":"bybit","settings":{},"secrets":{}}'
expect_status "11 bybit trading probe" 422
pass '11 bybit trading probe -> 422 (trading auth unsupported)'

# 12. zero and several targets
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" -d '{}'
expect_status "12 zero targets" 422
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$FINAM_ID\",\"provider\":\"finam\",\"settings\":{},\"secrets\":{}}"
expect_status "12 several targets" 422
pass '12 zero and several probe targets -> 422'

# 13. quote-source probe: admin only, writes last_check, empty accounts
req POST "$BASE/api/TestProviderConnection" "${TRADER[@]}" "${CT[@]}" -d '{"provider_code":"bybit"}'
expect_status "13 trader quote probe" 403
req POST "$BASE/api/TestProviderConnection" "${ADMIN[@]}" "${CT[@]}" -d '{"provider_code":"tradingview"}'
expect_status "13 tradingview quote probe" 422
req POST "$BASE/api/TestProviderConnection" "${ADMIN[@]}" "${CT[@]}" -d '{"provider_code":"bybit"}'
expect_status "13 admin quote probe" 200
expect_body "13 quote probe accounts" '"accounts":[]'
LAST_CHECK=$(redis_get "provider:last_check:bybit")
echo "$LAST_CHECK" | grep -q '"ok":true' || fail "13 last_check missing ok: $LAST_CHECK"
echo "$LAST_CHECK" | grep -q '"latency_ms"' || fail "13 last_check missing latency"
pass '13 provider_code probe: admin only, accounts [], last_check in Redis'

# 14. accounts: create with defaults, 409 binding, idempotent repeat
req POST "$BASE/api/CreateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$FINAM_ID\",\"external_account_id\":\"FIN-1\",\"label\":\"Основной\",\"currency\":\"RUB\"}"
expect_status "14 create account" 200
expect_body "14 default risk" '"risk_pct":1'
expect_body "14 null daily loss" '"max_daily_loss_pct":null'
expect_body "14 null positions" '"max_positions":null'
ACCOUNT_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/CreateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$FINAM_ID\",\"external_account_id\":\"FIN-1\",\"label\":\"Основной\",\"currency\":\"RUB\"}"
expect_status "14 repeat create" 200
REPEAT_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
[ "$REPEAT_ID" = "$ACCOUNT_ID" ] || fail "14 repeat created a new row"
req POST "$BASE/api/SaveProviderConnection" "${TRADER2[@]}" "${CT[@]}" \
  -d '{"provider":"bybit","label":"Bybit T2","is_service":false,"settings":{},"secrets":{}}'
expect_status "14 trader2 connection" 200
TRADER2_CONN=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/CreateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$TRADER2_CONN\",\"external_account_id\":\"X\",\"label\":\"x\",\"currency\":\"RUB\"}"
expect_status "14 foreign binding" 409
pass '14 CreateProviderAccount: defaults, idempotent repeat, foreign binding 409'

# 15. tri-state limit updates
req POST "$BASE/api/UpdateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"risk_pct\":2.5,\"max_daily_loss_pct\":10,\"max_positions\":3}"
expect_status "15 set limits" 200
expect_body "15 risk set" '"risk_pct":2.5'
expect_body "15 loss set" '"max_daily_loss_pct":10'
expect_body "15 positions set" '"max_positions":3'
req POST "$BASE/api/UpdateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"risk_pct\":3}"
expect_status "15 absent unchanged" 200
expect_body "15 loss kept" '"max_daily_loss_pct":10'
req POST "$BASE/api/UpdateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"max_daily_loss_pct\":null,\"max_positions\":null}"
expect_status "15 null clears" 200
expect_body "15 loss cleared" '"max_daily_loss_pct":null'
req POST "$BASE/api/UpdateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"risk_pct\":0}"
expect_status "15 zero risk" 422
req POST "$BASE/api/UpdateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"risk_pct\":null}"
expect_status "15 null risk" 422
req POST "$BASE/api/UpdateProviderAccount" "${TRADER2[@]}" "${CT[@]}" \
  -d "{\"id\":\"$ACCOUNT_ID\",\"risk_pct\":5}"
expect_status "15 foreign account" 404
pass '15 UpdateProviderAccount tri-state: set, keep, clear; bad values 422; foreign 404'

# 16. foreign account invisible in the list
req GET "$BASE/api/FetchProviderAccounts" "${TRADER2[@]}"
expect_status "16 foreign list" 200
grep -qF "$ACCOUNT_ID" "$BODY" && fail "16 foreign account leaked into the list"
req GET "$BASE/api/FetchProviderAccounts" "${TRADER[@]}"
expect_status "16 own list" 200
expect_body "16 own account present" "\"id\":\"$ACCOUNT_ID\""
pass '16 FetchProviderAccounts shows only the owner its accounts'

# 17. execution_settings row blocks the account delete
sqlq -c "INSERT INTO backtestthis.execution_settings (account_id) VALUES ('$ACCOUNT_ID')" >/dev/null
req POST "$BASE/api/DeleteProviderAccount" "${TRADER[@]}" "${CT[@]}" -d "{\"id\":\"$ACCOUNT_ID\"}"
expect_status "17 guarded delete" 409
sqlq -c "DELETE FROM backtestthis.execution_settings WHERE account_id='$ACCOUNT_ID'" >/dev/null
req POST "$BASE/api/DeleteProviderAccount" "${TRADER[@]}" "${CT[@]}" -d "{\"id\":\"$ACCOUNT_ID\"}"
expect_status "17 freed delete" 204
pass '17 active execution_settings row -> 409; without it -> 204'

# 18. sync counters, then soft-deactivate with a shortened stub list
req POST "$BASE/api/SyncProviderInstruments" "${TRADER[@]}" "${CT[@]}" -d '{"provider":"finam"}'
expect_status "18 trader sync" 403
req POST "$BASE/api/SyncProviderInstruments" "${ADMIN[@]}" "${CT[@]}" -d '{"provider":"bybit"}'
expect_status "18 bybit sync" 422
req POST "$BASE/api/SyncProviderInstruments" "${ADMIN[@]}" "${CT[@]}" -d '{"provider":"finam"}'
expect_status "18 finam sync" 200
expect_body "18 created count" '"created":3'
expect_body "18 total" '"total":3'
req POST "$BASE/api/SyncProviderInstruments" "${ADMIN[@]}" "${CT[@]}" -d '{"provider":"hyperliquid"}'
expect_status "18 hyperliquid sync" 200
expect_body "18 hyperliquid created" '"created":3'
COUNT=$(sqlq -c "SELECT count(*) FROM backtestthis.symbol_provider_mappings WHERE provider_code='finam' AND is_active")
[ "$COUNT" = "3" ] || fail "18 active finam mappings = $COUNT"
pass '18 SyncProviderInstruments: admin only, counters per provider'

req POST "$STUB/stub/control/instruments" -d '{"finam":[{"symbol":"SBER","exchange":"MOEX","type":"stock","country":"RU"},{"symbol":"GAZP","exchange":"MOEX","type":"stock","country":"RU"}]}' >/dev/null
req POST "$BASE/api/SyncProviderInstruments" "${ADMIN[@]}" "${CT[@]}" -d '{"provider":"finam"}'
expect_status "18 shortened sync" 200
expect_body "18 deactivated count" '"deactivated":1'
STATE=$(sqlq -c "SELECT s.is_active FROM backtestthis.symbols s WHERE s.exchange_code='MOEX' AND s.symbol='VTBR'")
[ "$STATE" = "f" ] || fail "18 VTBR not soft-deactivated"
ROWS=$(sqlq -c "SELECT count(*) FROM backtestthis.symbols WHERE exchange_code='MOEX' AND symbol='VTBR'")
[ "$ROWS" = "1" ] || fail "18 VTBR row was deleted"
MSTATE=$(sqlq -c "SELECT m.is_active FROM backtestthis.symbol_provider_mappings m JOIN backtestthis.symbols s ON s.id=m.symbol_id WHERE s.symbol='VTBR' AND m.provider_code='finam'")
[ "$MSTATE" = "f" ] || fail "18 VTBR mapping not deactivated"
pass '18 shortened list soft-deactivates the disappeared symbol and mapping, no delete'

# 19. settings reflect the sync: instruments_count and admin sees the platform connection
req GET "$BASE/api/FetchProviderSettings" "${ADMIN[@]}"
expect_status "19 admin settings" 200
COUNT=$(grep -o '"instruments_count":[0-9]*' "$BODY" | sed -n '2p' | cut -d: -f2)
[ "$COUNT" = "2" ] || fail "19 finam instruments_count = $COUNT, want 2"
grep -qF '"owner":null' "$BODY" || fail "19 platform connection owner not null"
pass '19 instruments_count follows the active mappings; admin sees the platform connection'

# 20. connection delete guards
sqlq -c "INSERT INTO backtestthis.provider_accounts (connection_id, provider_code, external_account_id, label, currency)
	SELECT id, 'finam', 'KEEP-1', 'Держатель', 'RUB' FROM backtestthis.provider_connections WHERE id='$FINAM_ID'" >/dev/null
req POST "$BASE/api/DeleteProviderConnection" "${TRADER[@]}" "${CT[@]}" -d "{\"id\":\"$FINAM_ID\"}"
expect_status "20 delete with accounts" 409
sqlq -c "DELETE FROM backtestthis.provider_accounts WHERE external_account_id='KEEP-1'" >/dev/null
req POST "$BASE/api/DeleteProviderConnection" "${TRADER[@]}" "${CT[@]}" -d "{\"id\":\"$FINAM_ID\"}"
expect_status "20 freed delete" 204
pass '20 DeleteProviderConnection: accounts bound -> 409, clean -> 204'

echo 'E2E OK'
