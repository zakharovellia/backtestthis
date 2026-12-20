# AGENTS.md

## Деплой и релиз

- Релиз запускается только тегом, в имени которого есть `release`, например `release-20261220`. Тег ставится на коммит из `main`.
- Обычные пуши в `main`, `pull_request` и ручной `workflow_dispatch` не запускают CI/CD и ничего не деплоят: доработки копятся в `main` до релиза.
- Команда релиза:

```bash
git tag release-20261220
git push origin release-20261220
```

- Пуш релизного тега запускает оба workflow:
  - `.github/workflows/ci.yml` — `gofmt`, `go vet` и тесты `backend`, `streamer`, `maintenance`, плюс сборка и тесты `dashboard`;
  - `.github/workflows/deploy.yml` (`Build and deploy`) — собирает образы `backend`, `dashboard`, `streamer`, `maintenance` в GHCR с тегом `YYYYMMDD-<sha7>` и `latest`, затем по SSH заходит на сервер под `deploy`, в `/opt/backtestthis` сбрасывает репозиторий на коммит тега, проверяет `.env`, тянет образы (`docker compose pull`) и поднимает стек (`docker compose up -d --remove-orphans`), после чего ждёт `401` от `http://127.0.0.1:3000/api/AuthMe`.
- GitHub-секреты деплоя: `DEPLOY_HOST`, `DEPLOY_USER`, `DEPLOY_SSH_KEY`. Приложение развёрнуто в `/opt/backtestthis`, домен `backtestthis.app` смотрит через nginx на `127.0.0.1:3000`. Секреты приложения лежат только в `/opt/backtestthis/.env`.
- `compose.yaml` всегда тянет образы из GHCR; локальный `docker compose up -d` использует тег `latest`, сборки из исходников в compose нет.
- Миграции: сервис `migrate` в compose накатывает `sql/backend/*.sql` через `apply.sh` при подъёме стека.
- Откат: запустить `Build and deploy` заново на старом релизном теге (Re-run) или на сервере:

```bash
cd /opt/backtestthis
TAG=<прежний тег> docker compose up -d --remove-orphans
```

- Поскольку CI идёт только на релизном теге, локальные проверки обязательны до пуша в `main`: `gofmt`, `go vet` и `go test ./...` в затронутых Go-модулях, `bash backend/scripts/test-pg.sh` при изменениях БД или загрузчиков, `npm run build` и `npm test` в `dashboard/`.
- Подробности: `deploy/README.md`; контракт фоновых заданий: `backend/docs/maintenance-contract.md`.
