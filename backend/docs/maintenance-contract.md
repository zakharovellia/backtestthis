# Фоновые задания: расписания, сигналы и контейнер `maintenance`

Документ описывает контракт фоновых заданий: расписания, сигналы пробуждения,
контейнер `maintenance` и полную загрузку котировок. Исполнитель — отдельный
контейнер `maintenance`; backend только планирует и показывает.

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
| Исполнитель | `maintenance/internal/maintenance/executor.go` | цикл `maintenance`, аренда, прогресс, вызов handler |
| Handler-и котировок | `maintenance/internal/maintenance/quotes.go` | `QuoteLoader`, `QuoteHandler`, порядок инструментов и чекпоинт прогона |
| Загрузчики бирж | `maintenance/internal/quoteload/` | клиенты Finam, Bybit, Hyperliquid, нарезка окон, пейсинг, upsert свечей |
| Точка входа | `maintenance/cmd/maintenance/main.go` | контейнер |
| Конфиг контейнера | `maintenance/internal/maintenanceconfig/` | переменные окружения |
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
| `PROVIDER_SECRETS_KEY` | — (пусто) | ключ vault: им расшифровывается токен Finam. Без ключа Finam-задание падает с ошибкой конфигурации, а публичные Bybit и Hyperliquid грузятся как обычно |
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

## Загрузчики котировок

Полная загрузка живёт в `maintenance/internal/quoteload/` и не меняет
исполнитель. Handler оставляет за собой порядок инструментов и чекпоинт прогона:

```go
type QuoteLoader interface {
	Provider() string
	Instruments(ctx context.Context, params scheduler.QuoteParams) ([]string, error)
	Load(ctx context.Context, instrument string, params scheduler.QuoteParams,
		checkpoint json.RawMessage, report PageReporter) (*quoteload.Cursor, error)
}
```

`NewQuoteHandler(code, loader)` оборачивает загрузчик в handler, `Type()`
возвращает код задания, `NewQuoteHandlers(...)` собирает все три из одного
списка. Регистрация — в `maintenance/cmd/maintenance/main.go`.

Порядок работы прогона:

- `Instruments` отдаёт либо символы задания, либо весь каталог биржи; строки
  `symbols` и `symbol_provider_mappings` пишутся до возврата списка, поэтому
  каждая записанная свеча ссылается на существующий `symbol_id`.
- Инструменты идут по одному. Ошибка одного инструмента попадает в
  `result.failures` и прогон идёт дальше; прогон падает, только если не
  загрузился ни один инструмент, если отменён или если ошибка относится ко
  всему прогону (нет адреса или секрета провайдера).
- `Load` отдаёт `nil` курсор, когда инструмент доделан, и курсор с таймфреймом и
  инстантом продолжения, когда кончился бюджет времени прогона. Прогон
  завершается успешно, оставив этот курсор в чекпоинте; следующий прогон
  продолжит инструмент с этого места.
- После полного прохода чекпоинт обнуляется: следующий прогон идёт с головы
  списка, а сохранённые границы по каждому инструменту делают этот проход
  дешёвым и дают вторую попытку инструментам, упавшим в прошлый раз.

### Чекпоинт

```json
{"processed": 2, "candles": 340, "symbol": "BTCUSDT", "bars": {"tf": "1min", "to": 1765620000000}}
```

- `processed` — сколько инструментов пройдено;
- `candles` — сколько свечей записано в прогоне;
- `symbol` — инструмент, на котором прогон закончился;
- `bars` — курсор загрузчика: таймфрейм и инклюзивный конец следующего окна в
  unix-миллисекундах. Ноль значит «начать таймфрейм с самой свежей закрытой
  свечи».

`reporter.Report` вызывается после каждой записанной страницы, а не только
после инструмента: страница пишется в PostgreSQL **до** публикации курсора,
поэтому падение между записью и отчётом перечитывает страницу, а upsert
перезаписывает её вместо дублирования.

### Результат прогона

