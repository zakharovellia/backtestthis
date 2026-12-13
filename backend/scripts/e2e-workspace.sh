#!/usr/bin/env bash
# End-to-end proof of the templates and notes (workspace) module against
# real PostgreSQL and Redis.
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

BASE="http://localhost:$E2E_BACKEND_PORT"

TOKEN_A='workspace-trader-a-token-012345678'
TOKEN_B='workspace-trader-b-token-012345678'
SVC_TOKEN='workspace-service-token-0123456789ab'
A_HASH=$(printf '%s' "$TOKEN_A" | sha256sum | cut -d' ' -f1)
B_HASH=$(printf '%s' "$TOKEN_B" | sha256sum | cut -d' ' -f1)
SVC_HASH=$(printf '%s' "$SVC_TOKEN" | sha256sum | cut -d' ' -f1)

sqlq <<'SQL'
INSERT INTO backtestthis.exchanges (code, timezone, is_24_7) VALUES
	('MOEX', 'Europe/Moscow', false),
	('SPB', 'Europe/Moscow', false)
ON CONFLICT (code) DO UPDATE SET timezone = EXCLUDED.timezone, is_24_7 = EXCLUDED.is_24_7;
INSERT INTO backtestthis.symbols (exchange_code, symbol, type, country, is_active) VALUES
	('MOEX', 'SBER', 'stock', 'RU', true),
	('MOEX', 'GAZP', 'stock', 'RU', true),
	('SPB', 'SBER', 'stock', 'RU', true),
	('MOEX', 'OLD', 'stock', 'RU', false);
INSERT INTO backtestthis.instrument_templates (user_id, name, instruments, is_system)
	VALUES (NULL, 'Системный', '[{"symbol":"SBER","exchange":"MOEX"}]', true);
SQL

sqlq -c "INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed)
	VALUES ('github', 'trader-a-gh', 'trader-a', 'trader', true),
	('github', 'trader-b-gh', 'trader-b', 'trader', true)" >/dev/null
sqlq -c "INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${A_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'trader-a'" >/dev/null
sqlq -c "INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '${B_HASH}', now() + interval '1 day' FROM backtestthis.users WHERE login = 'trader-b'" >/dev/null
sqlq -c "INSERT INTO backtestthis.service_tokens (label, token_hash, scopes)
	VALUES ('e2e-workspace', '${SVC_HASH}', '{workspace}')" >/dev/null

A=(-H "Cookie: bt_session=$TOKEN_A")
B=(-H "Cookie: bt_session=$TOKEN_B")
SVC=(-H "Authorization: Bearer $SVC_TOKEN")
CT=(-H 'Content-Type: application/json')

req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d '{"name":"A Breakout","instruments":[{"symbol":"SBER","exchange":"moex"},{"symbol":"SBER","exchange":"MOEX"},{"symbol":"GAZP"}]}'
expect_status "1 create template" 200
COUNT=$(grep -o '"exchange":"' "$BODY" | wc -l)
[ "$COUNT" = "2" ] || fail "1 expected 2 instruments, got $COUNT"
EXCHANGES=$(grep -o '"exchange":"[^"]*"' "$BODY" | cut -d'"' -f4 | sort -u)
[ "$EXCHANGES" = "MOEX" ] || fail "1 non-canonical exchanges: $EXCHANGES"
pass "1 CreateInstrumentTemplate canonicalizes moex to MOEX and dedups to 2 instruments"

req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d '{"name":"A Breakout","instruments":[{"symbol":"GAZP"}]}'
expect_status "2 duplicate name" 409
pass "2 a repeated template name answers 409"

NAME61=$(printf 'a%.0s' {1..61})
req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d "{\"name\":\"${NAME61}\",\"instruments\":[{\"symbol\":\"GAZP\"}]}"
expect_status "3 long name" 422
pass "3 a 61-rune template name answers 422"

INSTR51=$(printf '{"symbol":"SBER","exchange":"MOEX"},%.0s' $(seq 1 51))
req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d "{\"name\":\"Wide\",\"instruments\":[${INSTR51%,}]}"
expect_status "4 over instrument cap" 422
pass "4 51 duplicate instruments answer 422 before resolution"

req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d '{"name":"Nope","instruments":[{"symbol":"NOPE"}]}'
expect_status "5 unknown symbol" 422
expect_body "5 unknown text" "Символ NOPE не найден в каталоге"
pass "5 unknown instrument symbol answers 422"

req POST "$BASE/api/CreateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d '{"name":"Ambiguous","instruments":[{"symbol":"SBER"}]}'
expect_status "6 ambiguous symbol" 422
expect_body "6 ambiguity text" "Символ есть на нескольких биржах"
expect_body "6 moex listed" "MOEX"
expect_body "6 spb listed" "SPB"
pass "6 ambiguous symbol answers 422 naming MOEX and SPB"

req GET "$BASE/api/FetchInstrumentTemplates" "${A[@]}"
expect_status "7 fetch templates" 200
FIRST_NAME=$(grep -o '"name":"[^"]*"' "$BODY" | head -1)
[ "$FIRST_NAME" = '"name":"Системный"' ] || fail "7 first template name: $FIRST_NAME"
expect_body "7 own template present" '"A Breakout"'
pass "7 FetchInstrumentTemplates lists the system template first"

req POST "$BASE/api/CreateInstrumentTemplate" "${B[@]}" "${CT[@]}" \
  -d '{"name":"B Only","instruments":[{"symbol":"GAZP"}]}'
expect_status "8 trader-b creates" 200
req GET "$BASE/api/FetchInstrumentTemplates" "${A[@]}"
expect_status "8 trader-a fetch" 200
if grep -qF 'B Only' "$BODY"; then fail "8 trader-b template leaked"; fi
pass "8 a foreign template never appears in another user's fetch"

