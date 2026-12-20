# Контракт streamer

Документ описывает межсервисный контракт сервиса `streamer/`: конфигурацию, обращения к PostgreSQL, ключи Redis, формат шифрования секретов, провайдеров котировок и семантику подписок. Источник только `streamer/` на коммите `f9014e2`. Модуль называется `github.com/zakharovellia/backtestthis/streamer` (`streamer/go.mod:1`). Каталоги `backend/`, `dashboard/` и `sql/` не использовались. Каждое утверждение несёт ссылку `путь:строка`. Вопросы, на которые код не отвечает, собраны в разделе 8.

## 1. Конфигурация

Все настройки читает `FromEnv` один раз при старте (`streamer/internal/config/config.go:61`). Умолчания заданы в коде.

| Переменная | По умолчанию | Где читается | Смысл |
|---|---|---|---|
| `DB_HOST` | `localhost` | `streamer/internal/config/config.go:103` | хост PostgreSQL, обрезается по краям |
| `DB_PORT` | `5432` | `streamer/internal/config/config.go:62` | порт PostgreSQL |
| `DB_USER` | `worker` | `streamer/internal/config/config.go:105` | пользователь PostgreSQL |
| `DB_PASSWORD` | пустая строка | `streamer/internal/config/config.go:106` | пароль PostgreSQL |
| `DB_DATABASE` | `mydatabase` | `streamer/internal/config/config.go:107` | имя базы |
| `DB_SCHEMA` | `backtestthis` | `streamer/internal/config/config.go:66` | схема, подставляется в `search_path` |
| `REDIS_HOST` | `localhost` | `streamer/internal/config/config.go:111` | хост Redis, обрезается по краям |
| `REDIS_PORT` | `6379` | `streamer/internal/config/config.go:70` | порт Redis |
| `REDIS_PASSWORD` | пустая строка | `streamer/internal/config/config.go:113` | пароль Redis |
| `REDIS_DB` | `0` | `streamer/internal/config/config.go:74` | номер базы Redis |
| `PROVIDER_SECRETS_KEY` | нет, обязательна | `streamer/internal/config/config.go:81`, `streamer/internal/vault/vault.go:27` | мастер-ключ vault в base64, ровно 32 байта после декодирования |
| `STREAMER_LISTEN_ADDR` | `0.0.0.0:8090` | `streamer/internal/config/config.go:85` | адрес HTTP-пробы живости |
| `STREAMER_POLL_SECONDS` | `2` | `streamer/internal/config/config.go:89` | период опроса подписок |
| `STREAMER_WATCH_TTL_SECONDS` | `90` | `streamer/internal/config/config.go:93` | срок жизни метки `streamer:watch` |
| `STREAMER_GAP_LOOKBACK_SECONDS` | `86400` | `streamer/internal/config/config.go:97` | глубина догона при отсутствии данных |

Все три переменные `STREAMER_*_SECONDS` читаются как целое число секунд (`streamer/internal/config/config.go:89`).

Обрезку пробелов задаёт вызываемая функция. `str` возвращает значение окружения без изменений (`streamer/internal/config/config.go:124`), `trimmed` обрезает края (`streamer/internal/config/config.go:131`). Через `trimmed` читаются `DB_HOST`, `REDIS_HOST`, `DB_SCHEMA` и `PROVIDER_SECRETS_KEY`. Остальные строковые значения приходят как есть, включая `DB_USER`, `DB_PASSWORD`, `DB_DATABASE` и `REDIS_PASSWORD`. Целое значение разбирается после `TrimSpace` (`streamer/internal/config/config.go:140`).

Проверки при старте:

- `seconds` требует значение больше нуля (`streamer/internal/config/config.go:152`).
- `port` требует диапазон 1..65535 (`streamer/internal/config/config.go:163`).
- `schemaIdent` требует непустой идентификатор (`streamer/internal/config/config.go:179`).
- `schemaIdent` пропускает латинские буквы, цифры и подчёркивание (`streamer/internal/config/config.go:182`). Цифра допустима только не в первой позиции (`streamer/internal/config/config.go:185`), поэтому `DB_SCHEMA=1schema` отклоняется.
- `addr` требует строку, которую разбирает `net.SplitHostPort` (`streamer/internal/config/config.go:171`).
- Отрицательный `REDIS_DB` отклоняется (`streamer/internal/config/config.go:78`).
- Пустой `PROVIDER_SECRETS_KEY` отклоняется (`streamer/internal/config/config.go:82`).

DSN собирается как `postgres://user:password@host:port/database`, без `sslmode` и других параметров (`streamer/internal/config/config.go:37`). Схема попадает в `search_path` через `RuntimeParams` пула (`streamer/cmd/streamer/main.go:50`), поэтому все SQL-запросы обращаются к таблицам без квалификатора схемы (`streamer/internal/calendar/calendar.go:146`). Redis-клиент получает адрес `host:port`, пароль и номер базы (`streamer/cmd/streamer/main.go:60`).

Сервис завершается с кодом 1 при ошибке на старте (`streamer/cmd/streamer/main.go:27`). Источником ошибки служит любая из первых ступеней: `FromEnv` (`streamer/cmd/streamer/main.go:34`), разбор ключа vault (`streamer/cmd/streamer/main.go:38`), разбор DSN (`streamer/cmd/streamer/main.go:46`), создание пула (`streamer/cmd/streamer/main.go:51`), `Ping` PostgreSQL (`streamer/cmd/streamer/main.go:56`), `Ping` Redis (`streamer/cmd/streamer/main.go:66`), открытие пробы (`streamer/cmd/streamer/main.go:70`) и первая загрузка календаря с маршрутами (`streamer/internal/app/app.go:140`).

Проба живости отвечает `200` и телом `ok` на `GET /health` (`streamer/internal/health/health.go:23`). Проба не проверяет PostgreSQL или Redis, обработчик отвечает `200` всегда (`streamer/internal/health/health.go:23-26`). HTTP-сервер получает `ReadHeaderTimeout` 5 секунд (`streamer/internal/health/health.go:33`). Порт пробы задаёт `STREAMER_LISTEN_ADDR` (`streamer/cmd/streamer/main.go:70`), в образе объявлен порт 8090 (`streamer/cmd/streamer/Dockerfile:19`).

