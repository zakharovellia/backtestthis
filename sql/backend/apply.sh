#!/bin/sh
# Накатывает миграции sql/backend/*.sql по возрастанию номера; уже применённые
# версии из schema_migrations пропускает, поэтому повторный запуск безопасен.
# 001_init создаёт схему и стартовые данные, дальнейшие номера догоняют её до
# текущей схемы: правки уже применённого файла живая база не получит никогда,
# поэтому любое изменение схемы оформляется новым номером, а не правкой старого.
set -e

psql -v ON_ERROR_STOP=1 -q -c "CREATE SCHEMA IF NOT EXISTS backtestthis;
CREATE TABLE IF NOT EXISTS backtestthis.schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());"

for f in /sql/*.sql; do
  v=$(basename "$f" .sql)
  if [ "$(psql -tAq -c "SELECT count(*) FROM backtestthis.schema_migrations WHERE version='$v'")" = "0" ]; then
    echo "applying $v"
    psql -v ON_ERROR_STOP=1 -q -f "$f"
  else
    echo "skip $v (already applied)"
  fi
done
