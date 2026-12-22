# AGENTS.md

## Деплой и релиз

- Релиз запускается только тегом формата `release-YYYYMMDD-HHMM-<short-sha>` (время в UTC, затем короткий SHA-1 коммита, например `release-20261221-0938-23f9f68`). Тег ставится на коммит из `main`. Время перед SHA нужно, чтобы `sort -V` в `deploy/release-sync.sh` всегда сортировал несколько релизов за один день строго хронологически.
- Обычные пуши в `main`, `pull_request` и ручной `workflow_dispatch` не запускают CI/CD и ничего не деплоят: доработки копятся в `main` до релиза.
- Команда релиза:

```bash
TAG="release-$(date -u +%Y%m%d-%H%M)-$(git rev-parse --short HEAD)"
git tag "$TAG"
git push origin "$TAG"
```

- Пуш релизного тега запускает оба workflow:
  - `.github/workflows/ci.yml` — `gofmt`, `go vet` и тесты `backend`, `streamer`, `maintenance`, `dashboard` и `runtime`;
  - `.github/workflows/deploy.yml` (`Build images`) — только собирает и пушит образы `backend`, `dashboard`, `streamer`, `maintenance`, `runtime` в GHCR с тегом релиза и `latest`; никакого SSH-деплоя из GitHub нет.
- Деплой на сервер делает systemd-таймер `backtestthis-release-sync.timer` (раз в минуту): сравнивает последние релизные теги `release-*` в GitHub у `backtestthis` и `code418`, тянет новые образы из GHCR, накатывает миграции и поднимает compose, проверяет healthcheck и откатывается на прошлый тег при ошибке. Скрипт и unit-файлы лежат в `deploy/release-sync.sh`, `deploy/backtestthis-release-sync.service`, `deploy/backtestthis-release-sync.timer`.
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

## Проверка доставки релиза на прод

При сборке по тегу `.github/workflows/deploy.yml` зашивает `APP_VERSION` (релизный тег), `APP_COMMIT` и `APP_BUILT_AT` в образы `backend`, `runtime` и `dashboard`. Проверить, какая версия реально крутится на проде, можно без SSH и без авторизации:

1. **Backend + Runtime** (`Cache-Control: no-store`):
   ```bash
   curl -s https://backtestthis.app/health
   ```
   Ответ содержит `version`, `commit`, `built_at`, `started_at` бэкенда и вложенный объект `runtime` с `status`, `version`, `commit`, `built_at`, `started_at` расчётного runtime. Релиз доехал полностью, когда и `version`, и `runtime.version` совпадают с запушенным тегом `release-...`.

2. **Dashboard (фронтенд)** (`Cache-Control: no-store`):
   ```bash
   curl -s https://backtestthis.app/version.json
   ```
   Возвращает `{"version":"release-...","commit":"...","built_at":"..."}`. В самом интерфейсе текущая версия деликатно выведена прямо в шапке рядом с логотипом (а также в меню в правом верхнем углу → строка статуса API; при наведении — `UI`, `API` и `Runtime`); если вкладка открыта на старом релизе, метка подсвечивается и по клику обновляет UI.

3. **Уведомления о деплое в Telegram**:
   `deploy/release-sync.sh` отправляет сообщение в Telegram при успешном деплое и при ошибке/откате, если в `/opt/backtestthis/.env` заданы `TELEGRAM_BOT_TOKEN` и `DEPLOY_TELEGRAM_CHAT_ID`.

4. **Статус сборки образов в GitHub Actions** (если на проде ещё старый тег):
   ```bash
   curl -s 'https://api.github.com/repos/zakharovellia/backtestthis/actions/runs?per_page=5'
   ```
   После `conclusion: "success"` у `Build images` таймер `backtestthis-release-sync.timer` подтягивает новый тег на сервер в течение ~1–2 минут.
