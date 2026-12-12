#!/usr/bin/env bash
# End-to-end proof of the scheduler slice against real PostgreSQL and Redis.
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

sql() { docker exec -i "$E2E_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA -c "$1"; }

BASE="http://localhost:$E2E_BACKEND_PORT"

ADMIN_TOKEN='sched-admin-session-token-0123456789abcdef'
TRADER_TOKEN='sched-trader-session-token-0123456789abcde'
JOBS_TOKEN='sched-jobs-service-token-0123456789abcd'
OTHER_TOKEN='sched-other-service-token-0123456789ab'

ADMIN_HASH=$(printf '%s' "$ADMIN_TOKEN" | sha256sum | cut -d' ' -f1)
TRADER_HASH=$(printf '%s' "$TRADER_TOKEN" | sha256sum | cut -d' ' -f1)
JOBS_HASH=$(printf '%s' "$JOBS_TOKEN" | sha256sum | cut -d' ' -f1)
OTHER_HASH=$(printf '%s' "$OTHER_TOKEN" | sha256sum | cut -d' ' -f1)

sql "INSERT INTO backtestthis.users (provider, provider_user_id, login, role, is_allowed) VALUES
	('github', 'sched-admin', 'sched-admin', 'admin', true),
	('github', 'sched-trader', 'sched-trader', 'trader', true)" >/dev/null
sql "INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '$ADMIN_HASH', now() + interval '1 day' FROM backtestthis.users WHERE login = 'sched-admin'" >/dev/null
sql "INSERT INTO backtestthis.sessions (user_id, token_hash, expires_at)
	SELECT id, '$TRADER_HASH', now() + interval '1 day' FROM backtestthis.users WHERE login = 'sched-trader'" >/dev/null
sql "INSERT INTO backtestthis.service_tokens (label, token_hash, scopes) VALUES
	('e2e-jobs', '$JOBS_HASH', '{jobs}'),
	('e2e-other', '$OTHER_HASH', '{users:read}')" >/dev/null

ADMIN=(-H "Cookie: bt_session=$ADMIN_TOKEN")
TRADER=(-H "Cookie: bt_session=$TRADER_TOKEN")
JOBS=(-H "Authorization: Bearer $JOBS_TOKEN")
OTHER=(-H "Authorization: Bearer $OTHER_TOKEN")

# 1. five system jobs seeded at startup
req GET "$BASE/api/FetchJobs" "${ADMIN[@]}"
expect_status "1 fetch jobs status" 200
SYSTEM_COUNT=$(sed 's/.*"system_jobs"://' "$BODY" | grep -o '"name":"quotes\.' | wc -l)
[ "$SYSTEM_COUNT" = "5" ] || fail "1 expected 5 system jobs, got $SYSTEM_COUNT"
for name in quotes.freshness.crypto quotes.freshness.moex quotes.freshness.moex-night quotes.backfill quotes.reconcile; do
  expect_body "1 system job $name" "\"name\":\"$name\""
done
pass "1 startup seeds five system jobs"

# 2. job type catalog
req GET "$BASE/api/FetchJobTypes" "${ADMIN[@]}"
expect_status "2 fetch job types status" 200
TYPES_COUNT=$(grep -o '"type":"quotes\.' "$BODY" | wc -l)
[ "$TYPES_COUNT" = "5" ] || fail "2 expected 5 job types, got $TYPES_COUNT"
expect_body "2 params schema object" '"params_schema":{"fields":[]}'
expect_body "2 crypto min interval" '"min_interval_seconds":60'
expect_body "2 backfill timeout" '"timeout_seconds":3600'
pass "2 GET /api/FetchJobTypes lists five types"

# 3. interval below the type minimum
req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"e2e-below-min","job_type":"quotes.freshness.crypto","schedule_kind":"interval","interval_seconds":10}'
expect_status "3 create below minimum" 422
expect_body "3 below minimum text" "Интервал запуска меньше минимального для типа quotes.freshness.crypto (60 с)"
pass "3 CreateJob interval below minimum -> 422"

