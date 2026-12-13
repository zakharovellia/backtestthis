#!/usr/bin/env bash
# End-to-end proof of the live module against real PostgreSQL, Redis, and
# the provider stub: the SSE stream, the watch hash, the quota, the
# showcase, the journal, and the strategy controls.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/e2e.sh"

STUB_CONTAINER="bt-e2e-providerstub"
STUB_PORT=8083
SECRET='live-e2e-finam-secret'

# Every SSE request is bounded, and every background curl is killed and
# waited before the script moves on.
CURL_PIDS=()
spawn_stream() { # spawn_stream <out> <max-time> [curl args...] <url>
  local out=$1 max_time=$2
  shift 2
  curl -sN --connect-timeout 5 --max-time "$max_time" -o "$out" "$@" &
  CURL_PIDS+=("$!")
}
kill_streams() {
  local pid
  for pid in ${CURL_PIDS[@]+"${CURL_PIDS[@]}"}; do
    kill "$pid" 2>/dev/null || true
  done
  for pid in ${CURL_PIDS[@]+"${CURL_PIDS[@]}"}; do
    wait "$pid" 2>/dev/null || true
  done
  CURL_PIDS=()
}

trap 'kill_streams; e2e_cleanup "$STUB_CONTAINER"' EXIT

e2e_start_db
e2e_apply_migrations
e2e_build

docker rm -f "$STUB_CONTAINER" >/dev/null 2>&1 || true
timeout 120 docker run -d --name "$STUB_CONTAINER" --network host -v "$E2E_BIN_DIR":/app:ro \
  -e STUB_ADDR=":$STUB_PORT" \
  -e STUB_FINAM_TOKEN="$SECRET" \
  alpine:3.20 /app/providerstub >/dev/null

e2e_run_backend \
  -e HTTP_ADDR=":$E2E_BACKEND_PORT" \
  -e DATABASE_URL="postgres://postgres:pass@localhost:$E2E_PG_PORT/postgres" \
  -e REDIS_URL="redis://localhost:$E2E_REDIS_PORT/0" \
  -e PROVIDER_SECRETS_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" \
  -e LIVE_WATCH_REFRESH_SECONDS="2"

sqlq() { timeout 20 docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA "$@"; }
redis() { timeout 10 docker exec "$E2E_REDIS_CONTAINER" redis-cli "$@"; }

BASE="http://localhost:$E2E_BACKEND_PORT"
STUB="http://localhost:$STUB_PORT"

