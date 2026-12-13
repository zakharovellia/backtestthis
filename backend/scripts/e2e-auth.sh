#!/usr/bin/env bash
# End-to-end proof of the auth slice against real PostgreSQL and Redis.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/e2e.sh"

STUB_CONTAINER="bt-e2e-stub"
STUB_PORT=8081

trap 'e2e_cleanup "$STUB_CONTAINER"' EXIT

e2e_start_db
e2e_apply_migrations
e2e_build

docker rm -f "$STUB_CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$STUB_CONTAINER" --network host -v "$E2E_BIN_DIR":/app:ro alpine:3.20 /app/githubstub >/dev/null

e2e_run_backend \
  -e HTTP_ADDR=":$E2E_BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$E2E_PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$E2E_REDIS_PORT/0" \
  -e PROVIDER_SECRETS_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" \
  -e GITHUB_CLIENT_ID=test-id \
  -e GITHUB_CLIENT_SECRET=test-secret \
  -e GITHUB_AUTHORIZE_URL="http://localhost:$STUB_PORT/login/oauth/authorize" \
  -e GITHUB_TOKEN_URL="http://localhost:$STUB_PORT/login/oauth/access_token" \
  -e GITHUB_API_URL="http://localhost:$STUB_PORT" \
  -e AUTH_CALLBACK_URL="http://localhost:$E2E_BACKEND_PORT/api/AuthCallback" \
  -e AUTH_COOKIE_SECURE=false

state_of() { sed -n 's/.*[?&]state=\([0-9a-f]*\).*/\1/p'; }
sql() { docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA -c "$1"; }
redis_cli() { docker exec "$E2E_REDIS_CONTAINER" redis-cli "$@"; }

BASE="http://localhost:$E2E_BACKEND_PORT"

# 1. health
req GET "$BASE/health"
expect_status "1 health status" 200
expect_body "1 health body" '{"status":"healthy"}'
pass '1 GET /health -> 200 {"status":"healthy"}'

# 2. login validation and state storage
req GET "$BASE/api/AuthLogin"
expect_status "2 login without provider" 422
expect_body "2 login without provider text" "Не указан провайдер"
pass "2a login without provider -> 422 Не указан провайдер"

req GET "$BASE/api/AuthLogin?provider=vk"
expect_status "2 unknown provider" 422
expect_body "2 unknown provider text" "Неизвестный провайдер: vk"
pass "2b login provider=vk -> 422 Неизвестный провайдер: vk"

req GET "$BASE/api/AuthLogin?provider=github&redirect=//evil"
expect_status "2 login success" 302
STATE=$(location | state_of)
[ -n "$STATE" ] || fail "2 login Location carries no state"
[ "$(redis_cli EXISTS "auth:state:$STATE")" = "1" ] || fail "2 state key missing in redis"
pass "2c login redirect=//evil -> 302 with state= in Location, state key in redis"

# 3. callback state is single-use
req GET "$BASE/api/AuthCallback?code=x&state=$STATE"
expect_status "3 first callback uses the state" 302
req GET "$BASE/api/AuthCallback?code=x&state=$STATE"
expect_status "3 reused state" 302
[ "$(location)" = "/?auth=error" ] || fail "3 reused state redirects to $(location), want /?auth=error"
pass "3 callback with used state -> 302 /?auth=error"
req GET "$BASE/api/AuthCallback?code=x&state=$STATE"
[ "$(location)" = "/?auth=error" ] || fail "3 reuse stays an error, got $(location)"
pass "3b reusing the same state stays an error"

# 4. новый пользователь допускается сразу
req GET "$BASE/api/AuthLogin?provider=github"
expect_status "4 fresh login" 302
STATE=$(location | state_of)
[ -n "$STATE" ] || fail "4 fresh login carries no state"
req GET "$BASE/api/AuthCallback?code=good&state=$STATE"
expect_status "4 allowed callback" 302
[ "$(location)" = "/?auth=ok" ] || fail "4 allowed redirect $(location), want /?auth=ok"
expect_header "4 allowed response sets cookie" "bt_session="
[ "$(sql "SELECT count(*) FROM backtestthis.users WHERE login='octocat'")" = "1" ] \
  || fail "4 user row for octocat missing"
pass "4 user is allowed by default -> 302 /?auth=ok with cookie"

# 4b. блокировка руками закрывает вход
sql "UPDATE backtestthis.users SET is_allowed=false WHERE login='octocat'" >/dev/null
req GET "$BASE/api/AuthLogin?provider=github"
expect_status "4b login for blocked user" 302
STATE=$(location | state_of)
req GET "$BASE/api/AuthCallback?code=good&state=$STATE"
expect_status "4b denied callback" 302
[ "$(location)" = "/?auth=denied" ] || fail "4b denied redirect $(location), want /?auth=denied"
expect_no_header "4b denied response carries no cookie" "set-cookie"
pass "4b blocked user -> 302 /?auth=denied, no Set-Cookie"

