#!/bin/sh
# Накатывает миграции sql/backend/*.sql по возрастанию номера; уже применённые
# версии из schema_migrations пропускает, поэтому повторный запуск безопасен.
# После миграций применяет идемпотентные сиды из sql/seed/*.sql.
set -e

psql -v ON_ERROR_STOP=1 -q -c "CREATE SCHEMA IF NOT EXISTS backtestthis;
CREATE TABLE IF NOT EXISTS backtestthis.schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());"

for f in /sql/backend/*.sql; do
  v=$(basename "$f" .sql)
  if [ "$(psql -tAq -c "SELECT count(*) FROM backtestthis.schema_migrations WHERE version='$v'")" = "0" ]; then
    echo "applying $v"
    psql -v ON_ERROR_STOP=1 -q -f "$f"
  else
    echo "skip $v (already applied)"
  fi
done

if [ -d /sql/seed ]; then
  for f in /sql/seed/*.sql; do
    [ -e "$f" ] || continue
    echo "seeding $(basename "$f")"
    psql -v ON_ERROR_STOP=1 -q -f "$f"
  done
fi
