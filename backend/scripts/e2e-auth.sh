#!/usr/bin/env bash
# End-to-end proof of the auth slice against real PostgreSQL and Redis.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PG_CONTAINER="bt-e2e-pg"
REDIS_CONTAINER="bt-e2e-redis"
STUB_CONTAINER="bt-e2e-stub"
BACKEND_CONTAINER="bt-e2e-backend"
PG_PORT=55432
REDIS_PORT=56379
BACKEND_PORT=18080
STUB_PORT=8081
BIN_DIR="$ROOT/backend/bin"
E2E_TMP="$(mktemp -d)"

cleanup() {
  docker rm -f "$BACKEND_CONTAINER" "$STUB_CONTAINER" "$PG_CONTAINER" "$REDIS_CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$E2E_TMP"
}
trap cleanup EXIT

docker rm -f "$BACKEND_CONTAINER" "$STUB_CONTAINER" "$PG_CONTAINER" "$REDIS_CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$PG_CONTAINER" -e POSTGRES_PASSWORD=pass -p "$PG_PORT:5432" postgres:16-alpine >/dev/null
docker run -d --name "$REDIS_CONTAINER" -p "$REDIS_PORT:6379" redis:7-alpine >/dev/null

pg_ready() { docker exec "$PG_CONTAINER" pg_isready -U postgres -q 2>/dev/null; }
redis_ready() { [ "$(docker exec "$REDIS_CONTAINER" redis-cli ping 2>/dev/null)" = "PONG" ]; }

for _ in $(seq 1 60); do pg_ready && break; sleep 1; done
pg_ready || { echo "FAIL postgres did not become ready"; exit 1; }
for _ in $(seq 1 60); do redis_ready && break; sleep 1; done
redis_ready || { echo "FAIL redis did not become ready"; exit 1; }

docker exec -i "$PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -q < "$ROOT/sql/backend/001_auth.sql"

mkdir -p "$BIN_DIR"
docker run --rm -v "$ROOT":/w -v go-mod-cache:/go/pkg/mod -v go-build-cache:/root/.cache/go-build -w /w/backend \
  golang:1.27-alpine sh -c "CGO_ENABLED=0 go build -o bin/backend ./cmd/backend && CGO_ENABLED=0 go build -o bin/githubstub ./scripts/githubstub"

if command -v curl >/dev/null 2>&1; then
  http() { curl -sS "$@"; }
else
  http() {
    local args=()
    local arg
    for arg in "$@"; do
      args+=("${arg/#$E2E_TMP//e2e}")
    done
    docker run --rm --network host --user "$(id -u):$(id -g)" -v "$E2E_TMP":/e2e curlimages/curl "${args[@]}"
  }
fi

docker run -d --name "$STUB_CONTAINER" --network host -v "$BIN_DIR":/app:ro alpine:3.20 /app/githubstub >/dev/null
docker run -d --name "$BACKEND_CONTAINER" --network host -v "$BIN_DIR":/app:ro \
  -e HTTP_ADDR=":$BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$REDIS_PORT/0" \
  -e GITHUB_CLIENT_ID=test-id \
  -e GITHUB_CLIENT_SECRET=test-secret \
  -e GITHUB_AUTHORIZE_URL="http://localhost:$STUB_PORT/login/oauth/authorize" \
  -e GITHUB_TOKEN_URL="http://localhost:$STUB_PORT/login/oauth/access_token" \
  -e GITHUB_API_URL="http://localhost:$STUB_PORT" \
  -e AUTH_CALLBACK_URL="http://localhost:$BACKEND_PORT/api/AuthCallback" \
  -e AUTH_COOKIE_SECURE=false \
  alpine:3.20 /app/backend >/dev/null

backend_ready() {
  [ "$(http -o /dev/null -w '%{http_code}' "http://localhost:$BACKEND_PORT/health" 2>/dev/null)" = "200" ]
}
for _ in $(seq 1 30); do backend_ready && break; sleep 1; done
backend_ready || { echo "FAIL backend did not become ready"; docker logs "$BACKEND_CONTAINER"; exit 1; }

HEADERS="$E2E_TMP/headers"
BODY="$E2E_TMP/body"
STATUS=""

req() {
  local method=$1
  local url=$2
  shift 2
  STATUS=$(http -o "$BODY" -D "$HEADERS" -w '%{http_code}' -X "$method" "$@" "$url")
}

fail() {
  echo "FAIL $1"
  echo "status: $STATUS"
  echo "--- headers ---"
  cat "$HEADERS"
  echo "--- body ---"
  cat "$BODY"
  exit 1
}

expect_status() { [ "$STATUS" = "$2" ] || fail "$1 (expected status $2, got $STATUS)"; }
expect_body() { grep -qF -- "$2" "$BODY" || fail "$1 (body missing: $2)"; }
expect_header() { grep -qiF -- "$2" "$HEADERS" || fail "$1 (headers missing: $2)"; }
expect_no_header() { if grep -qiF -- "$2" "$HEADERS"; then fail "$1 (headers unexpectedly contain: $2)"; fi; }
pass() { echo "PASS $1"; }

location() { grep -i '^location:' "$HEADERS" | head -1 | sed 's/^[Ll]ocation: *//' | tr -d '\r'; }
state_of() { sed -n 's/.*[?&]state=\([0-9a-f]*\).*/\1/p'; }
sql() { docker exec -i "$PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA -c "$1"; }
redis_cli() { docker exec "$REDIS_CONTAINER" redis-cli "$@"; }

BASE="http://localhost:$BACKEND_PORT"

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

# 4. denied user
req GET "$BASE/api/AuthLogin?provider=github"
expect_status "4 fresh login" 302
STATE=$(location | state_of)
[ -n "$STATE" ] || fail "4 fresh login carries no state"
req GET "$BASE/api/AuthCallback?code=good&state=$STATE"
expect_status "4 denied callback" 302
[ "$(location)" = "/?auth=denied" ] || fail "4 denied redirect $(location), want /?auth=denied"
expect_no_header "4 denied response carries no cookie" "set-cookie"
[ "$(sql "SELECT count(*) FROM trading_helper.users WHERE login='octocat'")" = "1" ] \
  || fail "4 user row for octocat missing"
pass "4 denied user -> 302 /?auth=denied, no Set-Cookie, user row created"

# 5. allowed admin login
sql "UPDATE trading_helper.users SET is_allowed=true, role='admin' WHERE login='octocat'" >/dev/null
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
sql "INSERT INTO trading_helper.service_tokens (label, token_hash, scopes) VALUES ('e2e-read', '$TOKEN_HASH', '{users:read}')" >/dev/null
NOSCOPE_HASH=$(printf '%s' 'svc-no-scopes-0123456789' | sha256sum | cut -d' ' -f1)
sql "INSERT INTO trading_helper.service_tokens (label, token_hash) VALUES ('e2e-noscope', '$NOSCOPE_HASH')" >/dev/null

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
