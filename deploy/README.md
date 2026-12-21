# Деплой

GitHub Actions только собирает и публикует образы в GHCR по релизному тегу (`ci.yml`
и `deploy.yml` с job `build`). Деплой выполняет сам сервер: systemd-таймер
`backtestthis-release-sync.timer` раз в минуту проверяет последние релизные теги
`release-*` у `backtestthis` и `code418`, скачивает новые образы из GHCR, накатывает
миграции, поднимает стек, ждёт healthcheck и откатывается на прошлый тег при ошибке.
Скрипт и unit-файлы лежат в `deploy/release-sync.sh`, `deploy/backtestthis-release-sync.service`,
`deploy/backtestthis-release-sync.timer`. Сервис `migrate` внутри compose
накатывает единственную идемпотентную миграцию `sql/backend/001_init.sql` при
каждом запуске: она создаёт полную схему и стартовые данные (провайдеры, биржи,
расписания) и доводит до неё уже инициализированную базу. Отдельный шаг не нужен,
секреты подключений остаются только в интерфейсе.

Приложение не хранит секретов в GitHub. Единственные секреты CI это доступ к
серверу. Значения приложения лежат в `/opt/backtestthis/.env` и передаются туда
один раз.

## Локальный запуск

Тот же `compose.yaml` поднимает стек без серверных переменных:

```bash
docker compose up -d
```

При первом запуске образы скачиваются из GHCR, `TAG` по умолчанию `latest`;
`docker compose pull` обновляет уже скачанный образ. Сборка из исходников в compose не
описана: новый образ появляется в GHCR после прогона `Build and deploy`. Если пакеты
GHCR приватные, выполните `docker login ghcr.io`. Dashboard слушает
`http://localhost:3000`; postgres, redis, backend и streamer доступны только на
loopback.

## Первая настройка сервера

1. Docker с плагином `docker compose`.
2. Пользователь деплоя в группе `docker`, с публичным ключом в `authorized_keys`.
3. Код: `git clone https://github.com/zakharovellia/backtestthis /opt/backtestthis`.
4. Пакеты GHCR сделать public, либо один раз залогиниться на сервере токеном с
   правом `read:packages`.

## .env на сервере

Создай файл `/opt/backtestthis/.env` с правами `600`:

```
IMAGE_NAMESPACE=zakharovellia/backtestthis
POSTGRES_PASSWORD=<пароль локальной базы>
DASHBOARD_BIND=127.0.0.1
DASHBOARD_PORT=3000
AUTH_COOKIE_SECURE=true
LOG_LEVEL=info
PROVIDER_SECRETS_KEY=<base64, 32 байта>
GITHUB_CLIENT_ID=<id>
GITHUB_CLIENT_SECRET=<secret>
AUTH_CALLBACK_URL=https://<домен>/api/AuthCallback
# TAG присваивает CI на каждом деплое; для ручной команды передавайте его в строке запуска
```

`PROVIDER_SECRETS_KEY` и `POSTGRES_PASSWORD` обязательны: у обоих в compose есть дефолт для клона без `.env`, поэтому deploy.yml проверяет их наличие до деплоя.

Передать его на сервер можно двумя способами, оба шифруют канал.

- Один раз скопировать: `scp .env deploy@server:/opt/backtestthis/.env`, затем
  `ssh deploy@server chmod 600 /opt/backtestthis/.env`.
- Держать значения в GitHub Secrets и передавать на каждом деплое. Тогда в job
  `deploy` перед SSH шагом добавь рендер файла и отправку:

```yaml
      - name: Обновить .env
        env:
          POSTGRES_PASSWORD: ${{ secrets.POSTGRES_PASSWORD }}
          PROVIDER_SECRETS_KEY: ${{ secrets.PROVIDER_SECRETS_KEY }}
          GITHUB_CLIENT_ID: ${{ secrets.GITHUB_CLIENT_ID }}
          GITHUB_CLIENT_SECRET: ${{ secrets.GITHUB_CLIENT_SECRET }}
          AUTH_CALLBACK_URL: ${{ secrets.AUTH_CALLBACK_URL }}
        run: |
          cat > .env.deploy <<EOF
          IMAGE_NAMESPACE=zakharovellia/backtestthis
          POSTGRES_PASSWORD=$POSTGRES_PASSWORD
          DASHBOARD_BIND=127.0.0.1
          AUTH_COOKIE_SECURE=true
          PROVIDER_SECRETS_KEY=$PROVIDER_SECRETS_KEY
          GITHUB_CLIENT_ID=$GITHUB_CLIENT_ID
          GITHUB_CLIENT_SECRET=$GITHUB_CLIENT_SECRET
          AUTH_CALLBACK_URL=$AUTH_CALLBACK_URL
          EOF
          ssh "$DEPLOY_USER@$DEPLOY_HOST" 'cat > /opt/backtestthis/.env && chmod 600 /opt/backtestthis/.env' < .env.deploy
          rm -f .env.deploy
```

Второй способ удобнее для ротации, первый проще: никакие секреты приложения в
GitHub не хранятся вообще.

## Секреты репозитория

| Секрет | Назначение |
|---|---|
| `DEPLOY_HOST` | адрес сервера; если пуст, шаг деплоя пропускается |
| `DEPLOY_USER` | пользователь SSH |
| `DEPLOY_SSH_KEY` | приватный ключ деплоя |

## Деплой и откат

Релиз это тег формата `release-YYYYMMDD-HHMM-<short-sha>` (UTC + короткий SHA-1 коммита, например `release-20261221-0938-23f9f68`).
Тег ставьте на коммит из `main`:

```bash
TAG="release-$(date -u +%Y%m%d-%H%M)-$(git rev-parse --short HEAD)"
git tag "$TAG"
git push origin "$TAG"
```

Пуш такого тега запускает `CI` и `Build and deploy`: тесты, сборку образов в GHCR
и выкладку на сервер. Обычные коммиты в `main` пайплайн не трогают. Откат:
запустить `Build and deploy` заново на старом теге (Re-run), либо на сервере
поднять прежний тег образа:

```bash
cd /opt/backtestthis
TAG=<прежний тег> docker compose up -d --remove-orphans
```