Цикл работы выполняет `refresh` сразу при старте и затем на каждом тике `STREAMER_POLL_SECONDS` (`streamer/internal/app/app.go:143`). Ошибка `refresh` только логируется, цикл продолжается (`streamer/internal/app/app.go:148`). Календарь и маршруты провайдеров перечитываются раз в `DefaultReload`, по умолчанию 5 минут (`streamer/internal/app/app.go:24`, `streamer/internal/app/app.go:145`). При ошибке перезагрузки остаются прежние календарь и маршруты, потому что новые значения присваиваются только после успешной загрузки обоих (`streamer/internal/app/app.go:157`, `streamer/internal/app/app.go:173`). На отмену контекста `Run` закрывает все потоки и возвращает `nil` (`streamer/internal/app/app.go:152`).

`stopSocket` отменяет контекст потока и ждёт его завершения (`streamer/internal/app/app.go:81`). `stop` дополнительно отменяет догон и ждёт его горутину (`streamer/internal/app/app.go:91`). Оба метода обнуляют поля после ожидания, поэтому повторный вызов безопасен.

## 2. Контракт PostgreSQL

Стример только читает PostgreSQL. Все обращения к пулу в рабочем коде перечислены здесь: `pool.Ping` на старте (`streamer/cmd/streamer/main.go:56`), четыре запроса календаря (`streamer/internal/calendar/calendar.go:146`, `streamer/internal/calendar/calendar.go:173`, `streamer/internal/calendar/calendar.go:199`, `streamer/internal/calendar/calendar.go:230`), запрос маршрутов (`streamer/internal/providers/routes.go:35`), запрос инструментов (`streamer/internal/providers/resolve.go:30`) и запрос последней минуты (`streamer/internal/providers/last_quote.go:16`). Ни одного `INSERT`, `UPDATE` или `DELETE` в рабочем коде нет.

| Таблица | Колонки в запросе | Где |
|---|---|---|
| `exchanges` | `code`, `timezone`, `is_24_7` | `streamer/internal/calendar/calendar.go:146` |
| `trading_sessions` | `exchange_code`, `weekday`, `start_time`, `end_time` | `streamer/internal/calendar/calendar.go:173` |
| `special_sessions` | `exchange_code`, `session_date`, `start_time`, `end_time`, `is_closed` | `streamer/internal/calendar/calendar.go:199` |
| `market_holidays` | `exchange_code`, `holiday_date` | `streamer/internal/calendar/calendar.go:230` |
| `providers` | `code`, `quote_load` | `streamer/internal/providers/resolve.go:86`, `streamer/internal/providers/routes.go:114-115` |
| `symbols` | `id`, `exchange_code`, `symbol`, `is_active` | `streamer/internal/providers/resolve.go:78`, `streamer/internal/providers/resolve.go:87-88` |
| `symbol_provider_mappings` | `symbol_id`, `provider_code`, `external_symbol`, `external_market`, `is_active`, `valid_from`, `valid_to` | `streamer/internal/providers/resolve.go:78-84` |
| `provider_exchanges` | `exchange_code`, `channel`, `provider_code`, `priority`, `is_active` | `streamer/internal/providers/routes.go:106-130` |
| `provider_endpoints` | `provider_code`, `channel`, `protocol`, `url`, `is_active` | `streamer/internal/providers/routes.go:116-126` |
| `provider_connections` | `id`, `provider_code`, `user_id`, `is_active`, `created_at` | `streamer/internal/providers/routes.go:127-130` |
| `provider_connection_secrets` | `connection_id`, `field_key`, `key_version`, `nonce`, `ciphertext` | `streamer/internal/providers/routes.go:134-136` |
| `quotes` | `symbol_id`, `interval`, `datetime` | `streamer/internal/providers/last_quote.go:25-28` |

Таблицу `providers` стример читает с признаком `quote_load`. Провайдер без этого признака не попадает ни в маршруты (`streamer/internal/providers/routes.go:114`), ни в подписки (`streamer/internal/providers/resolve.go:86`). Тест проверяет, что биржа с таким провайдером остаётся без маршрута (`streamer/internal/providers/routes_test.go:67`).

### 2.1 Календарь бирж

`exchanges` задаёт код биржи, часовой пояс и признак круглосуточной работы (`streamer/internal/calendar/calendar.go:146`). Часовой пояс разбирает `time.LoadLocation`, ошибка разбора останавливает сервис (`streamer/internal/calendar/calendar.go:157`). Биржа с `is_24_7 = true` считается открытой всегда (`streamer/internal/calendar/calendar.go:63`). Неизвестный код биржи считается закрытым (`streamer/internal/calendar/calendar.go:59`).

`trading_sessions` задаёт недельную сетку. `weekday` трактуется как день недели ISO, понедельник 1, воскресенье 7 (`streamer/internal/calendar/calendar.go:129`). Время начала и конца читается как `pgtype.Time` и переводится в длительность по микросекундам (`streamer/internal/calendar/calendar.go:134`). Несколько строк на один день недели складываются в список окон (`streamer/internal/calendar/calendar.go:193`). Строка с неизвестным `exchange_code` пропускается (`streamer/internal/calendar/calendar.go:185`). Строка с `NULL` в `start_time` или `end_time` не даёт окна и пропускается (`streamer/internal/calendar/calendar.go:138`, `streamer/internal/calendar/calendar.go:189`).

`special_sessions` перекрывает недельную сетку на конкретную дату (`streamer/internal/calendar/calendar.go:84-92`). Праздник из `market_holidays` имеет приоритет над особым днём и закрывает дату (`streamer/internal/calendar/calendar.go:86`). `is_closed` объединяется по строкам через логическое ИЛИ (`streamer/internal/calendar/calendar.go:218`). Окно особого дня добавляется только при `Valid` у обоих значений времени (`streamer/internal/calendar/calendar.go:220`), поэтому строка с `NULL` в границах даёт только признак закрытия. Строки с неизвестным `exchange_code` пропускаются (`streamer/internal/calendar/calendar.go:212`, `streamer/internal/calendar/calendar.go:241`).

Дата осматривается в часовом поясе биржи (`streamer/internal/calendar/calendar.go:66`). Сессия, переходящая через полночь, учитывается по окну предыдущего дня (`streamer/internal/calendar/calendar.go:73`, `streamer/internal/calendar/calendar.go:112`). Неизвестная биржа закрыта (`streamer/internal/calendar/calendar.go:59-62`), поэтому поток по ней не открывается (`streamer/internal/app/reconcile.go:47`).

