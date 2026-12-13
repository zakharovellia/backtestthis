# Фоновые задания: расписания, сигналы и контейнер `maintenance`

Документ описывает контракт, который наполняют T-41 (UI) и T-42 (полная
загрузка котировок). Исполнитель — отдельный контейнер `maintenance`; backend
только планирует и показывает.

## Компоненты

| Компонент | Путь | Роль |
|---|---|---|
| Реестр типов и расписание | `backend/internal/backend/scheduler/registry.go` | какие типы заданий существуют, их лимиты и системные расписания |
| Математика расписания | `backend/internal/backend/scheduler/schedule.go` | `ComputeNextRun` для cron, interval, once |
| Store API | `backend/internal/backend/scheduler/store.go` | CRUD заданий и прогонов для HTTP-слоя |
| Store исполнителя | `backend/internal/backend/scheduler/executor.go` | постановка должных прогонов, захват, аренда, прогресс, восстановление |
| Сигнал пробуждения | `backend/internal/backend/scheduler/wake.go` | Redis stream, `Notifier` и `Subscriber` |
| Параметры заданий котировок | `backend/internal/backend/scheduler/quotes.go` | `QuoteParams`, валидация, нормализация |
| HTTP-слой | `backend/internal/backend/scheduler/handlers.go` | админские эндпоинты |
| Исполнитель | `backend/internal/backend/maintenance/executor.go` | цикл `maintenance`, аренда, прогресс, вызов handler |
| Handler-и котировок | `backend/internal/backend/maintenance/quotes.go` | `QuoteLoader`, `QuoteHandler`, стабы до T-42 |
| Точка входа | `backend/cmd/maintenance/main.go` | контейнер |
| Конфиг контейнера | `backend/internal/maintenanceconfig/` | переменные окружения |
| Миграция | `sql/backend/003_maintenance.sql` | колонки исполнителя и индексы |

## Схема

`scheduled_jobs` из `001_init.sql` не менялась: вид расписания, cron, timezone,
interval, `next_run_at`, политики пересечения и пропуска, `params jsonb`.
`003_maintenance.sql` расширяет `job_runs`:

| Колонка | Тип | Смысл |
|---|---|---|
| `progress` | `jsonb NOT NULL DEFAULT '{}'` | живые счётчики прогона |
| `checkpoint` | `jsonb NOT NULL DEFAULT '{}'` | курсор для идемпотентного продолжения |
| `error_details` | `jsonb NOT NULL DEFAULT '{}'` | структурная причина ошибки рядом с `error` |
| `worker_id` | `text` | кто владеет прогоном |
| `heartbeat_at` | `timestamptz` | последний heartbeat |
| `lease_until` | `timestamptz` | до какого момента аренда действует |

Индексы: `job_runs_pending_idx` (выборка очереди), `job_runs_running_lease_idx`
(поиск просроченной аренды), `scheduled_jobs_due_idx` (сверка должных).

### Прогресс

```json
{"total_instruments": 3, "processed_instruments": 1, "candles_loaded": 120, "current_symbol": "BTCUSDT", "message": ""}
```

`message` необязателен: handler пишет туда причину остановки.

### Чекпоинт

Курсор handler-а. Для загрузки котировок его форма:

```json
{"processed": 2, "candles": 40, "symbol": "BTCUSDT", "bars": null}
```

`processed` — сколько инструментов уже пройдено, `candles` — сколько свечей
записано, `bars` — курсор самого загрузчика внутри текущего инструмента.

### error_details

```json
{"code": "handler_failed", "job_type": "quotes.bybit", "message": "..."}
```

Коды: `handler_missing`, `handler_failed`, `timeout`, `interrupted`.

## Типы заданий

| Код | Maintenance | Timeout | Min interval | Системное расписание |
|---|---|---|---|---|
| `quotes.finam` | да | 3600 с | 60 с | cron `0 20 0 * * *` Europe/Moscow |
| `quotes.bybit` | да | 3600 с | 60 с | interval 3600 с |
| `quotes.hyperliquid` | да | 3600 с | 60 с | interval 3600 с |
| `quotes.freshness.*`, `quotes.backfill`, `quotes.reconcile` | нет | — | — | как было в `001_init.sql` |