```json
{"provider": "bybit", "instruments": 906, "candles_loaded": 1234567,
 "failed_instruments": 2, "failures": [{"symbol": "XYZUSDT", "error": "..."}],
 "depth_mode": "max", "depth_days": 0, "elapsed_seconds": 813}
```

## Биржи

| Биржа | Инструменты | Таймфреймы | Лимит одной страницы | Глубина | Пейсинг |
|---|---|---|---|---|---|
| Finam | `GET /v1/assets/all?only_active=true`, пагинация по `next_cursor`; MIC `MISX` (`EQUITIES`) и `RTSX` (`FUTURES`) | `TIME_FRAME_M1`, `TIME_FRAME_D` | 1440 минут (сутки), 366 дней | 7 дней минут, 365 дней дневных | 300 мс (200 запросов/мин в документации) |
| Bybit | `GET /v5/market/instruments-info?category=linear`, пагинация по `nextPageCursor` | `1`, `D` | 1000 | не документирована: идём назад до пустого ответа | 60 мс (20 запросов/с на эндпоинт) |
| Hyperliquid | `POST /info {"type":"meta"}` | `1m`, `1d` | 5000 | 5000 свечей на интервал | 50 мс + вес страницы (`1 + N/60` при бюджете 1200/мин) |

Проверено на живых API 2026-12-13:

- Bybit отдаёт 1000 строк за ответ, новые первыми, и повторяет ту же строку на
  границе страниц, поэтому окно сдвигается на шаг вниз; окно с `start`/`end`
  уже 1000 свечей работает как диапазон, а `start` без `end` — как «от `start`
  до 1000 строк вперёд», поэтому загрузчик всегда шлёт оба.
- Hyperliquid отдаёт не более 5000 свечей, `startTime`/`endTime` включительны,
  история старше этого окна не отдаётся вовсе, а неизвестный инструмент
  приходит как HTTP 500 с телом `null`.
- Finam отдаёт цены в конвертах `{"value": "..."}`, помечает формирующуюся
  свечу `is_data_snapshot`, а историю минут глубже 7 дней не отдаёт. Токен —
  секрет `token` служебного подключения провайдера, сессия открывается
  `POST /v1/sessions` и переиспользуется 10 минут, на 401 открывается заново.
  В каталог попадают только акции основной площадки (`MISX`, `EQUITIES`) и
  фьючерсы срочного рынка (`RTSX`, `FUTURES`); облигации, фонды, индексы,
  спреды и прочие классы отбрасываются при загрузке.

Общий контракт клиента биржи — `quoteload.Source`: `Provider`, `Resolve`,
`Instruments`, `Interval`, `Candles`. `Interval` описывает таймфрейм (имя в API,
лимит страницы, опубликованная глубина), и нарезка окон считается из него.

### Устойчивость к ошибкам биржи

`quoteload/client` выполняет каждый запрос с пейсингом и до шести попыток.
Повторяются 429 и 5xx; пауза — `Retry-After`, если биржа его прислала (секунды
или HTTP-дата), иначе джиттерный экспоненциальный backoff (0.5 с → 30 с).
4xx, разобранный отказ биржи в 200-ответе (Bybit `retCode != 0`) и неизвестный
инструмент Hyperliquid не повторяются: биржа их уже объяснила.

Прогон останавливается между страницами, если до дедлайна прогона осталось
меньше двух минут, и оставляет курсор: прогон получает статус `success` с
незаконченным инструментом, а не `timeout` с потерянной позицией.

## Деплой

- `maintenance/cmd/maintenance/Dockerfile` — статическая сборка, контекст — корень
  репозитория, как у `backend` и `streamer`.
- `compose.yaml` — сервис `maintenance`, зависит от `migrate` (успешно завершён)
  и `redis` (healthy); один файл и для локального запуска, и для сервера.
- `.github/workflows/deploy.yml` — образ `maintenance` в матрице сборки GHCR.
- `backend/scripts/test-pg.sh` — поднимает PostgreSQL и Redis, гоняет
  интеграционные тесты.