### 2.2 symbols, symbol_provider_mappings и providers

Стример сопоставляет символ каталога с маршрутом провайдера одним запросом (`streamer/internal/providers/resolve.go:77`). Условия отбора:

- символ активен, а его `symbol` точно равен одному из значений массива `$1` (`streamer/internal/providers/resolve.go:87-88`).
- провайдер маппинга включён для загрузки котировок (`streamer/internal/providers/resolve.go:85-86`).
- маппинг активен, `valid_to IS NULL`, а `valid_from` пуст или не позже `CURRENT_DATE` (`streamer/internal/providers/resolve.go:81-84`).
- провайдер маппинга должен совпасть с провайдером маршрута для той же биржи, иначе подписка пропускается (`streamer/internal/providers/resolve.go:50-52`).
- `external_market` может быть NULL, тогда `Subscription.ExternalMarket` остаётся пустой строкой (`streamer/internal/providers/resolve.go:46`, `streamer/internal/providers/resolve.go:66`).

`Resolve` выбирает `s.id` и кладёт его в `Subscription.SymbolID` (`streamer/internal/providers/resolve.go:78`, `streamer/internal/providers/resolve.go:59`). Порядок строк задан явно: `s.symbol`, `s.exchange_code`, `m.provider_code`, `m.valid_from DESC NULLS LAST`, `m.id` (`streamer/internal/providers/resolve.go:89`). Из нескольких маппингов одного символа остаётся первый по этому порядку, то есть самый свежий `valid_from`, а остальные отбрасываются (`streamer/internal/providers/resolve.go:54`). Тест закрепляет выбор свежего маппинга `DUAL_NEW` (`streamer/internal/providers/resolve_test.go:73`) и повторяемость результата между вызовами (`streamer/internal/providers/resolve_test.go:98`).

### 2.3 Маршруты провайдеров

Запрос выбирает по одному провайдеру на биржу, первый по возрастанию `priority` (`streamer/internal/providers/routes.go:107`, `streamer/internal/providers/routes.go:130`). Канал `quotes` должен иметь активную строку в `provider_endpoints` (`streamer/internal/providers/routes.go:116`). Кроме активности запрос требует протокол `ws` и адрес с префиксом `ws://` или `wss://` (`streamer/internal/providers/routes.go:120-121`). Строка с `NULL` в `protocol` считается `ws` (`streamer/internal/providers/routes_test.go:86`), а `https`-адрес в канал котировок не попадает (`streamer/internal/providers/routes_test.go:70`). Адрес истории берётся из активной строки канала `history` того же провайдера с протоколом `rest` (`streamer/internal/providers/routes.go:122-126`). Если строки истории нет, `HistoryURL` остаётся пустой строкой (`streamer/internal/providers/routes.go:66`).

Служебное подключение присоединяется только при `user_id IS NULL` и `is_active` (`streamer/internal/providers/routes.go:127`). Если подключения нет, `QuoteRoute.Connection` остаётся nil, и публичные адаптеры работают без секретов (`streamer/internal/providers/routes.go:74`, `streamer/internal/provider/hyperliquid.go:31`). `Connection` хранит только `ID` и `Secrets` (`streamer/internal/providers/routes.go:17-20`). Колонки `label` и `settings` в запрос не входят и не читаются (`streamer/internal/providers/routes.go:132-134`).

`provider_connection_secrets` присоединяется слева по `connection_id` (`streamer/internal/providers/routes.go:136`) и упорядочивается по `field_key` (`streamer/internal/providers/routes.go:137`). Строка без секрета допустима (`streamer/internal/providers/routes.go:87`). Если `field_key` есть, а `key_version` NULL, загрузка завершается ошибкой (`streamer/internal/providers/routes.go:90`). Секреты расшифровываются в `Connection.Secrets` по ключу `field_key` (`streamer/internal/providers/routes.go:97`). Формат шифрования описан в разделе 4.

Порядок внутри одного `DISTINCT ON` тоже задан явно: `priority`, `provider_code`, `created_at`, `id` подключения (`streamer/internal/providers/routes.go:130`). При равном приоритете выигрывает младший `provider_code` (`streamer/internal/providers/routes_test.go:90`), а неактивная строка `provider_exchanges` не участвует в выборе (`streamer/internal/providers/routes_test.go:74`).

### 2.4 quotes

Стример читает из `quotes` только время последней минутной свечи (`streamer/internal/providers/last_quote.go:25`):

```
SELECT max(datetime)
FROM quotes
WHERE symbol_id = $1 AND "interval" = '1min'
```

Символ адресуется по `symbol_id`, потому что по этой колонке лежит первичный ключ `quotes` (`streamer/internal/providers/last_quote.go:12`). Учитывается только `interval = '1min'` (`streamer/internal/providers/last_quote.go:28`). Другие значения `interval` запрос игнорирует. В тестовой фикстуре есть строка `1D`, и она в результат не попадает (`streamer/internal/providers/helpers_test.go:92`), это закреплено тестом (`streamer/internal/providers/last_quote_test.go:19`).

Если строк нет, `max` возвращает NULL, скан идёт в `*time.Time` и функция возвращает `ok = false` (`streamer/internal/providers/last_quote.go:19`). Иначе время приводится к UTC (`streamer/internal/providers/last_quote.go:22`).

Стример не пишет `quotes`. Формат записи строк, включая возможный `INSERT ... ON CONFLICT`, из `streamer/` не выводится. Ответственный за запись и полный набор колонок таблицы перечислены в разделе 8.

### 2.5 Нормализация

Стример не меняет регистр, не обрезает пробелы в значениях каталога и не преобразует суффиксы. Все сопоставления идут по точному равенству строк.