# 4. valid interval job with computed next_run_at
req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"e2e-interval","description":"Ленивая проверка свежести","job_type":"quotes.freshness.crypto","schedule_kind":"interval","interval_seconds":120}'
expect_status "4 create interval job" 200
expect_body "4 description echoed" '"description":"Ленивая проверка свежести"'
expect_body "4 next_run_at present" '"next_run_at":"2'
JOB_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
UPDATED_AT=$(grep -o '"updated_at":"[^"]*"' "$BODY" | cut -d'"' -f4)
[ -n "$JOB_ID" ] || fail "4 create response carries no id"
pass "4 CreateJob interval -> 200 with next_run_at"

req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"e2e-long-desc","description":"'"$(printf 'ж%.0s' $(seq 201))"'","job_type":"quotes.freshness.crypto","schedule_kind":"interval","interval_seconds":60}'
expect_status "4b description over 200" 422
expect_body "4b description text" "Описание задания не может превышать 200 символов"
pass "4b CreateJob description over 200 -> 422"

# 5. jobs sorted by lower(name)
req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"zeta","job_type":"quotes.freshness.moex","schedule_kind":"interval","interval_seconds":60}'
expect_status "5 create zeta" 200
req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"Alpha","job_type":"quotes.freshness.moex-night","schedule_kind":"interval","interval_seconds":60}'
expect_status "5 create Alpha" 200
req GET "$BASE/api/FetchJobs" "${ADMIN[@]}"
expect_status "5 fetch jobs for order" 200
NAMES=$(sed 's/"system_jobs":.*//' "$BODY" | grep -o '"name":"[^"]*"' | sed 's/"name":"//;s/"$//' | head -3 | tr '\n' ' ')
[ "$NAMES" = "Alpha e2e-interval zeta " ] || fail "5 jobs not sorted by lower(name): $NAMES"
pass "5 FetchJobs sorts user jobs by lower(name)"

# 6. optimistic lock
req PUT "$BASE/api/UpdateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$JOB_ID\",\"updated_at\":\"2020-01-01T00:00:00Z\",\"name\":\"e2e-interval-2\"}"
expect_status "6 stale update" 409
expect_body "6 stale text" "Задание изменено другим запросом, обновите данные и повторите"
pass "6 UpdateJob with stale updated_at -> 409"

req PUT "$BASE/api/UpdateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$JOB_ID\",\"updated_at\":\"$UPDATED_AT\",\"name\":\"e2e-interval-2\"}"
expect_status "6b fresh update" 200
UPDATED_AT=$(grep -o '"updated_at":"[^"]*"' "$BODY" | cut -d'"' -f4)
pass "6b UpdateJob with current updated_at -> 200"

# 7. system job edit gate
req GET "$BASE/api/FetchJobs" "${ADMIN[@]}"
SYS_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | tail -1 | cut -d'"' -f4)
SYS_UPDATED=$(grep -o '"updated_at":"[^"]*"' "$BODY" | tail -1 | cut -d'"' -f4)
req PUT "$BASE/api/UpdateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$SYS_ID\",\"updated_at\":\"$SYS_UPDATED\",\"name\":\"renamed-system\"}"
expect_status "7 system edit without allow_system" 409
expect_body "7 system gate text" "Правка системного задания требует allow_system"
pass "7a system job edit without allow_system -> 409"

req PUT "$BASE/api/UpdateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$SYS_ID\",\"updated_at\":\"$SYS_UPDATED\",\"name\":\"renamed-system\",\"allow_system\":true}"
expect_status "7b system edit with allow_system" 200
pass "7b system job edit with allow_system -> 200"

# 8. manual run with overlap forbid
req POST "$BASE/api/RunJobNow" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$JOB_ID\"}"
expect_status "8 run now" 200
expect_body "8 run pending" '"status":"pending"'
expect_body "8 run job id" "\"id\":\"$JOB_ID\""
RUN_ID=$(grep -o '"run_id":"[0-9a-f-]*"' "$BODY" | cut -d'"' -f4)
[ -n "$RUN_ID" ] || fail "8 run response carries no run_id"
pass "8 RunJobNow -> 200 with top-level id, run_id, status"

req POST "$BASE/api/RunJobNow" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw "{\"id\":\"$JOB_ID\"}"
expect_status "8b overlap forbid" 409
expect_body "8b overlap text" "У задания уже есть незавершённый запуск"
pass "8b second RunJobNow on forbid -> 409"

