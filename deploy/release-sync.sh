#!/usr/bin/env bash
# Опрашивает релизные теги release-* в GitHub и разворачивает новые версии
# backtestthis и code418 одним compose-стеком из /opt/backtestthis.
set -Eeuo pipefail

STATE_DIR="${STATE_DIR:-/var/lib/backtestthis-release-sync}"
BACKTESTTHIS_DIR="${BACKTESTTHIS_DIR:-/opt/backtestthis}"
BT_REPO="${BT_REPO:-zakharovellia/backtestthis}"
C418_REPO="${C418_REPO:-zakharovellia/code418}"

mkdir -p "$STATE_DIR"

log() {
  if command -v logger >/dev/null 2>&1; then
    logger -t backtestthis-release-sync -- "$*" || true
  fi
  echo "[backtestthis-release-sync] $*"
}

read_env_var() {
  local file="$1" key="$2"
  [ -f "$file" ] || return 0
  awk -F= -v k="$key" '
    $0 ~ "^[[:space:]]*" k "=" {
      sub(/^[^=]*=/, "", $0)
      gsub(/\r$/, "", $0)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", $0)
      if ((substr($0, 1, 1) == "\"" && substr($0, length($0), 1) == "\"") ||
          (substr($0, 1, 1) == "\x27" && substr($0, length($0), 1) == "\x27")) {
        $0 = substr($0, 2, length($0) - 2)
      }
      val = $0
    }
    END { print val }
  ' "$file"
}

notify_telegram() {
  local text="$1"
  local env_file="$BACKTESTTHIS_DIR/.env"
  local token chat_id
  token=$(read_env_var "$env_file" "TELEGRAM_BOT_TOKEN")
  chat_id=$(read_env_var "$env_file" "DEPLOY_TELEGRAM_CHAT_ID")
  [ -n "$token" ] && [ -n "$chat_id" ] || return 0
  curl -fsS --max-time 10 -X POST "https://api.telegram.org/bot${token}/sendMessage" \
    --data-urlencode "chat_id=${chat_id}" \
    --data-urlencode "text=${text}" \
    --data-urlencode "disable_web_page_preview=true" >/dev/null 2>&1 \
    || log "telegram deploy notification failed"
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

cleanup_legacy_code418() {
  # Раньше code418 запускался отдельным compose-проектом; убираем его контейнер,
  # volume code418_code418-data при этом сохраняется и подхватывается новым compose.
  if docker ps -a --format '{{.Names}}' | grep -qx 'code418-code418-1'; then
    log "removing legacy standalone code418 container"
    docker rm -f code418-code418-1 >/dev/null 2>&1 || true
  fi
}

rollback_all() {
  local prev_bt="${1:-}" prev_c418="${2:-}"
  [ -n "$prev_bt" ] || return 0
  log "rolling back to backtestthis=$prev_bt code418=${prev_c418:-latest}"
  cd "$BACKTESTTHIS_DIR" || return 0
  git checkout --quiet --force --detach "refs/tags/$prev_bt" || return 0
  export TAG="$prev_bt"
  export CODE418_TAG="${prev_c418:-latest}"
  if docker compose pull --quiet; then
    docker compose up -d --remove-orphans || true
  else
    log "previous images for $prev_bt unavailable, leaving running containers"
  fi
}

deploy_all() {
  local bt_tag="$1" c418_tag="$2" prev_bt="$3" prev_c418="$4"
  log "deploying backtestthis=$bt_tag code418=$c418_tag"
  cd "$BACKTESTTHIS_DIR"
  git fetch --quiet --tags origin
  git checkout --quiet --force --detach "refs/tags/$bt_tag"

  test -f .env || { log "missing $BACKTESTTHIS_DIR/.env"; return 1; }
  grep -Eq '^PROVIDER_SECRETS_KEY=[^[:space:]]+' .env || { log "PROVIDER_SECRETS_KEY is empty"; return 1; }
  ! grep -Eq '^PROVIDER_SECRETS_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=[[:space:]]*$' .env || { log "debug PROVIDER_SECRETS_KEY is not allowed"; return 1; }
  grep -Eq '^POSTGRES_PASSWORD=[^[:space:]]+' .env || { log "POSTGRES_PASSWORD is empty"; return 1; }

  export TAG="$bt_tag"
  export CODE418_TAG="$c418_tag"

  if ! docker compose pull --quiet; then
    log "image pull failed for backtestthis=$bt_tag code418=$c418_tag"
    return 1
  fi
  cleanup_legacy_code418
  if ! docker compose run --rm migrate; then
    log "migrate failed for backtestthis=$bt_tag"
    rollback_all "$prev_bt" "$prev_c418"
    notify_telegram "❌ Деплой backtestthis=${bt_tag} упал на миграции БД. Откат на ${prev_bt:-предыдущую версию}."
    return 1
  fi
  if ! docker compose up -d --remove-orphans; then
    log "compose up failed for backtestthis=$bt_tag code418=$c418_tag"
    rollback_all "$prev_bt" "$prev_c418"
    notify_telegram "❌ Деплой backtestthis=${bt_tag} упал на docker compose up. Откат на ${prev_bt:-предыдущую версию}."
    return 1
  fi
  if ! health_check "http://127.0.0.1:3000/api/AuthMe" 401 60; then
    log "backtestthis health check failed for $bt_tag"
    rollback_all "$prev_bt" "$prev_c418"
    notify_telegram "❌ Healthcheck backtestthis=${bt_tag} не прошёл. Откат на ${prev_bt:-предыдущую версию}."
    return 1
  fi
  if ! health_check "http://127.0.0.1:4180/api/state" 401 30; then
    log "code418 health check failed for $c418_tag"
    rollback_all "$prev_bt" "$prev_c418"
    notify_telegram "❌ Healthcheck code418=${c418_tag} не прошёл. Откат на ${prev_bt:-предыдущую версию}."
    return 1
  fi
  echo "$bt_tag" > "$STATE_DIR/backtestthis.tag"
  echo "$c418_tag" > "$STATE_DIR/code418.tag"
  log "deployed backtestthis=$bt_tag code418=$c418_tag"
  notify_telegram "✅ backtestthis развёрнут на проде: ${bt_tag} (code418: ${c418_tag}) · https://backtestthis.app/health"
}

sync_all() {
  local bt_latest c418_latest prev_bt prev_c418 bt_target c418_target
  bt_latest=$(latest_tag "$BT_REPO" || true)
  c418_latest=$(latest_tag "$C418_REPO" || true)
  prev_bt=$(cat "$STATE_DIR/backtestthis.tag" 2>/dev/null || true)
  prev_c418=$(cat "$STATE_DIR/code418.tag" 2>/dev/null || true)
  bt_target="${bt_latest:-$prev_bt}"
  c418_target="${c418_latest:-$prev_c418}"
  [ -n "$bt_target" ] || { log "no backtestthis release tags yet"; return 0; }
  [ -n "$c418_target" ] || c418_target="latest"

  if [ "$bt_target" = "$prev_bt" ] && [ "$c418_target" = "$prev_c418" ]; then
    return 0
  fi
  deploy_all "$bt_target" "$c418_target" "$prev_bt" "$prev_c418" || true
}

sync_all