| Что сопоставляется | Правило | Где |
|---|---|---|
| поле хэша `streamer:watch` и `symbols.symbol` | точное равенство через `= ANY($1)` | `streamer/internal/providers/resolve.go:88` |
| `symbols.exchange_code` и `exchanges.code` | точное равенство ключа карты | `streamer/internal/calendar/calendar.go:59` |
| `symbol_provider_mappings.provider_code` и провайдер маршрута | точное равенство | `streamer/internal/providers/resolve.go:51` |
| `provider_code` и адаптер | точное совпадение с `hyperliquid`, `bybit` или `finam` | `streamer/internal/app/app.go:125-129` |
| `external_symbol` и имя у провайдера | регистр не меняется; Bybit добавляет префикс `kline.1.` | `streamer/internal/provider/bybit.go:36`, `streamer/internal/provider/hyperliquid.go:37` |
| `external_symbol` и `external_market` у Finam | склейка через `@`, если площадка задана | `streamer/internal/provider/finam.go:135-140` |
| символ каталога и ключ Redis | конкатенация без преобразования | `streamer/internal/model/model.go:66`, `streamer/internal/model/model.go:71` |

## 3. Контракт Redis

Стример использует один клиент Redis с адресом, паролем и номером базы из конфигурации (`streamer/cmd/streamer/main.go:60`). Окно `live:bars` живёт без TTL, снапшоты `live:open` получают срок при записи. `EXPIRE` в рабочем коде не вызывается, срок передаётся в `Set` (`streamer/internal/pipeline/pipeline.go:57`).

| Ключ | Тип | Кто пишет | Кто читает | TTL | Где |
|---|---|---|---|---|---|
| `streamer:watch` | hash, поле это символ, значение это unix-секунды | backend | streamer | логический, из `STREAMER_WATCH_TTL_SECONDS` | запись `streamer/internal/watch/watch.go:1-3`, чтение `streamer/internal/watch/watch.go:24`, срок `streamer/internal/config/config.go:93` |
| `live:open:{symbol}` | string, JSON `OpenSnapshot` | streamer | backend ожидаемо | `FormingTTL` 2 минуты для открытой минуты, `ClosedTTL` 24 часа для закрытой | запись `streamer/internal/pipeline/pipeline.go:57`, `streamer/internal/pipeline/pipeline.go:67`, формат `streamer/internal/model/model.go:59` |
| `live:bars:{symbol}:1min` | sorted set, member это JSON `Bar`, score это unix-секунды начала минуты | streamer | streamer и backend ожидаемо | нет, окно подрезается по времени | запись `streamer/internal/pipeline/pipeline.go:125`, чтение `streamer/internal/pipeline/pipeline.go:92`, подрезка `streamer/internal/pipeline/pipeline.go:126` |

Других ключей нет. Поиск строковых литералов `live:` по рабочему коду даёт только два формата (`streamer/internal/model/model.go:67`, `streamer/internal/model/model.go:72`). Единственные команды Redis в рабочем коде это `Ping`, `Set`, `ZAdd`, `ZRemRangeByScore`, `ZRevRangeWithScores` и `HGetAll` (`streamer/cmd/streamer/main.go:66`, `streamer/internal/pipeline/pipeline.go:57`, `streamer/internal/pipeline/pipeline.go:124`, `streamer/internal/pipeline/pipeline.go:125`, `streamer/internal/pipeline/pipeline.go:92`, `streamer/internal/watch/watch.go:24`). Ключей `live:progress`, `live:state`, лидерских ключей и аренды в коде нет.

### 3.1 live:open:{symbol}

Ключ формируется как `"live:open:" + symbol` (`streamer/internal/model/model.go:66`). Значение это JSON объекта `OpenSnapshot` (`streamer/internal/model/model.go:59`):

```
{"bar":{"datetime":"2026-12-03T10:17:00Z","open":10,"high":12,"low":9,"close":11,"volume":10},"updated_at":"2026-12-03T10:17:43Z","closed":true}
```

Имена полей заданы тегами структуры (`streamer/internal/model/model.go:48-63`) и закреплены тестом побайтового совпадения (`streamer/internal/model/model_test.go:55-56`).

Время кодируется через `Stamp` в UTC с литералом `Z` и точностью до секунды (`streamer/internal/model/model.go:23`). Дробная часть отбрасывается. Тест фиксирует потерю миллисекунд: `10:17:43.999` даёт `"2026-12-03T10:17:43Z"` (`streamer/internal/model/model_test.go:25`). Разбор принимает RFC3339, в том числе со смещением (`streamer/internal/model/model.go:33`).

`updated_at` это время записи снапшота на часах стримера (`streamer/internal/pipeline/pipeline.go:49`). `closed = true` означает, что минута закрыта и та же свеча попадает в `live:bars`.

Формирующаяся минута пишется одним `Set` со сроком `FormingTTL` в 2 минуты (`streamer/internal/pipeline/pipeline.go:21`, `streamer/internal/pipeline/pipeline.go:57`). Закрытая минута пишется одной транзакцией `TxPipeline` (`streamer/internal/pipeline/pipeline.go:66`). В ней два действия: `Set` снапшота со сроком `ClosedTTL` в 24 часа (`streamer/internal/pipeline/pipeline.go:23`, `streamer/internal/pipeline/pipeline.go:67`) и замена свечи в окне `live:bars` (`streamer/internal/pipeline/pipeline.go:68`). Обе записи уходят в Redis одним `MULTI`/`EXEC`, поэтому читатель не увидит `closed = true` без свечи в окне. Если `Push` вызван для формирующейся минуты, окно не трогается совсем (`streamer/internal/pipeline/pipeline_test.go:56`).

Срок жизни зависит от вида снапшота. Формирующийся снапшот исчезает через 2 минуты без обновлений (`streamer/internal/pipeline/pipeline_test.go:199`). Закрытый снапшот переживает `FormingTTL` и исчезает через `ClosedTTL` (`streamer/internal/pipeline/pipeline_test.go:226`). Ключ не удаляется при закрытии потока, стример только перезаписывает его.

### 3.2 live:bars:{symbol}:1min

Ключ формируется как `"live:bars:" + symbol + ":1min"` (`streamer/internal/model/model.go:71`). Member это JSON `Bar` с полями `datetime`, `open`, `high`, `low`, `close`, `volume` (`streamer/internal/model/model.go:48-55`). Score это unix-секунды `bar.Datetime` (`streamer/internal/pipeline/pipeline.go:114`). `datetime` это начало минуты, провайдерский адаптер приводит его к UTC (`streamer/internal/model/model.go:76`).

