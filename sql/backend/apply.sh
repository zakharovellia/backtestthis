#!/bin/sh
# Накатывает миграции sql/backend/*.sql. Единственная миграция 001_init
# идемпотентна: она доводит и свежую, и уже инициализированную базу до одной
# схемы, поэтому применяется при каждом запуске migrate.
set -e

PGOPTIONS="${PGOPTIONS:+$PGOPTIONS }-c client_min_messages=warning"
export PGOPTIONS

for f in /sql/*.sql; do
  echo "applying $(basename "$f" .sql)"
  psql -v ON_ERROR_STOP=1 -q -f "$f"
done
