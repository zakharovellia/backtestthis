#!/usr/bin/env bash
# Опрашивает релизные теги release-* в GitHub и разворачивает новые версии
# backtestthis и code418 из GHCR. Запускается systemd-таймером раз в минуту.
set -Eeuo pipefail

STATE_DIR="${STATE_DIR:-/var/lib/backtestthis-release-sync}"
BACKTESTTHIS_DIR="${BACKTESTTHIS_DIR:-/opt/backtestthis}"
CODE418_DIR="${CODE418_DIR:-/opt/code418}"
BT_REPO="${BT_REPO:-zakharovellia/backtestthis}"
C418_REPO="${C418_REPO:-zakharovellia/code418}"

mkdir -p "$STATE_DIR"

log() {
  if command -v logger >/dev/null 2>&1; then
    logger -t backtestthis-release-sync -- "$*" || true
  fi
  echo "[backtestthis-release-sync] $*"
}

latest_tag() {
  local repo="$1"
  git ls-remote --refs --tags "https://github.com/${repo}.git" 'release-*' 2>/dev/null \
    | awk '{print $2}' \
    | sed 's#^refs/tags/##' \
    | sort -V \
    | tail -n 1
}

health_check() {
  local url="$1" expect="$2" tries="${3:-60}"
  local code=""
  for _ in $(seq 1 "$tries"); do
    code=$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)
    if [ "$code" = "$expect" ]; then
      return 0
    fi
    sleep 2
  done
  log "health check $url returned '$code', expected '$expect'"
  return 1
}

deploy_backtestthis() {
  local tag="$1" prev="$2"
  log "deploying backtestthis $tag"
  cd "$BACKTESTTHIS_DIR"
  git fetch --quiet --tags origin
  git checkout --quiet --force --detach "refs/tags/$tag"

  test -f .env || { log "missing $BACKTESTTHIS_DIR/.env"; return 1; }
  grep -Eq '^PROVIDER_SECRETS_KEY=[^[:space:]]+' .env || { log "PROVIDER_SECRETS_KEY is empty"; return 1; }
  ! grep -Eq '^PROVIDER_SECRETS_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=[[:space:]]*$' .env || { log "debug PROVIDER_SECRETS_KEY is not allowed"; return 1; }
  grep -Eq '^POSTGRES_PASSWORD=[^[:space:]]+' .env || { log "POSTGRES_PASSWORD is empty"; return 1; }

  if ! TAG="$tag" docker compose pull --quiet; then
    log "backtestthis image pull failed for $tag"
    return 1
  fi
  TAG="$tag" docker compose run --rm migrate || {
    log "backtestthis migrate failed for $tag"
    rollback_backtestthis "$prev"
    return 1
  }
  TAG="$tag" docker compose up -d --remove-orphans || {
    log "backtestthis compose up failed for $tag"
    rollback_backtestthis "$prev"
    return 1
  }
  if ! health_check "http://127.0.0.1:3000/api/AuthMe" 401 60; then
    log "backtestthis health check failed for $tag, rolling back"
    rollback_backtestthis "$prev"
    return 1
  fi
  echo "$tag" > "$STATE_DIR/backtestthis.tag"
  log "backtestthis deployed $tag"
}

rollback_backtestthis() {
  local prev="${1:-}"
  [ -n "$prev" ] || return 0
  log "rolling back backtestthis to $prev"
  cd "$BACKTESTTHIS_DIR" || return 0
  git checkout --quiet --force --detach "refs/tags/$prev" || return 0
  if TAG="$prev" docker compose pull --quiet; then
    TAG="$prev" docker compose up -d --remove-orphans || true
  else
    log "previous backtestthis images for $prev unavailable, leaving running containers"
  fi
}

deploy_code418() {
  local tag="$1" prev="$2"
  log "deploying code418 $tag"
  cd "$CODE418_DIR"
  git fetch --quiet --tags origin
  git checkout --quiet --force --detach "refs/tags/$tag"
  local files=(-f docker-compose.yml)
  if [ -f docker-compose.prod.yml ]; then
    files+=(-f docker-compose.prod.yml)
  fi
  if ! TAG="$tag" docker compose "${files[@]}" pull --quiet; then
    log "code418 image pull failed for $tag"
    return 1
  fi
  if ! TAG="$tag" docker compose "${files[@]}" up -d --remove-orphans; then
    log "code418 compose up failed for $tag"
    rollback_code418 "$prev"
    return 1
  fi
  if ! health_check "http://127.0.0.1:4180/api/state" 401 30; then
    log "code418 health check failed for $tag, rolling back"
    rollback_code418 "$prev"
    return 1
  fi
  echo "$tag" > "$STATE_DIR/code418.tag"
  log "code418 deployed $tag"
}

rollback_code418() {
  local prev="${1:-}"
  [ -n "$prev" ] || return 0
  log "rolling back code418 to $prev"
  cd "$CODE418_DIR" || return 0
  git checkout --quiet --force --detach "refs/tags/$prev" || return 0
  local files=(-f docker-compose.yml)
  if [ -f docker-compose.prod.yml ]; then
    files+=(-f docker-compose.prod.yml)
  fi
  if TAG="$prev" docker compose "${files[@]}" pull --quiet; then
    TAG="$prev" docker compose "${files[@]}" up -d --remove-orphans || true
  else
    log "previous code418 images for $prev unavailable, leaving running containers"
  fi
}

sync_backtestthis() {
  local latest current
  latest=$(latest_tag "$BT_REPO" || true)
  [ -n "$latest" ] || { log "no release tags found for $BT_REPO"; return 0; }
  current=$(cat "$STATE_DIR/backtestthis.tag" 2>/dev/null || true)
  if [ -z "$current" ]; then
    local head_tag=""
    head_tag=$(git -C "$BACKTESTTHIS_DIR" describe --tags --exact-match 2>/dev/null || true)
    if [ -n "$head_tag" ] && [ "$head_tag" = "$latest" ]; then
      echo "$latest" > "$STATE_DIR/backtestthis.tag"
      return 0
    fi
    current=$(cat "$STATE_DIR/backtestthis.tag" 2>/dev/null || true)
  fi
  if [ "$latest" = "$current" ]; then
    return 0
  fi
  deploy_backtestthis "$latest" "$current" || true
}

sync_code418() {
  local latest current
  latest=$(latest_tag "$C418_REPO" || true)
  [ -n "$latest" ] || return 0
  current=$(cat "$STATE_DIR/code418.tag" 2>/dev/null || true)
  if [ "$latest" = "$current" ]; then
    return 0
  fi
  deploy_code418 "$latest" "$current" || true
}

# Each application is independent: a failed deploy of one does not block the other.
sync_backtestthis
sync_code418