Запись делает одна функция `replaceBarAndTrim` из трёх команд (`streamer/internal/pipeline/pipeline.go:123`). Сначала `ZRemRangeByScore` в диапазоне `score..score` удаляет предыдущий member той же минуты (`streamer/internal/pipeline/pipeline.go:124`), затем `ZAdd` вставляет новый (`streamer/internal/pipeline/pipeline.go:125`), затем окно подрезается до `-inf..now-24h` (`streamer/internal/pipeline/pipeline.go:126`). Повторная запись исправленной минуты оставляет один member, это закреплено тестом для `Append` и для `Push` (`streamer/internal/pipeline/pipeline_test.go:173`).

Граница `ZRemRangeByScore` включает верхнюю границу, поэтому свеча ровно на 24 часа старше момента подрезки удаляется. Константа хранения 24 часа (`streamer/internal/pipeline/pipeline.go:19`). TTL на ключ не ставится, поэтому без новых записей старые member остаются дольше 24 часов.

`LastBar` читает только member с максимальным score и возвращает `time.Unix(score)` в UTC, содержимое JSON не разбирает (`streamer/internal/pipeline/pipeline.go:92`, `streamer/internal/pipeline/pipeline.go:99`).

### 3.3 streamer:watch

Ключ объявлен константой `streamer:watch` (`streamer/internal/watch/watch.go:17`). Тип hash, поле это символ, значение это целые unix-секунды (`streamer/internal/watch/watch.go:16`). Чтение делает `HGetAll` (`streamer/internal/watch/watch.go:24`). Значение разбирает `strconv.ParseInt` по основанию 10 и 64 битам (`streamer/internal/watch/watch.go:30`). Нечисловое значение пропускается без ошибки (`streamer/internal/watch/watch.go:31`).

Стример этот ключ не пишет и не удаляет. Запись и продление выполняет backend, это сказано в комментарии пакета (`streamer/internal/watch/watch.go:1-3`). Семантика свежести и истечения описана в разделе 6.

## 4. Шифрование секретов (vault)

Мастер-ключ приходит в `PROVIDER_SECRETS_KEY`. Значение обрезается по краям (`streamer/internal/config/config.go:81`), декодируется как стандартный base64 (`streamer/internal/vault/vault.go:26`) и должно дать ровно 32 байта (`streamer/internal/vault/vault.go:27`). Иначе сервис не стартует (`streamer/cmd/streamer/main.go:38-41`). Тест проверяет отказ для не-base64 и для 16-байтового ключа (`streamer/internal/vault/vault_test.go:89-96`).

Формат:

```
key         = base64_decode(PROVIDER_SECRETS_KEY), 32 bytes
cipher      = AES-256-GCM
nonce       = cipher.NewGCM(...).NonceSize(), для AES-GCM 12 bytes
aad         = connection_id[16] || field_key
ciphertext  = GCM_Seal(plaintext, nonce, aad) = encrypted_data || 16-byte tag
```

32-байтовый ключ передаётся в `aes.NewCipher`, затем в `cipher.NewGCM` (`streamer/internal/vault/vault.go:30`, `streamer/internal/vault/vault.go:34`). Размер nonce код не фиксирует, его задаёт `cipher.NewGCM`. Тест выделяет буфер через `aead.NonceSize()` (`streamer/internal/vault/vault_test.go:33`).

AAD это конкатенация 16 сырых байт UUID подключения и байт имени поля, без разделителя и без длины (`streamer/internal/vault/vault.go:54-58`). Привязка к подключению и полю проверяется тестом: чужой UUID и другое имя поля дают ошибку (`streamer/internal/vault/vault_test.go:67`, `streamer/internal/vault/vault_test.go:70`).

Версия ключа хранится отдельным полем `key_version` и должна быть равна 1 (`streamer/internal/vault/vault.go:16`, `streamer/internal/vault/vault.go:43`). Другая версия отклоняется (`streamer/internal/vault/vault_test.go:84`).

Стример читает nonce и ciphertext из отдельных колонок `nonce` и `ciphertext` (`streamer/internal/providers/routes.go:134`) и сканирует их в байты, без base64 (`streamer/internal/providers/routes.go:52`). Тег GCM входит в `ciphertext`, потому что его возвращает `Seal` (`streamer/internal/vault/vault_test.go:37`). Открытый текст это строка, результат `Open` приводится к `string` (`streamer/internal/vault/vault.go:50`).

Шифрует только backend, стример только расшифровывает. Комментарий называет версию ключа такой же, как в backend (`streamer/internal/vault/vault.go:15`), а тестовый помощник `seal` повторяет формат backend (`streamer/internal/vault/vault_test.go:22`). Вызов ровно один: `LoadQuotes` передаёт в `Open` идентификатор подключения, `field_key`, `key_version`, `nonce` и `ciphertext` из строки `provider_connection_secrets` (`streamer/internal/providers/routes.go:93`). Ошибка расшифровки останавливает загрузку маршрутов и старт сервиса (`streamer/internal/providers/routes.go:94`, `streamer/internal/app/app.go:169`).

Код стримера не перечисляет, какие поля зашифрованы. Он расшифровывает все строки секретов подключения и кладёт их в `Connection.Secrets` под ключом `field_key` (`streamer/internal/providers/routes.go:97`). Единственный потребитель в стримере это Finam, который читает `token` (`streamer/internal/provider/finam.go:75`). Поле `account` есть только в тестовой фикстуре, рабочий код его не читает (`streamer/internal/providers/helpers_test.go:157`).

## 5. Провайдеры котировок

Адрес WebSocket берётся из `provider_endpoints.url` для активного канала `quotes` (`streamer/internal/providers/routes.go:116`, `streamer/internal/providers/routes.go:120`). Адрес REST для истории берётся из активной строки канала `history` (`streamer/internal/providers/routes.go:122`). Переопределений через переменные окружения нет, `FromEnv` читает только переменные из раздела 1 (`streamer/internal/config/config.go:61`). Тестовая фикстура содержит примеры адресов (`streamer/internal/providers/helpers_test.go:54-62`), но код их не задаёт.

Протокол провайдера описан интерфейсом `Adapter` с методами `Open`, `Ping` и `History` (`streamer/internal/provider/provider.go:40`). `Open` возвращает `Session` с заголовками рукопожатия, кадром подписки и кодеком кадров (`streamer/internal/provider/provider.go:33`). `Codec` разбирает один кадр в список обновлений свечи (`streamer/internal/provider/provider.go:26`). Кодек хранит состояние кадра, поэтому `Open` собирает его заново на каждое соединение (`streamer/internal/provider/stream.go:96`).

