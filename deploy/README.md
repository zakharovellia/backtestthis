# Деплой

Деплой это SSH-шаг из GitHub Actions. Workflow `Build and deploy` собирает образы в
GHCR, затем на сервере обновляет репозиторий до собранного коммита, тянет образы с
новым тегом и поднимает `docker_compose.server.yml`. Сервис `migrate` внутри
compose накатывает миграции из `sql/backend/` и идемпотентные сиды из `sql/seed/`,
поэтому отдельный шаг не нужен. Сиды заполняют адреса провайдеров, биржи и маршруты
котировок; секреты подключений остаются только в интерфейсе.

Приложение не хранит секретов в GitHub. Единственные секреты CI это доступ к
серверу. Значения приложения лежат в `/opt/backtestthis/.env` и передаются туда
один раз.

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
DASHBOARD_PORT=3000
LOG_LEVEL=info
PROVIDER_SECRETS_KEY=<base64, 32 байта>
GITHUB_CLIENT_ID=<id>
GITHUB_CLIENT_SECRET=<secret>
AUTH_CALLBACK_URL=https://<домен>/api/AuthCallback
# TAG присваивает CI на каждом деплое, вручную можно не писать
```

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

Обычный деплой это push в `main`. Откат: запустить `Build and deploy` заново на
старом коммите (Re-run), либо на сервере поднять прежний тег:

```bash
cd /opt/backtestthis
TAG=<прежний тег> docker compose -f docker_compose.server.yml up -d --remove-orphans
```