SYS_ID=$(sqlq -c "SELECT id FROM backtestthis.instrument_templates WHERE is_system")
req PUT "$BASE/api/UpdateInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${SYS_ID}\",\"name\":\"Hijacked\"}"
expect_status "9 system update" 409
req POST "$BASE/api/DeleteInstrumentTemplate" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${SYS_ID}\"}"
expect_status "9 system delete" 409
pass "9 the system template answers 409 to update and delete"

req POST "$BASE/api/CreateSessionNote" "${A[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-05-01","symbol":"SBER","note_text":"Breakout holds","tags":["Тренд"],"rating":5,"author":"mallory"}'
expect_status "10 create note" 200
expect_body "10 author is the actor" '"author":"trader-a"'
if grep -qF 'mallory' "$BODY"; then fail "10 posted author leaked"; fi
NOTE_A=$(grep -o '"id":"[^"]*"' "$BODY" | head -1 | cut -d'"' -f4)
pass "10 CreateSessionNote stores the actor as author and ignores the posted author"

req POST "$BASE/api/CreateSessionNote" "${A[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-05-01","note_text":""}'
expect_status "11 empty text" 422
req POST "$BASE/api/CreateSessionNote" "${A[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-05-01","note_text":"   "}'
expect_status "11 blank text" 422
pass "11 empty and blank note text answer 422"

req POST "$BASE/api/CreateSessionNote" "${A[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-05-01","note_text":"overrated","rating":6}'
expect_status "12 rating 6" 422
pass "12 a rating of 6 answers 422"

req POST "$BASE/api/CreateSessionNote" "${A[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-04-30","note_text":"older"}'
expect_status "13 second note" 200
req POST "$BASE/api/CreateSessionNote" "${B[@]}" "${CT[@]}" \
  -d '{"note_date":"2026-05-02","symbol":"GAZP","note_text":"from b","tags":["Тренд"]}'
expect_status "13 trader-b note" 200

req GET "$BASE/api/FetchSessionNotes?date_from=2026-04-30&date_to=2026-05-01" "${A[@]}"
expect_status "13 date range" 200
COUNT=$(grep -o '"note_text":"' "$BODY" | wc -l)
[ "$COUNT" = "2" ] || fail "13 date range returned $COUNT notes"
expect_body "13 range has older" '"older"'
if grep -qF 'from b' "$BODY"; then fail "13 date range leaked trader-b note"; fi

req GET "$BASE/api/FetchSessionNotes?symbol=SBER" "${A[@]}"
expect_status "13 symbol filter" 200
COUNT=$(grep -o '"note_text":"' "$BODY" | wc -l)
[ "$COUNT" = "1" ] || fail "13 symbol filter returned $COUNT notes"

req GET "$BASE/api/FetchSessionNotes?author=trader-a" "${A[@]}"
expect_status "13 author filter" 200
COUNT=$(grep -o '"note_text":"' "$BODY" | wc -l)
[ "$COUNT" = "2" ] || fail "13 author filter returned $COUNT notes"

req GET "$BASE/api/FetchSessionNotes?tag=%D0%A2%D1%80%D0%B5%D0%BD%D0%B4" "${A[@]}"
expect_status "13 tag filter" 200
COUNT=$(grep -o '"note_text":"' "$BODY" | wc -l)
[ "$COUNT" = "2" ] || fail "13 tag filter returned $COUNT notes"
pass "13 FetchSessionNotes filters by date range, symbol, author, and tag"

req PUT "$BASE/api/UpdateSessionNote" "${B[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\",\"note_text\":\"hijacked\"}"
expect_status "14 foreign update" 403
pass "14 a non-author session answers 403 on UpdateSessionNote"

req PUT "$BASE/api/UpdateSessionNote" "${SVC[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\",\"note_text\":\"edited by service\"}"
expect_status "15 service update" 200
expect_body "15 service edit stored" '"note_text":"edited by service"'
pass "15 a service token edits the note"

req POST "$BASE/api/CreateInstrumentTemplate" "${SVC[@]}" "${CT[@]}" \
  -d '{"name":"Svc","instruments":[{"symbol":"GAZP"}]}'
expect_status "16 service create" 403
pass "16 template creation answers 403 to a service token"

req PUT "$BASE/api/UpdateSessionNote" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\",\"rating\":null}"
expect_status "17 rating null" 200
expect_body "17 rating cleared" '"rating":null'
req PUT "$BASE/api/UpdateSessionNote" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\",\"rating\":5}"
expect_status "17 rating 5" 200
expect_body "17 rating set" '"rating":5'
req PUT "$BASE/api/UpdateSessionNote" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\",\"rating\":0}"
expect_status "17 rating 0" 200
expect_body "17 rating zero clears" '"rating":null'
pass "17 rating null and 0 clear it, 5 sets it"

req POST "$BASE/api/DeleteSessionNote" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\"}"
expect_status "18 delete note" 204
req POST "$BASE/api/DeleteSessionNote" "${A[@]}" "${CT[@]}" \
  -d "{\"id\":\"${NOTE_A}\"}"
expect_status "18 delete again" 204
pass "18 DeleteSessionNote is idempotent, 204 twice"

req GET "$BASE/api/FetchSessionNotes"
expect_status "19 anonymous fetch" 401
expect_header "19 WWW-Authenticate" "WWW-Authenticate: Bearer"
pass "19 anonymous FetchSessionNotes answers 401 with WWW-Authenticate: Bearer"

echo "E2E OK: all workspace checks passed"
