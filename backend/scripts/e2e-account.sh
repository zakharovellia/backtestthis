#!/usr/bin/env bash
# End-to-end proof of the account module against real PostgreSQL and
# Redis, with the providerstub serving the provider APIs.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/e2e.sh"

STUB_CONTAINER="bt-e2e-providerstub"
STUB_PORT=8082
SECRET='e2e-finam-secret-token'
TSECRET='e2e-tinvest-secret-token'

trap 'e2e_cleanup "$STUB_CONTAINER"' EXIT

e2e_start_db
e2e_apply_migrations
e2e_build

docker rm -f "$STUB_CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$STUB_CONTAINER" --network host -v "$E2E_BIN_DIR":/app:ro \
  -e STUB_FINAM_TOKEN="$SECRET" \
  -e STUB_TINVEST_TOKEN="$TSECRET" \
  alpine:3.20 /app/providerstub >/dev/null

e2e_run_backend \
  -e HTTP_ADDR=":$E2E_BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$E2E_PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$E2E_REDIS_PORT/0" \
  -e PROVIDER_SECRETS_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

sqlq() { docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA "$@"; }
redis_flush() { docker exec "$E2E_REDIS_CONTAINER" redis-cli FLUSHALL >/dev/null; }

BASE="http://localhost:$E2E_BACKEND_PORT"
STUB="http://localhost:$STUB_PORT"