| Провайдер | Авторизация | Кадр подписки | Закрытие свечи | История |
|---|---|---|---|---|
| `hyperliquid` | публичный канал, заголовков нет (`streamer/internal/provider/hyperliquid.go:31`) | `{"method":"subscribe","subscription":{"coin":<external_symbol>,"interval":"1m","type":"candle"}}` (`streamer/internal/provider/hyperliquid.go:33`) | `End <= now` в миллисекундах или перекат минуты (`streamer/internal/provider/hyperliquid.go:135`, `streamer/internal/provider/hyperliquid.go:128`) | POST на `HistoryURL`, тело `candleSnapshot` (`streamer/internal/provider/hyperliquid.go:159`) |
| `bybit` | публичный канал, заголовков нет (`streamer/internal/provider/bybit.go:32`) | `{"op":"subscribe","args":["kline.1.<external_symbol>"]}` (`streamer/internal/provider/bybit.go:36`) | поле `confirm` (`streamer/internal/provider/bybit.go:108`) | GET `<HistoryURL>/v5/market/kline`, страницы по 1000 (`streamer/internal/provider/bybit.go:140`) |
| `finam` | JWT-сессия по секрету `token` (`streamer/internal/provider/finam.go:75`) | `action: subscribe`, `symbol`, `timeframe: TIME_FRAME_M1`, `token` (`streamer/internal/provider/finam.go:123`) | поле `is_closed` без снапшота (`streamer/internal/provider/finam.go:214`) | GET `/v1/instruments/<symbol>/bars` с Bearer (`streamer/internal/provider/finam.go:249`, `streamer/internal/provider/finam.go:284`) |

Детали Hyperliquid. `Open` не выполняет подготовки и не возвращает ошибку (`streamer/internal/provider/hyperliquid.go:31`). Кадр подписки собирается из `ExternalSymbol` и интервала `1m` (`streamer/internal/provider/hyperliquid.go:33`). Прикладной ping не нужен (`streamer/internal/provider/hyperliquid.go:46`). Кадр `candle` разбирается из полей `t`, `T`, `o`, `h`, `l`, `c`, `v` (`streamer/internal/provider/hyperliquid.go:54-62`). `datetime` берётся из `t`, это начало минуты (`streamer/internal/provider/hyperliquid.go:82`). Кодек помнит предыдущую свечу и закрывает её при перекате на следующую минуту (`streamer/internal/provider/hyperliquid.go:128`), это закреплено тестом (`streamer/internal/provider/adapters_test.go:128`). Свеча также считается закрытой, когда `T <= now` (`streamer/internal/provider/hyperliquid.go:135`). Кадр канала `error` отдаётся ошибкой потока, а не тиком (`streamer/internal/provider/hyperliquid.go:104`). История это POST на `HistoryURL` с типом `candleSnapshot`, монетой, интервалом `1m`, `startTime` и `endTime` в миллисекундах (`streamer/internal/provider/hyperliquid.go:149`). Ответ фильтруется в полуоткрытый диапазон `[from, to)` и сортируется (`streamer/internal/provider/hyperliquid.go:170`).

Детали Bybit. Подписка это `kline.1.<external_symbol>` (`streamer/internal/provider/bybit.go:36`). Прикладной ping это `{"op":"ping"}` (`streamer/internal/provider/bybit.go:43`). Кадр с topic с префиксом `kline.` разбирается в массив свечей с полями `start`, `open`, `high`, `low`, `close`, `volume`, `confirm` (`streamer/internal/provider/bybit.go:52-60`). `Closed` равен `confirm` (`streamer/internal/provider/bybit.go:108`). Ответ с `success = false` отдаётся ошибкой, чтобы поток переподключился (`streamer/internal/provider/bybit.go:71`). История идёт страницами: `category=linear`, `interval=1`, `limit=1000`, `start` и `end` в миллисекундах (`streamer/internal/provider/bybit.go:132-138`). Пагинация прекращается при странице меньше 1000 строк или при отсутствии прогресса по самой старой свече (`streamer/internal/provider/bybit.go:157`). Ответ сортируется по времени (`streamer/internal/provider/bybit.go:162`).

Детали Finam. `Open` открывает JWT-сессию и сохраняет токен в адаптере (`streamer/internal/provider/finam.go:57`). Сессия это POST на `<HistoryURL>/v1/sessions` с телом `{"secret": token}`. Ответ читается из поля `token` (`streamer/internal/provider/finam.go:108`). Пустой токен и отсутствие секрета это ошибки (`streamer/internal/provider/finam.go:76`, `streamer/internal/provider/finam.go:111`). Токен кэшируется по паре `(base, secret)` на 10 минут (`streamer/internal/provider/finam.go:21`, `streamer/internal/provider/finam.go:86`), поэтому все символы одного подключения делят одну сессию, это закреплено тестом (`streamer/internal/provider/adapters_test.go:276`). Кэш сбрасывается на кадре ошибки (`streamer/internal/provider/finam.go:203`) и на ответе `401` (`streamer/internal/provider/finam.go:258`). Кадр подписки несёт `symbol`, `timeframe` и `token` (`streamer/internal/provider/finam.go:123`). Символ склеивается как `external_symbol@external_market`, если площадка задана (`streamer/internal/provider/finam.go:135`). Кадр с `bars` разбирает `timestamp` как RFC3339 и обрезает до минуты (`streamer/internal/provider/finam.go:161`, `streamer/internal/provider/finam.go:182`). `Closed` равен `is_closed` и не выставляется для снапшота формирующейся минуты (`streamer/internal/provider/finam.go:214`). Прикладной ping не нужен (`streamer/internal/provider/finam.go:68`). История это GET `/v1/instruments/<symbol>/bars` с `timeframe=TIME_FRAME_M1` и границами в формате `2006-01-02T15:04:05Z` (`streamer/internal/provider/finam.go:247-248`). Заголовок авторизации это `Authorization: Bearer <jwt>` (`streamer/internal/provider/finam.go:284`). История открывает сессию заново и повторяет запрос один раз после `401` (`streamer/internal/provider/finam.go:252`). Снапшот формирующейся минуты в историю не попадает (`streamer/internal/provider/finam.go:270`). Секрет и JWT вырезаются из текста ошибок (`streamer/internal/provider/finam.go:294`), это закреплено тестом (`streamer/internal/provider/history_test.go:278`).

