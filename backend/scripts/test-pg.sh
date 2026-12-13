#!/usr/bin/env bash
# Runs the PostgreSQL store tests against a throwaway postgres. Packages run
# serially because they share the backtestthis schema and the auth tests
# truncate users, which the workspace tables reference.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PORT="${TEST_PG_PORT:-55436}"
CONTAINER="${TEST_PG_CONTAINER:-bt-pg-tests}"

docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$CONTAINER" -e POSTGRES_PASSWORD=pass -p "$PORT:5432" postgres:16-alpine >/dev/null
trap 'docker rm -f "$CONTAINER" >/dev/null 2>&1 || true' EXIT

# Проверяем по TCP: временный сервер initdb слушает только сокет, и готовая
# на вид база может на самом деле ещё инициализироваться.
ready=0
for _ in $(seq 1 60); do
  if docker exec "$CONTAINER" pg_isready -h 127.0.0.1 -U postgres -q 2>/dev/null; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != 1 ]; then
  echo "FAIL postgres did not become ready"
  docker ps -a --filter "name=$CONTAINER"
  docker logs "$CONTAINER" 2>&1 | tail -20
  exit 1
fi

for file in "$ROOT"/sql/backend/*.sql; do
  docker exec -i "$CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -q < "$file"
done

docker run --rm --network host \
  -e TEST_DATABASE_URL="postgres://postgres:pass@localhost:$PORT/postgres" \
  -v "$ROOT":/w -v go-mod-cache:/go/pkg/mod -v go-build-cache:/root/.cache/go-build \
  -w /w/backend golang:1.27-alpine go test -count=1 -p 1 ./...