ADMIN_TOKEN='live-admin-token-0123456789'
TRADER_TOKEN='live-trader-token-012345678'
TRADER2_TOKEN='live-trader2-session-token-0123'
RESEARCHER_TOKEN='live-researcher-token-0123'
BEARER_TOKEN='live-bearer-token-012345678'
ADMIN_HASH=$(printf '%s' "$ADMIN_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER_HASH=$(printf '%s' "$TRADER_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER2_HASH=$(printf '%s' "$TRADER2_TOKEN" | sha256sum | cut -d' ' -f1)
RESEARCHER_HASH=$(printf '%s' "$RESEARCHER_TOKEN" | sha256sum | cut -d' ' -f1)
BEARER_HASH=$(printf '%s' "$BEARER_TOKEN" | sha256sum | cut -d' ' -f1)

sqlq <<SQL
INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed)
	VALUES ('github', 'live-admin-gh', 'live-admin', 'admin', true),
	('github', 'live-trader-gh', 'live-trader', 'trader', true),
	('github', 'live-researcher-gh', 'live-researcher', 'researcher', true);
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${ADMIN_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'live-admin';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'live-trader';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${TRADER2_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'live-trader';
INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${RESEARCHER_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'live-researcher';
INSERT INTO backtestthis.service_tokens (label, token_hash, scopes)
	VALUES ('live-svc', '${BEARER_HASH}', '{live}');
INSERT INTO backtestthis.provider_endpoints (provider_code, channel, protocol, url) VALUES
	('finam', 'trading', 'http', '$STUB')
ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE SET url = EXCLUDED.url, protocol = EXCLUDED.protocol;
SQL

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
TRADER=(-H "Cookie: bt_session=$TRADER_TOKEN")
RESEARCHER=(-H "Cookie: bt_session=$RESEARCHER_TOKEN")
BEARER=(-H "Authorization: Bearer $BEARER_TOKEN")
CT=(-H 'Content-Type: application/json')

# seed the catalog, the trader's live tables, and the hot snapshots
sqlq <<'SQL'
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
	('MOEX', 'Europe/Moscow', false),
	('SPB', 'Europe/Moscow', false)
ON CONFLICT (code) DO UPDATE SET timezone = EXCLUDED.timezone, is_24_7 = EXCLUDED.is_24_7;
INSERT INTO backtestthis.symbols (exchange_code, symbol, type, country, is_active) VALUES
	('MOEX', 'SBER', 'stock', 'RU', true),
	('MOEX', 'GAZP', 'stock', 'RU', true),
	('MOEX', 'OLD', 'stock', 'RU', false),
	('SPB', 'DUP', 'stock', 'RU', true),
	('MOEX', 'DUP', 'stock', 'RU', true);
SQL

STRATEGY_ID=$(sqlq -c "INSERT INTO backtestthis.strategy_runtime (user_id, name, status, instruments)
	SELECT id, 'Breakout', 'running', '[{\"symbol\":\"SBER\",\"timeframe\":null}]'
	FROM backtestthis.users WHERE login = 'live-trader' RETURNING id")
STRANGER_ID=$(sqlq -c "INSERT INTO backtestthis.strategy_runtime (user_id, name, status)
	SELECT id, 'Stranger', 'running' FROM backtestthis.users WHERE login = 'live-researcher' RETURNING id")

sqlq -c "INSERT INTO backtestthis.strategy_pnl_points (strategy_id, at, pnl_pct)
	SELECT '$STRATEGY_ID'::uuid, now() - (i * interval '1 minute'), i * 0.5
	FROM generate_series(1, 3) AS i" >/dev/null

sqlq -c "INSERT INTO backtestthis.positions (status, symbol, strategy_id, strategy_name, side, qty, entry_price, current_price, pnl, stop_loss, opened_at, requires_manual)
	VALUES ('open', 'SBER', '$STRATEGY_ID'::uuid, 'Breakout', 'long', 10, 100, 101, 10, 90, now() - interval '1 hour', false)" >/dev/null

sqlq -c "INSERT INTO backtestthis.execution_journal (kind, strategy_id, symbol, message, created_at) VALUES
	('event', '$STRATEGY_ID'::uuid, 'SBER', 'старт', now() - interval '3 hour'),
	('order', '$STRATEGY_ID'::uuid, 'SBER', 'заявка', now() - interval '2 hour'),
	('closed', '$STRATEGY_ID'::uuid, 'SBER', 'закрытие', now() - interval '1 hour')" >/dev/null

# a finam connection and account so the showcase builds the summary
req POST "$BASE/api/SaveProviderConnection" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"provider\":\"finam\",\"label\":\"Мой Finam\",\"is_service\":false,\"settings\":{},\"secrets\":{\"token\":\"$SECRET\"}}"
expect_status "seed finam connection" 200
FINAM_CONN=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/CreateProviderAccount" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"connection_id\":\"$FINAM_CONN\",\"external_account_id\":\"FIN-1\",\"label\":\"Основной\",\"currency\":\"RUB\"}"
expect_status "seed finam account" 200
pass 'seeded users, sessions, strategies, pnl points, positions, journal, and account'

T0=$(date -u +%s)
BAR_DATETIME=$(date -u -d @$((T0 - 60)) +%Y-%m-%dT%H:%M:00Z)
UPDATED_AT=$(date -u -d @$T0 +%Y-%m-%dT%H:%M:%SZ)
SNAPSHOT="{\"bar\":{\"datetime\":\"$BAR_DATETIME\",\"open\":250,\"high\":260,\"low\":245,\"close\":258,\"volume\":1234},\"updated_at\":\"$UPDATED_AT\",\"closed\":true}"
redis SET live:open:SBER "$SNAPSHOT" >/dev/null

# 1. the stream carries the seeded snapshot with a data line per frame
STREAM_OUT="$E2E_TMP/stream"
spawn_stream "$STREAM_OUT" 60 -H "Cookie: bt_session=$TRADER_TOKEN" \
  "$BASE/api/LiveStream?symbols=SBER"
sleep 5
if [ ! -s "$STREAM_OUT" ]; then
  fail "1 stream produced no bytes"
fi
BAR_JSON=$(printf '{"symbol":"SBER","interval":"1min","bar":{"datetime":"%s","open":250,"high":260,"low":245,"close":258,"volume":1234},"updated_at":"%s","closed":true}' "$BAR_DATETIME" "$UPDATED_AT")
grep -qF "event: bar" "$STREAM_OUT" || fail "1 no bar frame streamed"
grep -qF "data: $BAR_JSON" "$STREAM_OUT" || fail "1 bar JSON mismatch: $(head -20 "$STREAM_OUT")"
pass "1 LiveStream frames the seeded snapshot exactly"

# 2. every frame carries a data line and the frame set includes a heartbeat
sleep 12
FRAMES=$(grep -c '^event: ' "$STREAM_OUT")
DATALESS=$(awk 'BEGIN{RS=""; } !/data: /{n++} END{print n+0}' "$STREAM_OUT")
[ "$DATALESS" = "0" ] || fail "2 $DATALESS frames carry no data line"
grep -qF 'event: heartbeat' "$STREAM_OUT" || fail "2 no heartbeat frame"
grep -qF 'data: {}' "$STREAM_OUT" || fail "2 heartbeat carries no empty object"
pass "2 all $FRAMES frames carry a data line, with a heartbeat in the set"

# 3. streamer:watch got the symbol entry through the refresh interval
WATCH_VAL=$(redis HGET streamer:watch SBER)
[ -n "$WATCH_VAL" ] || fail "3 streamer:watch has no SBER entry"
NOW=$(date -u +%s)
AGE=$((NOW - WATCH_VAL))
[ "$AGE" -lt 6 ] || fail "3 SBER watch mark is $AGE s old"
pass "3 streamer:watch holds a fresh SBER mark"
kill_streams
sleep 2

# 4. a revoked session mid-stream yields unauthorized and closes the stream
REVOKED_OUT="$E2E_TMP/revoked"
spawn_stream "$REVOKED_OUT" 40 -H "Cookie: bt_session=$TRADER2_TOKEN" \
  "$BASE/api/LiveStream?symbols=GAZP"
sleep 4
sqlq -c "UPDATE backtestthis.sessions SET revoked_at = now()
	WHERE token_hash = '${TRADER2_HASH}'" >/dev/null
sleep 6
kill_streams
grep -qF 'event: unauthorized' "$REVOKED_OUT" || fail "4 no unauthorized frame"
LAST_EVENT=$(grep '^event: ' "$REVOKED_OUT" | tail -1 | sed 's/^event: //')
[ "$LAST_EVENT" = "unauthorized" ] || fail "4 unauthorized must be the last event, got $LAST_EVENT"
pass "4 revoked session mid-stream yields unauthorized and the stream closes"

# 5. quota: six concurrent streams answer 429 with Retry-After on the sixth
for i in 1 2 3 4 5; do
  spawn_stream /dev/null 30 -H "Cookie: bt_session=$TRADER_TOKEN" \
    "$BASE/api/LiveStream?symbols=SBER,GAZP"
done
sleep 2
ADMIN_HEADERS="$E2E_TMP/admin-probe-headers"
curl -s -o /dev/null -D "$ADMIN_HEADERS" --connect-timeout 5 --max-time 5 \
  -H "Cookie: bt_session=$ADMIN_TOKEN" "$BASE/api/LiveStream?symbols=SBER" || true
CODE=$(head -1 "$ADMIN_HEADERS" | awk '{print $2}')
TRADER6=$(curl -s -o "$E2E_TMP/q6" -D "$HEADERS" --connect-timeout 5 --max-time 5 \
  -w '%{http_code}' -H "Cookie: bt_session=$TRADER_TOKEN" "$BASE/api/LiveStream?symbols=SBER" || true)
[ -n "$TRADER6" ] || TRADER6=$(head -1 "$HEADERS" | awk '{print $2}')
if [ "$TRADER6" != "429" ]; then fail "5 sixth trader stream $TRADER6, want 429"; fi
grep -qi 'retry-after: 5' "$HEADERS" || fail "5 no Retry-After: 5 header"
kill_streams
if [ "$CODE" != "200" ]; then fail "5 admin stream $CODE, want 200 (quota is per user)"; fi
pass "5 six concurrent streams: the sixth answers 429 with Retry-After: 5"
sleep 3

# 6. a researcher gets the stream but 403 on FetchLiveState
RESEARCHER_OUT="$E2E_TMP/researcher"
curl -sN --connect-timeout 5 --max-time 8 -o "$RESEARCHER_OUT" \
  -H "Cookie: bt_session=$RESEARCHER_TOKEN" \
  "$BASE/api/LiveStream?symbols=SBER" || true
grep -qF 'event: bar' "$RESEARCHER_OUT" || fail "6 researcher stream carries no bar"
req GET "$BASE/api/FetchLiveState" "${RESEARCHER[@]}"
expect_status "6 researcher state" 403
pass "6 researcher streams quotes but the showcase answers 403"

# 7. showcase: account summary, strategies, positions, journal
req GET "$BASE/api/FetchLiveState" "${TRADER[@]}"
expect_status "7 trader state" 200
expect_body "7 account card" '"account_id"'
expect_body "7 finam summary" '"provider":"finam"'
expect_body "7 strategy card" '"name":"Breakout"'
expect_body "7 strategy status" '"status":"running"'
expect_body "7 instruments" '"instruments":[{"symbol":"SBER","timeframe":null}]'
expect_body "7 pnl history" '"pnl_pct":1.5'
expect_body "7 position" '"strategy_name":"Breakout"'
expect_body "7 position side" '"side":"long"'
if grep -qF 'Stranger' "$BODY"; then fail "7 foreign strategy leaked"; fi
pass "7 FetchLiveState renders account, strategies, pnl history, and positions"

# 8. journal filters and total
req GET "$BASE/api/FetchLiveJournal?kind=order" "${TRADER[@]}"
expect_status "8 journal order filter" 200
expect_body "8 order entry" '"message":"заявка"'
TOTAL=$(grep -o '"total":[0-9]*' "$BODY" | cut -d: -f2)
[ "$TOTAL" = "1" ] || fail "8 order total $TOTAL"
req GET "$BASE/api/FetchLiveJournal" "${TRADER[@]}"
expect_status "8 journal unfiltered" 200
TOTAL=$(grep -o '"total":[0-9]*' "$BODY" | cut -d: -f2)
[ "$TOTAL" = "3" ] || fail "8 total $TOTAL"
req GET "$BASE/api/FetchLiveJournal?kind=bogus" "${TRADER[@]}"
expect_status "8 bad kind" 422
pass "8 FetchLiveJournal filters by kind and reports the total"

# 9. controls mutate and return the card
req POST "$BASE/api/PauseLiveStrategy" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\"}"
expect_status "9 pause" 200
expect_body "9 paused status" '"status":"paused"'
req POST "$BASE/api/ResumeLiveStrategy" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\"}"
expect_status "9 resume" 200
expect_body "9 running status" '"status":"running"'
HEARTBEAT_BEFORE=$(sqlq -c "SELECT heartbeat_at IS NULL FROM backtestthis.strategy_runtime WHERE id = '$STRATEGY_ID'")
req POST "$BASE/api/RestartLiveStrategy" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\"}"
expect_status "9 restart" 200
expect_body "9 running after restart" '"status":"running"'
HEARTBEAT_AFTER=$(sqlq -c "SELECT heartbeat_at IS NOT NULL FROM backtestthis.strategy_runtime WHERE id = '$STRATEGY_ID'")
[ "$HEARTBEAT_BEFORE" = "t" ] || fail "9 heartbeat was seeded null"
[ "$HEARTBEAT_AFTER" = "t" ] || fail "9 restart cleared the heartbeat"
pass "9 Pause, Resume, and Restart mutate the row and answer the card"

# 10. SetLiveStrategyInstruments validates activity
req POST "$BASE/api/SetLiveStrategyInstruments" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\",\"instruments\":[{\"symbol\":\"GAZP\",\"exchange\":\"moex\"}]}"
expect_status "10 canonical set" 200
expect_body "10 instrument stored" '"instruments":[{"symbol":"GAZP","timeframe":null}]'
req POST "$BASE/api/SetLiveStrategyInstruments" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\",\"instruments\":[{\"symbol\":\"OLD\"}]}"
expect_status "10 inactive symbol" 422
req POST "$BASE/api/SetLiveStrategyInstruments" "${TRADER[@]}" "${CT[@]}" \
  -d "{\"strategy_id\":\"$STRATEGY_ID\",\"instruments\":[{\"symbol\":\"DUP\"}]}"
expect_status "10 ambiguous symbol" 422
pass "10 SetLiveStrategyInstruments validates activity and ambiguity"

# 11. bearer and anonymous fail everywhere on live
req GET "$BASE/api/LiveStream?symbols=SBER" "${BEARER[@]}" --max-time 5
expect_status "11 bearer stream" 403
req GET "$BASE/api/FetchLiveState" "${BEARER[@]}"
expect_status "11 bearer state" 403
req GET "$BASE/api/FetchLiveState"
expect_status "11 anonymous state" 401
expect_header "11 WWW-Authenticate" "WWW-Authenticate: Bearer"
pass "11 bearer answers 403 and anonymous 401 on the live routes"

echo "E2E OK: all live checks passed"