Общий разбор чисел. Тип `decimal` принимает JSON-число, строку с числом и объект `{"value":...}` (`streamer/internal/provider/provider.go:70-97`). `NaN`, `Inf` и отрицательное число отклоняются ошибкой разбора (`streamer/internal/provider/provider.go:108-113`). `price` возвращает `ok = false` для пустого значения и для нуля (`streamer/internal/provider/provider.go:119`), `volume` возвращает ноль для пустого значения (`streamer/internal/provider/provider.go:126`). Тесты покрывают все формы и отказы (`streamer/internal/provider/adapters_test.go:234-243`, `streamer/internal/provider/adapters_test.go:264`). Миллисекунды переводятся в UTC (`streamer/internal/provider/provider.go:164`). Все адаптеры отдают `model.Bar` с полями `datetime`, `open`, `high`, `low`, `close`, `volume` (`streamer/internal/model/model.go:48-55`). Комментарий фиксирует совпадение JSON-полей с `market.Quote` в backend (`streamer/internal/model/model.go:47`).

Соединение и повторы. Рукопожатие WebSocket ограничено 10 секундами (`streamer/internal/provider/provider.go:57`). Штатный HTTP-клиент адаптеров имеет таймаут 30 секунд (`streamer/internal/provider/provider.go:61`). Ответ вне диапазона 2xx считается ошибкой с усечённым телом (`streamer/internal/provider/provider.go:224`). Поток закрывает сокет при отмене контекста через `context.AfterFunc` (`streamer/internal/provider/stream.go:126`), поэтому зависшее чтение не держит горутину после закрытия подписки, это закреплено тестом (`streamer/internal/provider/stream_test.go:101`). Дедлайн чтения равен `ReadWait`, по умолчанию 60 секунд (`streamer/internal/provider/stream.go:17`), и обновляется на каждом кадре и на каждом pong (`streamer/internal/provider/stream.go:130`, `streamer/internal/provider/stream.go:160`). Keep-alive кадр уходит каждые `PingEvery`, по умолчанию 15 секунд (`streamer/internal/provider/stream.go:18`, `streamer/internal/provider/stream.go:193`). Ошибка записи ping закрывает соединение (`streamer/internal/provider/stream.go:202`). Переподключение начинается с базовой паузы 1 секунда, умножает её на случайный коэффициент от 0.5 до 1.5 и удваивает базу до потолка 30 секунд (`streamer/internal/provider/stream.go:61`, `streamer/internal/provider/stream.go:87`, `streamer/internal/provider/stream.go:20`). Пауза сбрасывается, если соединение прожило минуту (`streamer/internal/provider/stream.go:68`). После подписки поток вызывает `OnOpen` (`streamer/internal/provider/stream.go:139`), приложение связывает его с догоном (`streamer/internal/app/app.go:249`). Неподдерживаемый `provider_code` логируется один раз на появление, поток и догон по нему не запускаются (`streamer/internal/app/app.go:189`, `streamer/internal/app/app.go:206`).

Пустой `HistoryURL` даёт ошибку в истории Hyperliquid и Bybit и в сессии Finam (`streamer/internal/provider/hyperliquid.go:146`, `streamer/internal/provider/bybit.go:126`, `streamer/internal/provider/finam.go:80`).

Догон пропусков. Горутина догона просыпается на старте подписки и на каждом открытии сокета (`streamer/internal/app/app.go:227`, `streamer/internal/app/app.go:249`). Начало пропуска это максимум из последней минуты в `quotes` и последней минуты в `live:bars`, плюс одна минута (`streamer/internal/app/reconcile.go:120-127`). Нижняя граница ограничена `min(GapLookback, Retention)`, поэтому окно не выходит за горизонт хранения (`streamer/internal/app/reconcile.go:116`). Если данных нет, начало равно этой нижней границе (`streamer/internal/app/reconcile.go:117`). История читается в диапазоне `[from, to)`, где `to` это начало текущей минуты (`streamer/internal/app/reconcile.go:115`). Полученные свечи пишутся только в `live:bars` (`streamer/internal/app/app.go:329`). Неудачный догон повторяется с паузой от 1 секунды до 30 секунд (`streamer/internal/app/app.go:294`, `streamer/internal/app/app.go:311`), повтор закреплён тестом (`streamer/internal/app/app_test.go:365`).

## 6. Семантика watch для backend

`streamer:watch` это hash, поле это символ каталога, значение это целые unix-секунды последнего продления (`streamer/internal/watch/watch.go:16`). Backend пишет метку, стример её только читает (`streamer/internal/watch/watch.go:1-3`). Формат значения закреплён тестом через `strconv.FormatInt(at.Unix(), 10)` (`streamer/internal/watch/watch_test.go:22`).

Стример считает символ активным, если его собственное текущее время строго меньше `mark + TTL` (`streamer/internal/watch/watch.go:34`). Метка ровно на границе TTL уже неактивна, это закреплено тестом (`streamer/internal/watch/watch_test.go:35`). Битое значение не роняет процесс, символ просто не попадает в активные (`streamer/internal/watch/watch.go:31`). Символы сортируются по алфавиту (`streamer/internal/watch/watch.go:38`).

Проверка идёт на каждом обходе цикла, по умолчанию раз в 2 секунды (`streamer/internal/app/app.go:181`, `streamer/internal/config/config.go:89`). Стример использует свои часы, а не время из Redis (`streamer/internal/app/app.go:181`). Часы backend и стримера не сверяются, допуска на расхождение в коде нет.

Backend обязан переписывать значение поля не реже TTL. При TTL 90 секунд (`streamer/internal/config/config.go:93`) шаг 30 секунд даёт запас 60 секунд до истечения. Код стримера этот шаг не задаёт, он задаёт только верхнюю границу интервала продления.

Если значение метки равно моменту её записи, максимальное время жизни потока после последней метки равно `TTL + Poll`. При умолчаниях это 92 секунды, потому что истечение обнаруживается только на очередном обходе (`streamer/internal/app/app.go:143`, `streamer/internal/app/app.go:181`).