`IsMaintenanceJobType(code)` отвечает, исполняет ли тип контейнер
`maintenance`. `SeedSystemJobs` вставляет по одному системному заданию на тип;
повторный вызов ничего не меняет, ручные правки расписания переживают деплой.

### Параметры заданий котировок

```json
{"symbols": [], "depth_mode": "days", "depth_days": 30}
```

- `symbols` — пустой массив значит «все инструменты бирж провайдера»; значения
  обрезаются, приводятся к верхнему регистру и дедуплицируются.
- `depth_mode` — `days` (последние `depth_days` дней) или `max` (вся глубина
  биржи).
- `depth_days` — положительное число, по умолчанию 30.
- Неизвестное поле — ошибка 422. Нормализованные параметры сохраняются обратно,
  поэтому handler читает ровно ту форму, которую записал API.

## HTTP API

Все эндпоинты требуют админа: сессия с `role = "admin"` либо сервисный токен со
скоупом `jobs`. Иначе 403; без аутентификации 401. Ошибки — `{"detail": "..."}`.

| Метод | Путь | Назначение |
|---|---|---|
| GET | `/api/FetchJobTypes` | реестр типов, с флагом `maintenance` |
| GET | `/api/FetchJobs` | задания с последним прогоном, `jobs` и `system_jobs` |
| POST | `/api/CreateJob` | создать |
| PUT | `/api/UpdateJob` | частично обновить (оптимистичная блокировка по `updated_at`) |
| POST | `/api/DeleteJob` | soft-delete, отменяет активные прогоны |
| POST | `/api/SetJobEnabled` | `{"id":"...","enabled":true}` — пауза и возобновление |
| POST | `/api/RunJobNow` | `{"id":"..."}` — ручной прогон и сигнал |
| POST | `/api/CancelJobRun` | `{"id":"<run_id>"}` |
| GET | `/api/FetchJobRuns` | история: `job_id`, `status`, `limit`, `offset` |
| GET | `/api/FetchRun?id=<run_id>` | один прогон с прогрессом и ошибками |

`RunNowView`: `{"id": <job_id>, "run_id": ..., "status": "pending"}`.

`RunView` (прогон) отдаёт: `id`, `job_id`, `status`, `trigger`, `attempt`,
`scheduled_for`, `started_at`, `finished_at`, `error`, `error_details`,
`result`, `progress`, `checkpoint`, `worker_id`, `heartbeat_at`, `lease_until`,
`created_at`. Пустые jsonb отдаются как `{}`.

Статусы прогона: `pending`, `running`, `success`, `error`, `timeout`,
`cancelled`. Триггер: `schedule`, `manual`.

`SetJobEnabled(true)` пересчитывает `next_run_at` от текущего момента, чтобы
долгая пауза не выстрелила всеми пропущенными слотами сразу, и публикует
сигнал. `SetJobEnabled(false)` сигнал не публикует: подхватывать нечего.

## Сигнал пробуждения

Redis stream `backtestthis:maintenance:wake`, поле `reason`, длина ограничена
64 записями (`MAXLEN ~`).

- `Notifier.Wake(ctx, reason)` — публикует. Причины:
  `job_created:<type>`, `job_updated:<type>`, `job_enabled:<type>`,
  `run_triggered:<type>`, `run_cancelled`.
- `Subscriber.Wait(ctx, timeout)` — блокирующее чтение с курсором; таймаут не
  ошибка, а запасной тик.

Stream, а не pub/sub: сигнал, опубликованный во время рестарта контейнера,
дожидается его в stream. Чтение блокируется срезками по 500 мс, потому что
клиент Redis не следит за контекстом в блокирующем `XREAD`: так остановка
контейнера не ждёт полного таймаута. Повторный сигнал безвреден — сверка
должных прогонов идемпотентна.

Сигнал best effort: ошибка публикации логируется и не ломает запрос — строка
расписания и прогона уже закоммичены, и запасной тик их подхватит.

## Контейнер `maintenance`

Цикл: сверка (recover + enqueue + claim + execute) → ожидание сигнала или
`MAINTENANCE_POLL_SECONDS` → сверка. Сверка идемпотентна, поэтому пропущенный
сигнал, дубликат и рестарт сходятся к одному состоянию.