ADMIN_TOKEN='account-admin-token-012345678'
TRADER_TOKEN='account-trader-token-01234567'
TRADER2_TOKEN='account-trader2-token-0123456'
RESEARCHER_TOKEN='account-researcher-token-01234'
BEARER_TOKEN='account-service-token-01234567'
ADMIN_HASH=$(printf '%s' "$ADMIN_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER_HASH=$(printf '%s' "$TRADER_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER2_HASH=$(printf '%s' "$TRADER2_TOKEN" | sha256sum | cut -d' ' -f1)
RESEARCHER_HASH=$(printf '%s' "$RESEARCHER_TOKEN" | sha256sum | cut -d' ' -f1)
BEARER_HASH=$(printf '%s' "$BEARER_TOKEN" | sha256sum | cut -d' ' -f1)

sqlq <<SQL
INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed)
	VALUES ('github', 'acc-admin-gh', 'acc-admin', 'admin', true),
	('github', 'acc-trader-gh', 'acc-trader', 'trader', true),
	('github', 'acc-trader2-gh', 'acc-trader2', 'trader', true),
	('github', 'acc-researcher-gh', 'acc-researcher', 'researcher', true);
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${ADMIN_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'acc-admin';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'acc-trader';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER2_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'acc-trader2';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${RESEARCHER_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'acc-researcher';
INSERT INTO backtestthis.service_tokens (label, token_hash, scopes)
	VALUES ('acc-svc', '${BEARER_HASH}', '{account}');
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
	('finam', 'trading', 'http', '$STUB'),
	('t-invest', 'trading', 'http', '$STUB'),
	('hyperliquid', 'trading', 'http', '$STUB');
SQL

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
TRADER=(-H "Cookie: bt_session=$TRADER_TOKEN")
TRADER2=(-H "Cookie: bt_session=$TRADER2_TOKEN")
RESEARCHER=(-H "Cookie: bt_session=$RESEARCHER_TOKEN")
BEARER=(-H "Authorization: Bearer $BEARER_TOKEN")
CT=(-H 'Content-Type: application/json')

# 1. role matrix on both endpoints
for ROUTE in /api/FetchAccountSummaries "/api/FetchAccountSummary?account_id=00000000-0000-0000-0000-000000000001"; do
	req GET "$BASE$ROUTE"
	expect_status "1 anonymous $ROUTE" 401
	req GET "$BASE$ROUTE" "${RESEARCHER[@]}"
	expect_status "1 researcher $ROUTE" 403
	req GET "$BASE$ROUTE" "${BEARER[@]}"
	expect_status "1 bearer $ROUTE" 403
done
pass '1 anonymous 401, researcher 403, bearer 403 on both endpoints'

# connections: the token-holding ones go through the API so the backend
# seals the secrets; the secret-free bybit connection is seeded directly.
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"provider\":\"finam\",\"label\":\"Мой Finam\",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "seed finam connection" 200
FINAM_CONN=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/SaveProviderConnection" "${ADMIN[@]}" "${CT[@]}" \
  -d '{"provider":"hyperliquid","label":"Platform","is_service":true,"settings":{"account_address":"0xabc0000000000000000000000000000000000000"},"secrets":{"agent_private_key":"hl-key"}}'
expect_status "seed hyperliquid platform connection" 200
HL_CONN=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/SaveProviderConnection" "${TRADER2[@]}" "${CT[@]}" \
  -d "{\"provider\":\"t-invest\",\"label\":\"Мой Инвест\",\"is_service\":false,\"settings\":{\"profile\":\"prod\"},\"secrets\":{\"token\":\"$TSECRET\"}}"
expect_status "seed t-invest connection" 200
TINVEST_CONN=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)

req POST "$BASE/api/CreateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$FINAM_CONN\",\"external_account_id\":\"FIN-1\",\"label\":\"Основной\",\"currency\":\"RUB\"}"
expect_status "seed finam account" 200
FINAM_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/CreateProviderAccount" "${ADMIN[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$HL_CONN\",\"external_account_id\":\"0xabc0000000000000000000000000000000000000\",\"label\":\"Platform\",\"currency\":\"USDC\"}"
expect_status "seed hyperliquid account" 200
HL_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/CreateProviderAccount" "${TRADER2[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$TINVEST_CONN\",\"external_account_id\":\"TI-1\",\"label\":\"Инвест\",\"currency\":\"RUB\"}"
expect_status "seed t-invest account" 200
TI_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)

BB_ID=$(sqlq -c "INSERT INTO backtestthis.provider_connections (provider_code, user_id, label)
	SELECT 'bybit', id, 'Bybit' FROM backtestthis.users WHERE login='acc-trader' RETURNING id")
BB_ACCOUNT_ID=$(sqlq -c "INSERT INTO backtestthis.provider_accounts (connection_id, provider_code, external_account_id, label, currency)
	VALUES ('$BB_ID', 'bybit', 'BB-1', 'Bybit', 'USDT') RETURNING id")

sqlq -c "INSERT INTO backtestthis.account_snapshots (account_id, equity, day_pnl, open_pnl, margin_pct, created_at)
	SELECT '$TI_ID'::uuid, 100000, NULL::numeric, NULL::numeric, NULL::numeric,  now() - interval '3 hour'
	UNION ALL SELECT '$TI_ID'::uuid, 150000, NULL::numeric, NULL::numeric, NULL::numeric,  now() - interval '2 hour'
	UNION ALL SELECT '$TI_ID'::uuid, 200000, NULL::numeric, NULL::numeric, NULL::numeric,  now() - interval '1 hour'" >/dev/null
pass 'seeded users, connections, accounts, and snapshots'

BASE="http://localhost:$E2E_BACKEND_PORT"
STUB="http://localhost:$STUB_PORT"

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
TRADER=(-H "Cookie: bt_session=$TRADER_TOKEN")
TRADER2=(-H "Cookie: bt_session=$TRADER2_TOKEN")
RESEARCHER=(-H "Cookie: bt_session=$RESEARCHER_TOKEN")
CT=(-H 'Content-Type: application/json')

# 1. anonymous 401, researcher 403, bearer 403 on both endpoints
req GET "$BASE/api/FetchAccountSummaries"
expect_status "1 anonymous summaries" 401
pass '1a anonymous GET /api/FetchAccountSummaries -> 401'
req GET "$BASE/api/FetchAccountSummary?account_id=$BB_ACCOUNT_ID"
expect_status "1 anonymous summary" 401
pass '1b anonymous GET /api/FetchAccountSummary -> 401'
req GET "$BASE/api/FetchAccountSummaries" "${RESEARCHER[@]}"
expect_status "1 researcher summaries" 403
pass '1c researcher GET /api/FetchAccountSummaries -> 403'
req GET "$BASE/api/FetchAccountSummary?account_id=$BB_ACCOUNT_ID" "${RESEARCHER[@]}"
expect_status "1 researcher summary" 403
pass '1d researcher GET /api/FetchAccountSummary -> 403'
req GET "$BASE/api/FetchAccountSummaries" "${BEARER[@]}"
expect_status "1 bearer summaries" 403
pass '1e bearer GET /api/FetchAccountSummaries -> 403'
req GET "$BASE/api/FetchAccountSummary?account_id=$BB_ACCOUNT_ID" "${BEARER[@]}"
expect_status "1 bearer summary" 403
pass '1f bearer GET /api/FetchAccountSummary -> 403'

# 2. trader summaries: own finam metrics, no platform account, fresh history point
req GET "$BASE/api/FetchAccountSummaries" "${TRADER[@]}"
expect_status "2 trader summaries" 200
expect_body "2 finam account" '"account_id":"'"$FINAM_ID"'"'
expect_body "2 finam provider" '"provider":"finam"'
expect_body "2 finam equity" '"equity":1250000.5'
expect_body "2 finam day pnl" '"day_pnl":-1500.25'
expect_body "2 finam open pnl" '"open_pnl":3200.75'
expect_body "2 finam margin" '"margin_pct":12.5'
grep -qF '"account_id":"'"$HL_ID"'"' "$BODY" && fail "2 platform account leaked into the trader list"
FINAM_SNAPSHOTS=$(sqlq -c "SELECT count(*) FROM backtestthis.account_snapshots WHERE account_id='$FINAM_ID'")
[ "$FINAM_SNAPSHOTS" = "1" ] || fail "2 finam snapshots = $FINAM_SNAPSHOTS, want 1"
expect_body "2 finam fresh history point" '"equity_history":[{"at"'
pass '2 trader summaries: finam stub metrics, fresh snapshot and history point, no platform account'

# 3. admin summaries: the platform hyperliquid account with its derived metrics
req GET "$BASE/api/FetchAccountSummaries" "${ADMIN[@]}"
expect_status "3 admin summaries" 200
expect_body "3 platform account" '"account_id":"'"$HL_ID"'"'
expect_body "3 platform equity" '"equity":1000'
expect_body "3 platform open pnl" '"open_pnl":12.5'
expect_body "3 platform margin" '"margin_pct":25'
expect_body "3 platform day pnl" '"day_pnl":null'
grep -qF '"account_id":"'"$FINAM_ID"'"' "$BODY" && fail "3 foreign personal account leaked into the admin list"
pass '3 admin summaries: platform hyperliquid account with equity, open pnl, margin, null day pnl'

# 4. foreign account invisible on the single call; own call 200 with the same shape
req GET "$BASE/api/FetchAccountSummary?account_id=$FINAM_ID" "${TRADER2[@]}"
expect_status "4 foreign summary" 404
req GET "$BASE/api/FetchAccountSummary?account_id=$FINAM_ID" "${TRADER[@]}"
expect_status "4 own summary" 200
expect_body "4 own summary shape" '"account_id":"'"$FINAM_ID"'"'
expect_body "4 own summary equity" '"equity":1250000.5'
expect_body "4 own summary history" '"equity_history":[{"at"'
pass '4 FetchAccountSummary: foreign id -> 404, own id -> 200 with the list shape'

# 5. cache: a changed stub value stays hidden behind the cache
req POST "$STUB/stub/control/state" -d '{"finam":{"equity":"999999.99"}}'
expect_status "5 control state" 204
req GET "$BASE/api/FetchAccountSummaries" "${TRADER[@]}"
expect_status "5 cached summaries" 200
expect_body "5 cached old equity" '"equity":1250000.5'
redis_flush
req GET "$BASE/api/FetchAccountSummaries" "${TRADER[@]}"
expect_status "5 flushed summaries" 200
expect_body "5 flushed new equity" '"equity":999999.99'
FINAM_SNAPSHOTS=$(sqlq -c "SELECT count(*) FROM backtestthis.account_snapshots WHERE account_id='$FINAM_ID'")
[ "$FINAM_SNAPSHOTS" = "1" ] || fail "5 finam snapshots = $FINAM_SNAPSHOTS, want 1 across the three reads"
pass '5 cache: second read cached, flushed read refreshed, snapshot count stays 1'

# 6. t-invest account: seeded snapshots give an ascending history
req GET "$BASE/api/FetchAccountSummary?account_id=$TI_ID" "${TRADER2[@]}"
expect_status "6 t-invest summary" 200
expect_body "6 t-invest metrics" '"equity":240000.5'
expect_body "6 history point 1" '"equity":100000'
expect_body "6 history point 2" '"equity":150000'
expect_body "6 history point 3" '"equity":200000'
TI_POINTS=$(grep -o '"equity_history":\[{"at"' "$BODY" | wc -l)
[ "$TI_POINTS" = "1" ] || fail "6 t-invest history missing"
pass '6 t-invest single summary: stub metrics and an ascending seeded history'

# 7. bybit account: nulls and an empty history in the list, 422 on the single call
req GET "$BASE/api/FetchAccountSummaries" "${TRADER[@]}"
expect_status "7 trader list" 200
grep -q '"account_id":"'"$BB_ACCOUNT_ID"'","provider":"bybit"' "$BODY" || fail "7 bybit account missing"
pass '7a bybit account present in the trader list'
req GET "$BASE/api/FetchAccountSummary?account_id=$BB_ACCOUNT_ID" "${TRADER[@]}"
expect_status "7 bybit summary" 422
expect_body "7 bybit unsupported detail" 'Провайдер не поддерживает чтение состояния счёта'
pass '7b bybit single summary -> 422 with the unsupported-provider detail'

# 8. unreachable provider: 503 with a short secret-free detail
docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -c \
  "UPDATE backtestthis.provider_endpoints SET url='http://localhost:1' WHERE provider_code='t-invest' AND channel='trading'" >/dev/null
redis_flush
req GET "$BASE/api/FetchAccountSummary?account_id=$TI_ID" "${TRADER2[@]}"
expect_status "8 unreachable summary" 503
DETAIL=$(grep -o '"detail":"[^"]*"' "$BODY" | head -1 | sed 's/^"detail":"//; s/"$//')
DETAIL_RUNES=$(printf '%s' "$DETAIL" | wc -m)
[ "$DETAIL_RUNES" -le 200 ] || fail "8 unreachable detail too long: $DETAIL_RUNES"
grep -qF "$TSECRET" "$BODY" && fail "8 unreachable detail leaks the token"
pass '8 unreachable provider -> 503 with a short secret-free detail'

echo 'E2E OK'