# 5. разблокировка и админ
sql "UPDATE backtestthis.users SET is_allowed=true, role='admin' WHERE login='octocat'" >/dev/null
req GET "$BASE/api/AuthLogin?provider=github"
expect_status "5 login for allowed user" 302
STATE=$(location | state_of)
req GET "$BASE/api/AuthCallback?code=good&state=$STATE"
expect_status "5 ok callback" 302
[ "$(location)" = "/?auth=ok" ] || fail "5 ok redirect $(location), want /?auth=ok"
SET_COOKIE=$(grep -i '^set-cookie:' "$HEADERS" | head -1)
echo "$SET_COOKIE" | grep -qi 'bt_session=' || fail "5 response carries no session cookie"
echo "$SET_COOKIE" | grep -qi 'httponly' || fail "5 session cookie is not HttpOnly"
COOKIE=$(printf '%s' "$SET_COOKIE" | sed -n 's/.*bt_session=\([0-9a-f]*\).*/\1/p')
[ -n "$COOKIE" ] || fail "5 session token not extracted from Set-Cookie"
pass "5 allowed admin login -> 302 /?auth=ok, Set-Cookie with HttpOnly, token extracted"

# 6. me and user list
req GET "$BASE/api/AuthMe" -H "Cookie: bt_session=$COOKIE"
expect_status "6 me status" 200
expect_body "6 me login" '"login":"octocat"'
expect_body "6 me role" '"role":"admin"'
USER_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
[ -n "$USER_ID" ] || fail "6 me response carries no id"
pass "6a GET /api/AuthMe with cookie -> 200 octocat admin"

req GET "$BASE/api/FetchUsers" -H "Cookie: bt_session=$COOKIE"
expect_status "6 fetch users status" 200
expect_body "6 fetch users has octocat" '"login":"octocat"'
pass "6b GET /api/FetchUsers -> 200 with the user"

# 7. role updates
req PUT "$BASE/api/UpdateUserRole" -H "Cookie: bt_session=$COOKIE" \
  -H "Content-Type: application/json" \
  --data-raw "{\"user_id\":\"$USER_ID\",\"role\":\"researcher\"}"
expect_status "7 own role" 409
expect_body "7 own role text" "Нельзя менять собственную роль"
pass "7a PUT /api/UpdateUserRole own id -> 409 Нельзя менять собственную роль"

req PUT "$BASE/api/UpdateUserRole" -H "Cookie: bt_session=$COOKIE" \
  -H "Content-Type: application/json" \
  --data-raw '{"user_id":"00000000-0000-0000-0000-000000000000","role":"owner"}'
expect_status "7 unknown role" 422
expect_body "7 unknown role text" "Неизвестная роль: owner"
pass "7b PUT /api/UpdateUserRole role=owner -> 422 Неизвестная роль: owner"

# 8. logout
req POST "$BASE/api/AuthLogout" -H "Cookie: bt_session=$COOKIE"
expect_status "8 logout" 204
pass "8a POST /api/AuthLogout -> 204"
req GET "$BASE/api/AuthMe" -H "Cookie: bt_session=$COOKIE"
expect_status "8 me after logout" 401
expect_header "8 WWW-Authenticate" "WWW-Authenticate: Bearer"
expect_header "8 clearing cookie" "bt_session=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0"
pass "8b AuthMe after logout -> 401 with WWW-Authenticate and clearing cookie"

# 9. service tokens
TOKEN_HASH=$(printf '%s' 'svc-token-0123456789abcdef' | sha256sum | cut -d' ' -f1)
sql "INSERT INTO backtestthis.service_tokens (label, token_hash, scopes) VALUES ('e2e-read', '$TOKEN_HASH', '{users:read}')" >/dev/null
NOSCOPE_HASH=$(printf '%s' 'svc-no-scopes-0123456789' | sha256sum | cut -d' ' -f1)
sql "INSERT INTO backtestthis.service_tokens (label, token_hash) VALUES ('e2e-noscope', '$NOSCOPE_HASH')" >/dev/null

req GET "$BASE/api/FetchUsers" -H "Authorization: Bearer svc-token-0123456789abcdef"
expect_status "9 scoped bearer" 403
pass "9a scoped service bearer on FetchUsers -> 403 (authenticated, not admin)"

req GET "$BASE/api/FetchUsers" -H "Authorization: Bearer svc-no-scopes-0123456789"
expect_status "9 empty scopes bearer" 403
pass "9b empty-scopes bearer -> 403"

req GET "$BASE/api/FetchUsers" -H "Authorization: Bearer short"
expect_status "9 malformed bearer" 401
pass "9c short bearer -> 401"

echo "E2E OK: all auth checks passed"
