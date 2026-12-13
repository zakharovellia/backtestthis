# Деплой backtestthis через Ansible

Playbook ставит на сервер нужную версию репозитория, рендерит `.env` и поднимает
стек `docker_compose.server.yml` из образов GHCR. Миграции накатывает сервис
`migrate` внутри compose, отдельный шаг для них не нужен.

## Первая настройка сервера

- Docker и плагин `docker compose`.
- Пользователь деплоя с правом `sudo` без пароля, добавленный в группу `docker`.
- SSH-ключ деплоя в `~/.ssh/authorized_keys` этого пользователя.

## Запуск вручную

```bash
cd deploy/ansible
cp inventory.example.ini inventory.ini   # адрес и пользователь сервера
cp vault.example.yml vault.yml           # заполнить секреты
ansible-vault encrypt vault.yml
ansible-galaxy collection install community.docker community.general
ansible-playbook -i inventory.ini deploy.yml -e deploy_tag=20261213-c498ec4 \
  --vault-password-file ~/.ansible-vault-pass
```

Без vault можно передать секреты напрямую:

```bash
ansible-playbook -i inventory.ini deploy.yml -e deploy_tag=latest \
  -e postgres_password=pass -e provider_secrets_key=... \
  -e github_client_id=... -e github_client_secret=...
```

## Запуск из GitHub Actions

Workflow `Build and deploy` после сборки образов запускает тот же playbook.
Секреты репозитория:

| Секрет | Назначение |
|---|---|
| `DEPLOY_HOST` | адрес сервера; если пуст, шаг деплоя пропускается |
| `DEPLOY_USER` | пользователь SSH |
| `DEPLOY_SSH_KEY` | приватный ключ деплоя |
| `DEPLOY_PATH` | каталог на сервере, по умолчанию `/opt/backtestthis` |
| `ANSIBLE_VAULT_PASSWORD` | пароль `ansible-vault`, если `vault.yml` зашифрован |

## Что происходит при деплое

1. `git` на сервере обновляет рабочую копию репозитория до нужной версии.
2. Шаблон `templates/env.j2` пишет `.env` с секретами и тегом образов.
3. `community.docker.docker_compose_v2` тянет образы `:<TAG>` и поднимает стек.
4. Проверка живости ждёт `401` от `/api/AuthMe` через дашборд, это значит, что
   nginx, бекенд и база отвечают.

Откат это повторный запуск с прежним тегом: `-e deploy_tag=<прежний>`.