Переменные окружения:

| Переменная | По умолчанию | Смысл |
|---|---|---|
| `DATABASE_URL` | — (обязательна) | PostgreSQL |
| `REDIS_URL` | — (обязательна) | Redis |
| `DB_SCHEMA` | `backtestthis` | схема |
| `MAINTENANCE_WORKER_ID` | случайный | идентификатор в аренде |
| `MAINTENANCE_LEASE_SECONDS` | 120 | срок аренды без heartbeat |
| `MAINTENANCE_HEARTBEAT_SECONDS` | lease / 4 | период heartbeat |
| `MAINTENANCE_POLL_SECONDS` | 30 | максимальный сон без сигнала |
| `MAINTENANCE_RECOVER_SECONDS` | = poll | резерв |
| `MAINTENANCE_BATCH` | 4 | сколько прогонов за один захват |
| `MAINTENANCE_RUN_TIMEOUT_SECONDS` | 0 (не ограничивает) | верхний предел прогона |
| `LOG_LEVEL` | `info` | уровень логов |

### Идемпотентность

- **Захват** — `UPDATE … FROM (SELECT … FOR UPDATE SKIP LOCKED)` в одном
  операторе: два контейнера не возьмут один прогон.
- **Постановка должных** — в одной транзакции с `FOR UPDATE` на задании;
  повторная сверка не создаёт второй прогон того же слота.
- **Пропуск слота при активном прогоне** — слот отбрасывается, но
  `next_run_at` сдвигается, так что задание не крутится на месте.
- **Пропуск окна** — следующий слот всегда строго в будущем: один прогон на
  сверку, без лавины. `misfire_policy = run_once` даёт один догоняющий прогон,
  `skip` отбрасывает всё пропущенное окно.
- **Просроченная аренда** — прогон возвращается в `pending`, `attempt`
  увеличивается, чекпоинт сохраняется: handler продолжает, а не начинает заново.
- **Чужой прогон** — `Heartbeat`, `SaveProgress`, `FinishRun` пишут только при
  совпадении `worker_id` и статуса `running`; иначе возвращают `false`, и
  исполнитель молча останавливается, не перезаписывая новее состояние.
- **Отмена** — статус `cancelled`; следующий heartbeat вернёт `false`, handler
  увидит `Reporter.Cancelled()` и прекратит работу.

## Контракт для T-42

Полная загрузка заменяет стабы, не трогая исполнитель:

```go
type QuoteLoader interface {
	Provider() string
	Instruments(ctx context.Context, params scheduler.QuoteParams) ([]string, error)
	Load(ctx context.Context, instrument string, params scheduler.QuoteParams,
		checkpoint json.RawMessage, report Reporter) (LoadedInstrument, error)
}

type LoadedInstrument struct {
	Candles    int
	Checkpoint json.RawMessage // nil значит «инструмент доделан»
}
```

`NewQuoteHandler(code, loader)` оборачивает загрузчик в handler; `Type()`
возвращает код задания. Регистрация — в `backend/cmd/maintenance/main.go`:
заменить `maintenance.NewStubQuoteLoaders()` на реальные загрузчики.

Обязанности handler-а: читать `params` через
`scheduler.DecodeQuoteParams(job.Params)`, звать `report.Report(progress,
checkpoint)` после каждого инструмента, проверять `report.Cancelled()` в цикле
и возвращать ошибку, которая закончит прогон как `error`. Ошибка с
`context.DeadlineExceeded` даёт `timeout`.

Стаб сейчас возвращает результат с `"loader": "stub"` и `"loader_task": "T-42"`
и ноль свечей: успешный прогон с нулём свечей виден в истории как стаб.

## Деплой

- `backend/cmd/maintenance/Dockerfile` — статическая сборка, контекст — корень
  репозитория, как у `backend` и `streamer`.
- `docker_compose.yml` и `docker_compose.server.yml` — сервис `maintenance`,
  зависит от `migrate` (успешно завершён) и `redis` (healthy).
- `.github/workflows/deploy.yml` — образ `maintenance` в матрице сборки GHCR.
- `backend/scripts/test-pg.sh` — поднимает PostgreSQL и Redis, гоняет
  интеграционные тесты.
