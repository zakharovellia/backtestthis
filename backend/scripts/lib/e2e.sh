# Shared harness for per-module end-to-end scripts. Source from
# backend/scripts/<module>.sh; override the E2E_* variables before sourcing
# to run several modules side by side. Every container runs on the host
# network, so ports must be free on the host.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"

E2E_PG_CONTAINER="${E2E_PG_CONTAINER:-bt-e2e-pg}"
E2E_PG_PORT="${E2E_PG_PORT:-55432}"
E2E_REDIS_CONTAINER="${E2E_REDIS_CONTAINER:-bt-e2e-redis}"
E2E_REDIS_PORT="${E2E_REDIS_PORT:-56379}"
E2E_BACKEND_CONTAINER="${E2E_BACKEND_CONTAINER:-bt-e2e-backend}"
E2E_BACKEND_PORT="${E2E_BACKEND_PORT:-18080}"
E2E_BIN_DIR="${E2E_BIN_DIR:-$ROOT/backend/bin}"
E2E_TMP="$(mktemp -d)"

# e2e_cleanup removes every container the run started, plus any extra
# containers the caller passes by name, and the scratch directory.
e2e_cleanup() {
  timeout 30 docker rm -f "$@" "$E2E_BACKEND_CONTAINER" "$E2E_PG_CONTAINER" "$E2E_REDIS_CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$E2E_TMP"
}

# e2e_wait_ready вызывает проверку до успеха, не дольше минуты.
e2e_wait_ready() {
  local what=$1
  shift
  local i
  for i in $(seq 1 60); do
    if "$@"; then return 0; fi
    sleep 1
  done
  return 1
}

# e2e_start_db brings up postgres:16-alpine and redis:7-alpine and waits for
# both to answer. Имя освобождается до конца, иначе следующий набор после
# предыдущего может не получить контейнер или порт.
e2e_start_db() {
  timeout 30 docker rm -f "$E2E_PG_CONTAINER" "$E2E_REDIS_CONTAINER" >/dev/null 2>&1 || true
  local i
  for i in $(seq 1 30); do
    docker ps -a --format '{{.Names}}' | grep -qx "$E2E_PG_CONTAINER" || break
    sleep 1
  done
  timeout 120 docker run -d --name "$E2E_PG_CONTAINER" -e POSTGRES_PASSWORD=pass -p "$E2E_PG_PORT:5432" postgres:16-alpine >/dev/null
  timeout 120 docker run -d --name "$E2E_REDIS_CONTAINER" -p "$E2E_REDIS_PORT:6379" redis:7-alpine >/dev/null

  # Проверка по TCP: временный сервер initdb слушает только сокет, поэтому
  # проверка без хоста может ложно решить, что база готова.
  pg_ready() { timeout 10 docker exec "$E2E_PG_CONTAINER" pg_isready -h 127.0.0.1 -U postgres -q 2>/dev/null; }
  redis_ready() { [ "$(timeout 10 docker exec "$E2E_REDIS_CONTAINER" redis-cli ping 2>/dev/null)" = "PONG" ]; }

  if ! e2e_wait_ready postgres pg_ready; then
    echo "FAIL postgres did not become ready"
    docker ps -a --filter "name=$E2E_PG_CONTAINER" | tail -3
    timeout 20 docker logs "$E2E_PG_CONTAINER" 2>&1 | tail -20
    exit 1
  fi
  if ! e2e_wait_ready redis redis_ready; then
    echo "FAIL redis did not become ready"
    docker ps -a --filter "name=$E2E_REDIS_CONTAINER" | tail -3
    timeout 20 docker logs "$E2E_REDIS_CONTAINER" 2>&1 | tail -20
    exit 1
  fi
}

# e2e_apply_migrations applies sql/backend/*.sql in filename order.
e2e_apply_migrations() {
  local file
  for file in "$ROOT"/sql/backend/*.sql; do
    timeout 60 docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -q < "$file"
  done
}

# e2e_build builds the backend, the GitHub OAuth stub, and the provider
# stub into backend/bin/.
e2e_build() {
  mkdir -p "$E2E_BIN_DIR"
  timeout 600 docker run --rm -v "$ROOT":/w -v go-mod-cache:/go/pkg/mod -v go-build-cache:/root/.cache/go-build -w /w/backend \
    golang:1.27-alpine sh -c "CGO_ENABLED=0 go build -o bin/backend ./cmd/backend && CGO_ENABLED=0 go build -o bin/githubstub ./scripts/githubstub && CGO_ENABLED=0 go build -o bin/providerstub ./scripts/providerstub"
}

# e2e_run_backend starts the backend container on the host network. Extra
# arguments go to docker run, one -e NAME=value per environment entry.
e2e_run_backend() {
  timeout 30 docker rm -f "$E2E_BACKEND_CONTAINER" >/dev/null 2>&1 || true
  timeout 120 docker run -d --name "$E2E_BACKEND_CONTAINER" --network host -v "$E2E_BIN_DIR":/app:ro "$@" \
    alpine:3.20 /app/backend >/dev/null

  backend_ready() {
    [ "$(http --max-time 2 -o /dev/null -w '%{http_code}' "http://localhost:$E2E_BACKEND_PORT/health" 2>/dev/null)" = "200" ]
  }
  local i
  for i in $(seq 1 30); do backend_ready && break; sleep 1; done
  backend_ready || { echo "FAIL backend did not become ready"; docker logs "$E2E_BACKEND_CONTAINER"; exit 1; }
}

# http prefers host curl; without it, requests run through a throwaway
# curlimages/curl container, whose /e2e maps back to the scratch directory.
if command -v curl >/dev/null 2>&1; then
  http() { curl -sS "$@"; }
else
  http() {
    local args=()
    local arg
    for arg in "$@"; do
      args+=("${arg/#$E2E_TMP//e2e}")
    done
    timeout 15 docker run --rm --network host --user "$(id -u):$(id -g)" -v "$E2E_TMP":/e2e curlimages/curl "${args[@]}"
  }
fi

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