Истечение метки обрабатывает `refresh`: символ исчезает из желаемого набора, поток останавливается, запись удаляется из карты в памяти (`streamer/internal/app/app.go:213`). `stop` отменяет и сокет, и догон (`streamer/internal/app/app.go:91`). Стример не удаляет поле из `streamer:watch` и не удаляет ключи `live:open` или `live:bars`. Поле остаётся в хэше, пока backend его не удалит. Последний снапшот в `live:open` живёт до истечения своего срока, 2 минуты для формирующейся минуты и 24 часа для закрытой.

Повторная метка после истечения создаёт новый объект подписки и заново запускает догон (`streamer/internal/app/app.go:221`, `streamer/internal/app/app.go:227`). Если биржа была закрыта по календарю, а метка осталась свежей, объект подписки сохраняется, и при открытии сессии сокет поднимается снова (`streamer/internal/app/reconcile.go:53`). Открытие сокета вызывает `OnOpen`, поэтому догон за пропущенные часы выполняется и в этом случае (`streamer/internal/app/app.go:249`).

## 7. Карта владения данными

| Объект | Писатель | Читатель | Основание |
|---|---|---|---|
| `exchanges` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:146` |
| `trading_sessions` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:173` |
| `special_sessions` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:199` |
| `market_holidays` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:230` |
| `providers` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/resolve.go:86` |
| `symbols` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/resolve.go:78` |
| `symbol_provider_mappings` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/resolve.go:80` |
| `provider_exchanges` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:113` |
| `provider_endpoints` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:116` |
| `provider_connections` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:127` |
| `provider_connection_secrets` | backend ожидаемо, шифрует backend | streamer | `streamer/internal/vault/vault.go:15`, `streamer/internal/vault/vault_test.go:22` |
| `quotes` | backend ожидаемо, кодом стримера не доказано | streamer | чтение `streamer/internal/providers/last_quote.go:25` |
| `streamer:watch` | backend | streamer | `streamer/internal/watch/watch.go:1-3` |
| `live:open:{symbol}` | streamer | backend ожидаемо | запись `streamer/internal/pipeline/pipeline.go:57`, формат `streamer/internal/model/model.go:57` |
| `live:bars:{symbol}:1min` | streamer | streamer, backend ожидаемо | запись `streamer/internal/pipeline/pipeline.go:125`, чтение `streamer/internal/pipeline/pipeline.go:92` |
| `live:progress` | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |
| `live:state` | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |
| лидерский ключ, аренда | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |

## 8. Неизвестно

Код `streamer/` не даёт ответа на перечисленные вопросы. Каждый пункт важен для совместного использования схемы, Redis и формата секретов.

1. Полный DDL таблиц. Тесты стримера накатывают миграции `sql/backend/*.sql`, поэтому схема определена там, а не в `streamer/` (`streamer/internal/providers/helpers_test.go:182`). Типы, `NOT NULL`, значения по умолчанию, индексы, внешние ключи и уникальные ограничения из `streamer/` не выводятся.
2. Кто и когда пишет справочники `exchanges`, `trading_sessions`, `special_sessions`, `market_holidays`. В `streamer/` есть только чтение (`streamer/internal/calendar/calendar.go:146`).
3. Кто и когда пишет `providers`, `symbols`, `symbol_provider_mappings`, `provider_exchanges`, `provider_endpoints`, `provider_connections`. В `streamer/` есть только чтение (`streamer/internal/providers/resolve.go:30`, `streamer/internal/providers/routes.go:35`).
4. Формат записи `quotes`. Неизвестны `INSERT ... ON CONFLICT`, набор колонок OHLCV, транзакционность, источник данных и набор хранимых таймфреймов. Стример читает только `interval = '1min'` (`streamer/internal/providers/last_quote.go:28`).
5. Кто читает `live:open` и `live:bars` кроме стримера, с какой частотой, и удаляет ли backend эти ключи. В `streamer/` запись есть, чтения `live:open` нет, чтение `live:bars` ограничено `LastBar` (`streamer/internal/pipeline/pipeline.go:92`).
6. Существуют ли `live:progress`, `live:state` и лидерские ключи в других сервисах. В `streamer/` они не встречаются.
7. Шаг SSE-цикла backend. Из кода стримера выводится только требование к интервалу продления, меньшему TTL (`streamer/internal/watch/watch.go:34`).
8. Политика ротации мастер-ключа. Стример принимает только `key_version = 1` (`streamer/internal/vault/vault.go:16`, `streamer/internal/vault/vault.go:43`). Кода ротации и хранения нескольких версий нет.
9. Набор шифруемых полей. Стример расшифровывает все строки `provider_connection_secrets` и не задаёт их перечень (`streamer/internal/providers/routes.go:93`). Известен только потребитель `token` у Finam (`streamer/internal/provider/finam.go:75`).
10. Уникальность nonce и её проверка на стороне записи. Стример nonce не генерирует и не проверяет (`streamer/internal/vault/vault.go:46`). Есть ли ограничение на уникальность nonce в схеме, из `streamer/` не выводится.
11. Production-адреса провайдеров. Код берёт их из `provider_endpoints` (`streamer/internal/providers/routes.go:116`). Значения тестовой фикстуры не доказывают production-данные (`streamer/internal/providers/helpers_test.go:54`).
12. Поведение при нескольких репликах streamer. В коде нет координации, блокировок и лидерских ключей (`streamer/internal/pipeline/pipeline.go:57`, `streamer/internal/pipeline/pipeline.go:125`). Если реплики используют одну базу Redis, они будут писать одни ключи без согласования.
13. Ограничения на символы и коды бирж. Стример сравнивает строки точно и не валидирует регистр или допустимые символы (`streamer/internal/providers/resolve.go:88`). Ограничения каталога неизвестны.
14. Часовой пояс сессии PostgreSQL и значения колонок `timestamptz` за пределами UTC. Стример читает `time.Time` и приводит результат к UTC (`streamer/internal/providers/last_quote.go:22`). Настройки сервера и данные других писателей неизвестны.
15. Судьба `live:open` после остановки потока. Стример пишет снапшот только из обработчика тика провайдера (`streamer/internal/app/app.go:281`, `streamer/internal/pipeline/pipeline.go:46`). Финальный `closed = true` при закрытии потока или истечении watch не пишется. Формирующийся снапшот исчезает через `FormingTTL`, закрытый через `ClosedTTL`, но синтезирует ли backend закрытие минуты, неизвестно.