# 9. overlap allow job runs twice
req POST "$BASE/api/CreateJob" "${ADMIN[@]}" -H "Content-Type: application/json" \
  --data-raw '{"name":"e2e-allow","job_type":"quotes.freshness.moex","schedule_kind":"interval","interval_seconds":60,"overlap_policy":"allow"}'
expect_status "9 create allow job" 200
ALLOW_ID=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | head -1 | cut -d'"' -f4)
req POST "$BASE/api/RunJobNow" "${ADMIN[@]}" -H "Content-Type: application/json" --data-raw "{\"id\":\"$ALLOW_ID\"}"
expect_status "9 first allow run" 200
req POST "$BASE/api/RunJobNow" "${ADMIN[@]}" -H "Content-Type: application/json" --data-raw "{\"id\":\"$ALLOW_ID\"}"
expect_status "9 second allow run" 200
pass "9 RunJobNow on overlap allow runs twice"

# 10. run history: total, pagination, filters
req GET "$BASE/api/FetchJobRuns?job_id=$ALLOW_ID" "${JOBS[@]}"
expect_status "10 runs by job" 200
expect_body "10 total" '"total":2'
expect_body "10 result empty object" '"result":{}'
req GET "$BASE/api/FetchJobRuns?job_id=$ALLOW_ID&limit=1" "${JOBS[@]}"
expect_status "10 first page" 200
PAGE1=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | cut -d'"' -f4)
[ "$(printf '%s\n' "$PAGE1" | wc -l)" = "1" ] || fail "10 limit=1 returned more than one run"
req GET "$BASE/api/FetchJobRuns?job_id=$ALLOW_ID&limit=1&offset=1" "${JOBS[@]}"
expect_status "10 second page" 200
PAGE2=$(grep -o '"id":"[0-9a-f-]*"' "$BODY" | cut -d'"' -f4)
[ "$PAGE1" != "$PAGE2" ] || fail "10 offset page returned the same run"
pass "10 FetchJobRuns paginates and reports total"

req GET "$BASE/api/FetchJobRuns?job_id=$ALLOW_ID&status=pending" "${JOBS[@]}"
expect_status "10b pending filter" 200
expect_body "10b pending total" '"total":2'
pass "10b FetchJobRuns filters by status"

# 11. delete cancels pending runs
req POST "$BASE/api/DeleteJob" "${ADMIN[@]}" -H "Content-Type: application/json" --data-raw "{\"id\":\"$ALLOW_ID\"}"
expect_status "11 delete" 204
req GET "$BASE/api/FetchJobs" "${ADMIN[@]}"
if grep -qF '"e2e-allow"' "$BODY"; then fail "11 deleted job still listed"; fi
req GET "$BASE/api/FetchJobRuns?job_id=$ALLOW_ID&status=cancelled" "${ADMIN[@]}"
expect_status "11 cancelled runs" 200
expect_body "11 cancelled total" '"total":2'
expect_body "11 finished_at set" '"finished_at":"2'
pass "11 DeleteJob -> 204, job gone, pending runs cancelled"

req POST "$BASE/api/DeleteJob" "${ADMIN[@]}" -H "Content-Type: application/json" --data-raw "{\"id\":\"$ALLOW_ID\"}"
expect_status "11b re-delete" 204
pass "11b DeleteJob again -> 204"

# 12. role matrix: trader cookie
req GET "$BASE/api/FetchJobs" "${TRADER[@]}"
expect_status "12 trader cookie" 403
expect_body "12 trader text" "Доступ запрещён"
pass "12 trader cookie on FetchJobs -> 403"

# 13. bearer with jobs scope
req GET "$BASE/api/FetchJobs" "${JOBS[@]}"
expect_status "13 jobs bearer" 200
pass "13 bearer with jobs scope -> 200"

# 14. bearer without jobs scope
req GET "$BASE/api/FetchJobs" "${OTHER[@]}"
expect_status "14 other bearer" 403
expect_body "14 other text" "Доступ запрещён"
pass "14 bearer without jobs scope -> 403"

# 15. anonymous
req GET "$BASE/api/FetchJobs"
expect_status "15 anonymous" 401
expect_header "15 WWW-Authenticate" "WWW-Authenticate: Bearer"
pass "15 anonymous FetchJobs -> 401"

echo "E2E OK: all scheduler checks passed"
