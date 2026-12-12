# Контракт streamer

Документ описывает межсервисный контракт сервиса `streamer/`: конфигурацию, обращения к PostgreSQL, ключи Redis, формат шифрования секретов, провайдеров котировок и семантику подписок. Источник только `streamer/` на коммите `7417356`. Каталоги `backend/`, `dashboard/` и `sql/` не использовались. Каждое утверждение несёт ссылку `путь:строка`. Вопросы, на которые код не отвечает, собраны в разделе 8.

## 1. Конфигурация

Все настройки читает `FromEnv` один раз при старте (`streamer/internal/config/config.go:61`). Умолчания заданы в коде.

| Переменная | По умолчанию | Где читается | Смысл |
|---|---|---|---|
| `DB_HOST` | `localhost` | `streamer/internal/config/config.go:103` | хост PostgreSQL |
| `DB_PORT` | `5432` | `streamer/internal/config/config.go:62` | порт PostgreSQL |
| `DB_USER` | `worker` | `streamer/internal/config/config.go:105` | пользователь PostgreSQL |
| `DB_PASSWORD` | пустая строка | `streamer/internal/config/config.go:106` | пароль PostgreSQL |
| `DB_DATABASE` | `mydatabase` | `streamer/internal/config/config.go:107` | имя базы |
| `DB_SCHEMA` | `backtestthis` | `streamer/internal/config/config.go:66` | схема, подставляется в `search_path` |
| `REDIS_HOST` | `localhost` | `streamer/internal/config/config.go:111` | хост Redis |
| `REDIS_PORT` | `6379` | `streamer/internal/config/config.go:70` | порт Redis |
| `REDIS_PASSWORD` | пустая строка | `streamer/internal/config/config.go:113` | пароль Redis |
| `REDIS_DB` | `0` | `streamer/internal/config/config.go:74` | номер базы Redis |
| `PROVIDER_SECRETS_KEY` | нет, обязательна | `streamer/internal/config/config.go:81`, `streamer/internal/vault/vault.go:27` | мастер-ключ vault в base64, ровно 32 байта после декодирования |
| `STREAMER_LISTEN_ADDR` | `0.0.0.0:8090` | `streamer/internal/config/config.go:85` | адрес HTTP-пробы живости |
| `STREAMER_POLL_SECONDS` | `2` | `streamer/internal/config/config.go:89` | период опроса подписок |
| `STREAMER_WATCH_TTL_SECONDS` | `90` | `streamer/internal/config/config.go:93` | срок жизни метки `streamer:watch` |
| `STREAMER_GAP_LOOKBACK_SECONDS` | `86400` | `streamer/internal/config/config.go:97` | глубина догона при отсутствии данных |

Все три переменные `STREAMER_*_SECONDS` читаются как целое число секунд (`streamer/internal/config/config.go:89`).

Строковые значения БД и Redis `str` возвращает без обрезки пробелов (`streamer/internal/config/config.go:124`). `PROVIDER_SECRETS_KEY` обрезается по краям (`streamer/internal/config/config.go:81`). Целое значение разбирается после `TrimSpace` (`streamer/internal/config/config.go:136`).

Проверки при старте:

- `seconds` требует значение больше нуля (`streamer/internal/config/config.go:143`).
- `port` требует диапазон 1..65535 (`streamer/internal/config/config.go:154`).
- `schemaIdent` требует непустой идентификатор из латинских букв, цифр и подчёркивания (`streamer/internal/config/config.go:173`).
- `addr` требует строку, которую разбирает `net.SplitHostPort` (`streamer/internal/config/config.go:165`).
- Отрицательный `REDIS_DB` отклоняется (`streamer/internal/config/config.go:78`).
- Пустой `PROVIDER_SECRETS_KEY` отклоняется (`streamer/internal/config/config.go:82`).

DSN собирается как `postgres://user:password@host:port/database`, без `sslmode` и других параметров (`streamer/internal/config/config.go:37`). Схема попадает в `search_path` через `RuntimeParams` пула (`streamer/cmd/streamer/main.go:50`), поэтому все SQL-запросы обращаются к таблицам без квалификатора схемы (`streamer/internal/calendar/calendar.go:139`). Redis-клиент получает адрес `host:port`, пароль и номер базы (`streamer/cmd/streamer/main.go:60`).

Сервис завершается с кодом 1 при ошибке на старте (`streamer/cmd/streamer/main.go:29`). Источники ошибки: `FromEnv`, разбор ключа vault, `pgxpool`, `Ping` PostgreSQL, `Ping` Redis, загрузка календаря и загрузка маршрутов провайдеров (`streamer/cmd/streamer/main.go:34`, `streamer/cmd/streamer/main.go:38`, `streamer/cmd/streamer/main.go:51`, `streamer/cmd/streamer/main.go:56`, `streamer/cmd/streamer/main.go:66`, `streamer/internal/app/app.go:68`, `streamer/internal/app/app.go:74`).

Проба живости отвечает `200` и телом `ok` на `GET /health` (`streamer/internal/health/health.go:23`). Проба не проверяет PostgreSQL или Redis, обработчик отвечает `200` всегда (`streamer/internal/health/health.go:23-26`). HTTP-сервер получает `ReadHeaderTimeout` 5 секунд (`streamer/internal/health/health.go:33`). Порт пробы задаёт `STREAMER_LISTEN_ADDR` (`streamer/cmd/streamer/main.go:70`), в образе объявлен порт 8090 (`streamer/cmd/streamer/Dockerfile:12`).

Цикл работы выполняет `refresh` сразу при старте и затем на каждом тике `STREAMER_POLL_SECONDS` (`streamer/internal/app/app.go:81`). Ошибка `refresh` только логируется, цикл продолжается (`streamer/internal/app/app.go:84`). Календарь и маршруты провайдеров загружаются один раз при старте и не перечитываются (`streamer/internal/app/app.go:68`, `streamer/internal/app/app.go:74`). Изменения в этих таблицах требуют перезапуска сервиса.

## 2. Контракт PostgreSQL

Стример только читает PostgreSQL. Все обращения к пулу в рабочем коде перечислены здесь: `pool.Ping` на старте (`streamer/cmd/streamer/main.go:56`), четыре запроса календаря (`streamer/internal/calendar/calendar.go:139`, `streamer/internal/calendar/calendar.go:166`, `streamer/internal/calendar/calendar.go:188`, `streamer/internal/calendar/calendar.go:217`), запрос маршрутов (`streamer/internal/providers/routes.go:40`), запрос инструментов (`streamer/internal/providers/resolve.go:27`) и запрос последней минуты (`streamer/internal/providers/last_quote.go:15`). Ни одного `INSERT`, `UPDATE` или `DELETE` в рабочем коде нет.

| Таблица | Колонки в запросе | Где |
|---|---|---|
| `exchanges` | `code`, `timezone`, `is_24_7` | `streamer/internal/calendar/calendar.go:139` |
| `trading_sessions` | `exchange_code`, `weekday`, `start_time`, `end_time` | `streamer/internal/calendar/calendar.go:166` |
| `special_sessions` | `exchange_code`, `session_date`, `start_time`, `end_time`, `is_closed` | `streamer/internal/calendar/calendar.go:188` |
| `market_holidays` | `exchange_code`, `holiday_date` | `streamer/internal/calendar/calendar.go:217` |
| `symbols` | `id`, `exchange_code`, `symbol`, `is_active` | `streamer/internal/providers/resolve.go:68` |
| `symbol_provider_mappings` | `symbol_id`, `provider_code`, `external_symbol`, `external_market`, `is_active`, `valid_from`, `valid_to` | `streamer/internal/providers/resolve.go:68-74` |
| `provider_exchanges` | `exchange_code`, `channel`, `provider_code`, `priority` | `streamer/internal/providers/routes.go:126-129` |
| `provider_endpoints` | `provider_code`, `channel`, `protocol`, `url`, `is_active` | `streamer/internal/providers/routes.go:137-140` |
| `provider_connections` | `id`, `provider_code`, `user_id`, `label`, `settings`, `is_active` | `streamer/internal/providers/routes.go:133-142` |
| `provider_connection_secrets` | `connection_id`, `field_key`, `key_version`, `nonce`, `ciphertext` | `streamer/internal/providers/routes.go:148-150` |
| `quotes` | `symbol_id`, `interval`, `datetime` | `streamer/internal/providers/last_quote.go:25-28` |

Таблицу `providers` стример не читает. Она встречается только в тестовой схеме (`streamer/internal/providers/helpers_test.go:22`).

### 2.1 Календарь бирж

`exchanges` задаёт код биржи, часовой пояс и признак круглосуточной работы (`streamer/internal/calendar/calendar.go:139`). Часовой пояс разбирает `time.LoadLocation`, ошибка разбора останавливает сервис (`streamer/internal/calendar/calendar.go:150-153`). Биржа с `is_24_7 = true` считается открытой всегда (`streamer/internal/calendar/calendar.go:63`). Неизвестный код биржи считается закрытым (`streamer/internal/calendar/calendar.go:59`).

`trading_sessions` задаёт недельную сетку. `weekday` трактуется как день недели ISO, понедельник 1, воскресенье 7 (`streamer/internal/calendar/calendar.go:129`). Время начала и конца читается как `pgtype.Time` и переводится в длительность по микросекундам (`streamer/internal/calendar/calendar.go:134`). Несколько строк на один день недели складываются в список окон (`streamer/internal/calendar/calendar.go:182`). Строка с неизвестным `exchange_code` пропускается (`streamer/internal/calendar/calendar.go:178`).

`special_sessions` перекрывает недельную сетку на конкретную дату (`streamer/internal/calendar/calendar.go:84-92`). Праздник из `market_holidays` имеет приоритет над особым днём и закрывает дату (`streamer/internal/calendar/calendar.go:84-92`). `is_closed` объединяется по строкам через логическое ИЛИ (`streamer/internal/calendar/calendar.go:207`). Код допускает NULL в `start_time` и `end_time`, окно добавляется только при `Valid` у обоих значений (`streamer/internal/calendar/calendar.go:196`, `streamer/internal/calendar/calendar.go:208`). Строки с неизвестным `exchange_code` пропускаются (`streamer/internal/calendar/calendar.go:201`, `streamer/internal/calendar/calendar.go:228`).

Дата осматривается в часовом поясе биржи (`streamer/internal/calendar/calendar.go:66`). Сессия, переходящая через полночь, учитывается по окну предыдущего дня (`streamer/internal/calendar/calendar.go:73`, `streamer/internal/calendar/calendar.go:112`). Неизвестная биржа закрыта (`streamer/internal/calendar/calendar.go:59-62`), поэтому поток по ней не открывается (`streamer/internal/app/app.go:146`).

### 2.2 symbols и symbol_provider_mappings

Стример сопоставляет символ каталога с маршрутом провайдера одним запросом (`streamer/internal/providers/resolve.go:67`). Условия отбора:

- символ активен (`s.is_active`) и его `symbol` точно равен одному из значений массива `$1` (`streamer/internal/providers/resolve.go:75`).
- маппинг активен, `valid_to IS NULL`, а `valid_from` пуст или не позже `CURRENT_DATE` (`streamer/internal/providers/resolve.go:72`).
- провайдер маппинга должен совпасть с провайдером маршрута для той же биржи, иначе подписка пропускается (`streamer/internal/providers/resolve.go:45-48`).
- `external_market` может быть NULL, тогда `Subscription.ExternalMarket` остаётся пустой строкой (`streamer/internal/providers/resolve.go:41`, `streamer/internal/providers/resolve.go:56`).

Запрос возвращает по строке на каждый активный маппинг (`streamer/internal/providers/resolve.go:68`). `ORDER BY` содержит только `s.symbol` (`streamer/internal/providers/resolve.go:77`). Если у символа несколько активных маппингов, `refresh` схлопывает подписки в карту по символу и оставляет последнюю (`streamer/internal/app/app.go:106-109`). Порядок строк внутри одного символа запрос не задаёт, поэтому выбор маппинга в этом случае не определён.

### 2.3 Маршруты провайдеров

Запрос выбирает по одному провайдеру на биржу, первый по возрастанию `priority` (`streamer/internal/providers/routes.go:126`, `streamer/internal/providers/routes.go:144`). Канал `quotes` должен иметь активную строку в `provider_endpoints`, иначе провайдер не попадает в выборку (`streamer/internal/providers/routes.go:137`). Адрес истории берётся из активной строки канала `history` того же провайдера (`streamer/internal/providers/routes.go:139`). Если строки истории нет, `HistoryURL` остаётся пустой строкой (`streamer/internal/providers/routes.go:76`). Колонка `protocol` читается в `QuoteRoute.Protocol` (`streamer/internal/providers/routes.go:130`, `streamer/internal/providers/routes.go:73`), но нигде не проверяется: стример всегда открывает WebSocket по `url` (`streamer/internal/provider/stream.go:58`).

Служебное подключение присоединяется только при `user_id IS NULL` и `is_active` (`streamer/internal/providers/routes.go:141`). Если подключения нет, `QuoteRoute.Connection` остаётся nil, и публичные адаптеры работают без секретов (`streamer/internal/providers/routes.go:84-86`, `streamer/internal/provider/hyperliquid.go:33`). `settings` сканируется в `[]byte` (`streamer/internal/providers/routes.go:57`) и разбирается как JSON-объект в `map[string]string` (`streamer/internal/providers/routes.go:97`). Объект с нестроковыми значениями вызовет ошибку разбора и остановит старт сервиса (`streamer/internal/providers/routes.go:98`, `streamer/internal/app/app.go:74`).

`provider_connection_secrets` присоединяется слева по `connection_id` (`streamer/internal/providers/routes.go:150`) и упорядочивается по `field_key` (`streamer/internal/providers/routes.go:151`). Строка без секрета допустима (`streamer/internal/providers/routes.go:106`). Если `field_key` есть, а `key_version` NULL, загрузка завершается ошибкой (`streamer/internal/providers/routes.go:109`). Секреты расшифровываются в `Connection.Secrets` по ключу `field_key` (`streamer/internal/providers/routes.go:116`). Формат шифрования описан в разделе 4.

### 2.4 quotes

Стример читает из `quotes` только время последней минутной свечи (`streamer/internal/providers/last_quote.go:25`):

```
SELECT max(q.datetime)
FROM quotes q
JOIN symbols s ON s.id = q.symbol_id
WHERE s.symbol = $1 AND q."interval" = '1min'
```

Используются колонки `quotes.symbol_id`, `quotes."interval"`, `quotes.datetime` (`streamer/internal/providers/last_quote.go:25`). Свеча привязывается к символу через `symbols.id`, а тикер каталога приходит текстом (`streamer/internal/providers/last_quote.go:27`). Учитывается только `interval = '1min'` (`streamer/internal/providers/last_quote.go:28`). Другие значения `interval` запрос игнорирует. В тестовой фикстуре есть строка `1D`, и она в результат не попадает (`streamer/internal/providers/helpers_test.go:120-122`).

Если строк нет, `max` возвращает NULL, скан идёт в `*time.Time` и функция возвращает `ok = false` (`streamer/internal/providers/last_quote.go:14`, `streamer/internal/providers/last_quote.go:18`). Иначе время приводится к UTC (`streamer/internal/providers/last_quote.go:21`).

Стример не пишет `quotes`. Формат записи строк, включая возможный `INSERT ... ON CONFLICT`, из `streamer/` не выводится. Ответственный за запись и полный набор колонок таблицы перечислены в разделе 8.

### 2.5 Нормализация

Стример не меняет регистр, не обрезает пробелы и не преобразует суффиксы. Все сопоставления идут по точному равенству строк.

| Что сопоставляется | Правило | Где |
|---|---|---|
| поле хэша `streamer:watch` и `symbols.symbol` | точное равенство через `= ANY($1)` | `streamer/internal/providers/resolve.go:76` |
| `symbols.exchange_code` и `exchanges.code` | точное равенство ключа карты | `streamer/internal/calendar/calendar.go:59` |
| `symbol_provider_mappings.provider_code` и провайдер маршрута | точное равенство | `streamer/internal/providers/resolve.go:46` |
| `provider_code` и адаптер | точное совпадение с `hyperliquid`, `bybit` или `finam` | `streamer/internal/app/app.go:247` |
| `external_symbol` и имя у провайдера | регистр не меняется; Bybit добавляет префикс `kline.1.` | `streamer/internal/provider/hyperliquid.go:43`, `streamer/internal/provider/bybit.go:44` |
| `external_symbol` и `external_market` у Finam | склейка через `@`, если площадка задана | `streamer/internal/provider/finam.go:89` |
| символ каталога и ключ Redis | конкатенация без преобразования | `streamer/internal/model/model.go:66` |

## 3. Контракт Redis

Стример использует один клиент Redis с адресом, паролем и номером базы из конфигурации (`streamer/cmd/streamer/main.go:60`). Ключей с TTL стример не создаёт. `Set` вызывается с нулевым сроком (`streamer/internal/pipeline/pipeline.go:43`), вызовов `EXPIRE` в рабочем коде нет.

| Ключ | Тип | Кто пишет | Кто читает | TTL | Где |
|---|---|---|---|---|---|
| `streamer:watch` | hash, поле это символ, значение это unix-секунды | backend | streamer | логический, из `STREAMER_WATCH_TTL_SECONDS` | запись `streamer/internal/watch/watch.go:1-2`, чтение `streamer/internal/watch/watch.go:24`, срок `streamer/internal/config/config.go:93` |
| `live:open:{symbol}` | string, JSON `OpenSnapshot` | streamer | backend ожидаемо | нет | запись `streamer/internal/pipeline/pipeline.go:43`, формат для backend `streamer/internal/model/model.go:57` |
| `live:bars:{symbol}:1min` | sorted set, member это JSON `Bar`, score это unix-секунды начала минуты | streamer | streamer и backend ожидаемо | нет, окно подрезается по времени | запись `streamer/internal/pipeline/pipeline.go:61`, чтение `streamer/internal/pipeline/pipeline.go:73`, подрезка `streamer/internal/pipeline/pipeline.go:64` |

Других ключей нет. Поиск строковых литералов `live:` по рабочему коду даёт только два формата (`streamer/internal/model/model.go:67`, `streamer/internal/model/model.go:72`). Единственные команды Redis в рабочем коде это `Ping`, `Set`, `ZAdd`, `ZRemRangeByScore`, `ZRevRangeWithScores` и `HGetAll` (`streamer/cmd/streamer/main.go:66`, `streamer/internal/pipeline/pipeline.go:43`, `streamer/internal/pipeline/pipeline.go:61`, `streamer/internal/pipeline/pipeline.go:65`, `streamer/internal/pipeline/pipeline.go:73`, `streamer/internal/watch/watch.go:24`). Ключей `live:progress`, `live:state`, лидерских ключей и аренды в коде нет.

### 3.1 live:open:{symbol}

Ключ формируется как `"live:open:" + symbol` (`streamer/internal/model/model.go:66-67`). Значение это JSON объекта `OpenSnapshot` (`streamer/internal/model/model.go:59`):

```
{"bar":{"datetime":"2026-12-03T10:17:00Z","open":10,"high":12,"low":9,"close":11,"volume":10},"updated_at":"2026-12-03T10:17:43Z","closed":true}
```

Имена полей заданы тегами структуры (`streamer/internal/model/model.go:48-63`) и закреплены тестом побайтового совпадения (`streamer/internal/model/model_test.go:74-75`).

Время кодируется через `Stamp` в UTC с литералом `Z` и точностью до секунды. Дробная часть отбрасывается (`streamer/internal/model/model.go:23-24`). Тест фиксирует потерю миллисекунд: `10:17:43.999` даёт `"2026-12-03T10:17:43Z"` (`streamer/internal/model/model_test.go:44`). Разбор принимает RFC3339, в том числе со смещением (`streamer/internal/model/model.go:33`).

`updated_at` это время записи снапшота на часах стримера (`streamer/internal/pipeline/pipeline.go:36`). `closed = true` означает, что минута закрыта и та же свеча должна попасть в `live:bars` (`streamer/internal/pipeline/pipeline.go:46`). Первый тик следующей минуты перезаписывает снапшот значением `closed = false` (`streamer/internal/pipeline/pipeline.go:34-43`).

Запись идёт на каждый тик провайдера и перезаписывает значение (`streamer/internal/pipeline/pipeline.go:43`). Ключ не удаляется при закрытии потока и не получает TTL. При закрытой минуте порядок такой: сначала `Set` в `live:open`, затем `ZAdd` в `live:bars` (`streamer/internal/pipeline/pipeline.go:43`, `streamer/internal/pipeline/pipeline.go:49`). Читатель может увидеть `closed = true` до появления свечи в sorted set.

### 3.2 live:bars:{symbol}:1min

Ключ формируется как `"live:bars:" + symbol + ":1min"` (`streamer/internal/model/model.go:71-72`). Member это JSON `Bar` с полями `datetime`, `open`, `high`, `low`, `close`, `volume` (`streamer/internal/model/model.go:48-55`). Score это unix-секунды `bar.Datetime` (`streamer/internal/pipeline/pipeline.go:60`). `datetime` это начало минуты, провайдерский адаптер приводит его к UTC (`streamer/internal/model/model.go:76`).

Запись делает `ZAdd` без флагов (`streamer/internal/pipeline/pipeline.go:61`). Повторная вставка того же JSON обновляет score и не создаёт второй member. Тест проверяет один member после двух одинаковых `Push` (`streamer/internal/pipeline/pipeline_test.go:57`, `streamer/internal/pipeline/pipeline_test.go:67`). Разные JSON на одну минуту дадут два member с одинаковым score, дедупликации по времени в коде нет (`streamer/internal/pipeline/pipeline.go:54-61`).

Окно подрезается на каждом `Append`: удаляются score от `-inf` до `now - 24h` включительно (`streamer/internal/pipeline/pipeline.go:64-65`). Граница `ZRemRangeByScore` включает верхнюю границу, поэтому свеча ровно на 24 часа старше момента подрезки удаляется. Константа хранения 24 часа (`streamer/internal/pipeline/pipeline.go:18`). TTL на ключ не ставится, поэтому без новых `Append` старые member остаются дольше 24 часов.

`LastBar` читает только member с максимальным score и возвращает `time.Unix(score)` в UTC, содержимое JSON не разбирает (`streamer/internal/pipeline/pipeline.go:73`, `streamer/internal/pipeline/pipeline.go:80`).

### 3.3 streamer:watch

Ключ объявлен константой `streamer:watch` (`streamer/internal/watch/watch.go:17`). Тип hash, поле это символ, значение это целые unix-секунды (`streamer/internal/watch/watch.go:16`). Чтение делает `HGetAll` (`streamer/internal/watch/watch.go:24`). Значение разбирает `strconv.ParseInt` по основанию 10 и 64 битам (`streamer/internal/watch/watch.go:30`). Нечисловое значение пропускается без ошибки (`streamer/internal/watch/watch.go:31`).

Стример этот ключ не пишет и не удаляет. Запись и продление выполняет backend, это сказано в комментарии пакета (`streamer/internal/watch/watch.go:1-2`). Семантика свежести и истечения описана в разделе 6.

## 4. Шифрование секретов (vault)

Мастер-ключ приходит в `PROVIDER_SECRETS_KEY`. Значение обрезается по краям (`streamer/internal/config/config.go:81`), декодируется как стандартный base64 (`streamer/internal/vault/vault.go:26`) и должно дать ровно 32 байта (`streamer/internal/vault/vault.go:27`). Иначе сервис не стартует (`streamer/cmd/streamer/main.go:38-41`). Тест проверяет отказ для не-base64 и для 16-байтового ключа (`streamer/internal/vault/vault_test.go:89`).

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

Стример читает nonce и ciphertext из отдельных колонок `nonce` и `ciphertext` (`streamer/internal/providers/routes.go:148`). В тестовой схеме это `bytea`, в base64 они не кодируются (`streamer/internal/providers/helpers_test.go:49-55`). Тег GCM входит в `ciphertext`, потому что его возвращает `Seal` (`streamer/internal/vault/vault_test.go:37`). Открытый текст это строка, результат `Open` приводится к `string` (`streamer/internal/vault/vault.go:50`).

Шифрует только backend, стример только расшифровывает. Комментарий называет версию ключа такой же, как в backend (`streamer/internal/vault/vault.go:15`), а тестовый помощник `seal` повторяет формат backend (`streamer/internal/vault/vault_test.go:22`). Вызов ровно один: `LoadQuotes` передаёт в `Open` идентификатор подключения, `field_key`, `key_version`, `nonce` и `ciphertext` из строки `provider_connection_secrets` (`streamer/internal/providers/routes.go:112`). Ошибка расшифровки останавливает загрузку маршрутов и старт сервиса (`streamer/internal/providers/routes.go:113`, `streamer/internal/app/app.go:74`).

Код стримера не перечисляет, какие поля зашифрованы. Он расшифровывает все строки секретов подключения и кладёт их в `Connection.Secrets` под ключом `field_key` (`streamer/internal/providers/routes.go:116`). Единственный потребитель в стримере это Finam, который читает `token` (`streamer/internal/provider/finam.go:52`). Поле `account` есть только в тестовой фикстуре, рабочий код его не читает (`streamer/internal/providers/routes_test.go:56`).

## 5. Провайдеры котировок

Поиск по рабочему коду не находит литералов `http://` или `wss://`. Адрес WebSocket берётся из `provider_endpoints.url` для канала `quotes` (`streamer/internal/providers/routes.go:130`, `streamer/internal/providers/routes.go:137`). Адрес REST для истории берётся из активной строки канала `history` (`streamer/internal/providers/routes.go:139`). Переопределений через переменные окружения нет, `FromEnv` читает только переменные из раздела 1 (`streamer/internal/config/config.go:61`). Тестовая фикстура содержит примеры адресов (`streamer/internal/providers/helpers_test.go:88-96`), но код их не задаёт.

| Провайдер | Авторизация | Кадр подписки | Закрытие свечи | История |
|---|---|---|---|---|
| `hyperliquid` | публичный канал, заголовков нет (`streamer/internal/provider/hyperliquid.go:33`) | `{"method":"subscribe","subscription":{"coin":<external_symbol>,"interval":"1m","type":"candle"}}` (`streamer/internal/provider/hyperliquid.go:38`) | `T <= now` в миллисекундах (`streamer/internal/provider/hyperliquid.go:89`) | POST на `HistoryURL`, тело `candleSnapshot` (`streamer/internal/provider/hyperliquid.go:100`) |
| `bybit` | публичный канал, заголовков нет (`streamer/internal/provider/bybit.go:36`) | `{"op":"subscribe","args":["kline.1.<external_symbol>"]}` (`streamer/internal/provider/bybit.go:44`) | поле `confirm` (`streamer/internal/provider/bybit.go:86`) | GET `<HistoryURL>/v5/market/kline`, страницы по 1000 (`streamer/internal/provider/bybit.go:118`) |
| `finam` | JWT-сессия по секрету `token` (`streamer/internal/provider/finam.go:37`) | `action: subscribe`, `symbol`, `timeframe: TIME_FRAME_M1`, `token` (`streamer/internal/provider/finam.go:74`) | поле `is_closed` (`streamer/internal/provider/finam.go:136`) | GET `/v1/instruments/<symbol>/bars` с Bearer (`streamer/internal/provider/finam.go:158`) |

Детали Hyperliquid. `Connect` возвращает `nil` (`streamer/internal/provider/hyperliquid.go:33`). Кадр подписки собирается из `ExternalSymbol` и интервала `1m` (`streamer/internal/provider/hyperliquid.go:38`). Прикладной ping не нужен (`streamer/internal/provider/hyperliquid.go:50`). Кадр `candle` разбирается из полей `t`, `T`, `o`, `h`, `l`, `c`, `v` (`streamer/internal/provider/hyperliquid.go:57-65`). `datetime` берётся из `t`, это начало минуты (`streamer/internal/provider/hyperliquid.go:69`). `Closed` вычисляется как `T <= time.Now().UnixMilli()` (`streamer/internal/provider/hyperliquid.go:89`). История это POST на `HistoryURL` с типом `candleSnapshot`, монетой, интервалом `1m`, `startTime` и `endTime` в миллисекундах (`streamer/internal/provider/hyperliquid.go:100`). Ответ фильтруется в полуоткрытый диапазон `[from, to)` и сортируется (`streamer/internal/provider/hyperliquid.go:115`, `streamer/internal/provider/hyperliquid.go:120`).

Детали Bybit. `Connect` возвращает `nil` (`streamer/internal/provider/bybit.go:36`). Подписка это `kline.1.<external_symbol>` (`streamer/internal/provider/bybit.go:44`). Прикладной ping это `{"op":"ping"}` (`streamer/internal/provider/bybit.go:49`). Кадр с topic с префиксом `kline.` разбирается в массив свечей с полями `start`, `open`, `high`, `low`, `close`, `volume`, `confirm` (`streamer/internal/provider/bybit.go:56`, `streamer/internal/provider/bybit.go:72`). `Closed` равен `confirm` (`streamer/internal/provider/bybit.go:86`). История идёт страницами: `category=linear`, `interval=1`, `limit=1000`, `start` и `end` в миллисекундах (`streamer/internal/provider/bybit.go:111`). Пагинация прекращается при странице меньше 1000 строк или при отсутствии прогресса по самой старой свече (`streamer/internal/provider/bybit.go:138`). Ответ сортируется по времени (`streamer/internal/provider/bybit.go:143`).

Детали Finam. `Connect` открывает JWT-сессию и сохраняет токен в адаптере (`streamer/internal/provider/finam.go:37`). Сессия это POST на `<HistoryURL>/v1/sessions` с телом `{"secret": token}`. Ответ читается из поля `token` (`streamer/internal/provider/finam.go:63`). Пустой токен и отсутствие секрета это ошибки (`streamer/internal/provider/finam.go:53`, `streamer/internal/provider/finam.go:67`). Кадр подписки несёт `symbol`, `timeframe` и `token` (`streamer/internal/provider/finam.go:74`). Символ склеивается как `external_symbol@external_market`, если площадка задана (`streamer/internal/provider/finam.go:89`). Кадр с `bars` разбирает `timestamp` как RFC3339 и обрезает до минуты (`streamer/internal/provider/finam.go:109`, `streamer/internal/provider/finam.go:115`). `Closed` равен `is_closed` (`streamer/internal/provider/finam.go:136`). Прикладной ping не нужен (`streamer/internal/provider/finam.go:86`). История это GET `/v1/instruments/<symbol>/bars` с `timeframe=TIME_FRAME_M1`, границами в формате `2006-01-02T15:04:05Z` и заголовком `Authorization: Bearer <jwt>` (`streamer/internal/provider/finam.go:152`, `streamer/internal/provider/finam.go:158`). История открывает сессию заново (`streamer/internal/provider/finam.go:147`), а не переиспользует токен потока.

Общий разбор чисел. Тип `num` принимает JSON-число или строку с числом (`streamer/internal/provider/provider.go:54-68`). Миллисекунды переводятся в UTC (`streamer/internal/provider/provider.go:70`). Все адаптеры отдают `model.Bar` с полями `datetime`, `open`, `high`, `low`, `close`, `volume` (`streamer/internal/model/model.go:48-55`). Комментарий фиксирует совпадение JSON-полей с `market.Quote` в backend (`streamer/internal/model/model.go:47`).

Соединение и повторы. Рукопожатие WebSocket ограничено 10 секундами (`streamer/internal/provider/provider.go:50`). После подписки стример пишет keep-alive кадр каждые 20 секунд, если адаптер его задаёт (`streamer/internal/provider/stream.go:95`). При переподключении `Connect` вызывается заново (`streamer/internal/provider/stream.go:53-55`), поэтому Finam открывает новую JWT-сессию (`streamer/internal/provider/finam.go:37`). Переподключение идёт с паузой 1 секунда, удвоением до порога 30 секунд и сбросом после соединения дольше минуты (`streamer/internal/provider/stream.go:31`, `streamer/internal/provider/stream.go:38`, `streamer/internal/provider/stream.go:47`). Фактический максимум паузы 32 секунды, потому что удвоение выполняется после проверки `< 30s` (`streamer/internal/provider/stream.go:47`).

HTTP-клиент по умолчанию это `http.DefaultClient` без таймаута (`streamer/internal/provider/hyperliquid.go:22`, `streamer/internal/provider/bybit.go:25`, `streamer/internal/provider/finam.go:26`). Ответ вне диапазона 2xx считается ошибкой (`streamer/internal/provider/provider.go:108`). Ошибка истории прерывает догон и логируется (`streamer/internal/app/app.go:210-213`). Неподдерживаемый `provider_code` логируется, поток и догон по нему не запускаются (`streamer/internal/app/app.go:127-131`).

Пустой `HistoryURL` даёт ошибку в истории Hyperliquid и Bybit и в сессии Finam (`streamer/internal/provider/hyperliquid.go:95-97`, `streamer/internal/provider/bybit.go:103-105`, `streamer/internal/provider/finam.go:56-58`).

Догон пропусков. Перед первым потоком по символу стример вычисляет начало пропуска как максимум из последней минуты в `quotes` и последней минуты в `live:bars`, плюс одна минута (`streamer/internal/app/app.go:228-243`). Если данных нет, начало равно `now - STREAMER_GAP_LOOKBACK_SECONDS` с обрезкой до минуты (`streamer/internal/app/app.go:240`). История читается в диапазоне `[from, to)`, где `to` это начало текущей минуты (`streamer/internal/app/app.go:206`). Полученные свечи пишутся только в `live:bars` (`streamer/internal/app/app.go:215`). Догон запускается один раз на объект подписки в памяти (`streamer/internal/app/app.go:135`).

## 6. Семантика watch для backend

`streamer:watch` это hash, поле это символ каталога, значение это целые unix-секунды последнего продления (`streamer/internal/watch/watch.go:16`). Backend пишет метку, стример её только читает (`streamer/internal/watch/watch.go:1-2`). Формат значения закреплён тестом через `strconv.FormatInt(at.Unix(), 10)` (`streamer/internal/watch/watch_test.go:22`).

Стример считает символ активным, если его собственное текущее время строго меньше `mark + TTL` (`streamer/internal/watch/watch.go:34`). Метка ровно на границе TTL уже неактивна, это закреплено тестом (`streamer/internal/watch/watch_test.go:35`). Битое значение не роняет процесс, символ просто не попадает в активные (`streamer/internal/watch/watch.go:31`). Символы сортируются по алфавиту (`streamer/internal/watch/watch.go:38`).

Проверка идёт на каждом тике опроса, по умолчанию раз в 2 секунды (`streamer/internal/app/app.go:98`, `streamer/internal/config/config.go:89`). Стример использует свои часы, а не время из Redis (`streamer/internal/app/app.go:98`). Часы backend и стримера не сверяются, допуска на расхождение в коде нет.

Backend обязан переписывать значение поля не реже TTL. При TTL 90 секунд (`streamer/internal/config/config.go:93`) шаг 30 секунд даёт запас 60 секунд до истечения. Код стримера этот шаг не задаёт, он задаёт только верхнюю границу интервала продления.

Если значение метки равно моменту её записи, максимальное время жизни потока после последней метки равно `TTL + Poll`. При умолчаниях это 92 секунды, потому что истечение обнаруживается только на очередном тике (`streamer/internal/app/app.go:81`, `streamer/internal/app/app.go:98`).

Истечение метки обрабатывает `refresh`: символ исчезает из `desired`, поток отменяется, запись удаляется из карты в памяти (`streamer/internal/app/app.go:111`, `streamer/internal/app/app.go:115`). Стример не удаляет поле из `streamer:watch` и не удаляет ключи `live:open` или `live:bars`. Поле остаётся в хэше, пока backend его не удалит. Последний снапшот в `live:open` остаётся с тем `closed`, который был записан последним. Если последним тиком была формирующаяся минута, там останется `closed = false` до перезаписи или очистки Redis.

Повторная метка после истечения создаёт новый объект подписки и заново запускает догон (`streamer/internal/app/app.go:126`, `streamer/internal/app/app.go:135`). Если биржа была закрыта по календарю, а метка осталась свежей, объект подписки сохраняется и догон при открытии сессии не повторяется (`streamer/internal/app/app.go:145`).

## 7. Карта владения данными

| Объект | Писатель | Читатель | Основание |
|---|---|---|---|
| `exchanges` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:139` |
| `trading_sessions` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:166` |
| `special_sessions` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:188` |
| `market_holidays` | неизвестно, не streamer | streamer | чтение `streamer/internal/calendar/calendar.go:217` |
| `symbols` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/resolve.go:68` |
| `symbol_provider_mappings` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/resolve.go:70` |
| `provider_exchanges` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:126` |
| `provider_endpoints` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:137` |
| `provider_connections` | неизвестно, не streamer | streamer | чтение `streamer/internal/providers/routes.go:141` |
| `provider_connection_secrets` | backend ожидаемо, шифрует backend | streamer | `streamer/internal/vault/vault.go:15`, `streamer/internal/vault/vault_test.go:22` |
| `quotes` | backend ожидаемо, кодом стримера не доказано | streamer | чтение `streamer/internal/providers/last_quote.go:25` |
| `streamer:watch` | backend | streamer | `streamer/internal/watch/watch.go:1-2` |
| `live:open:{symbol}` | streamer | backend ожидаемо | запись `streamer/internal/pipeline/pipeline.go:43`, формат backend `streamer/internal/model/model.go:57` |
| `live:bars:{symbol}:1min` | streamer | streamer, backend ожидаемо | запись `streamer/internal/pipeline/pipeline.go:61`, чтение `streamer/internal/pipeline/pipeline.go:73` |
| `live:progress` | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |
| `live:state` | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |
| лидерский ключ, аренда | отсутствует в streamer | отсутствует в streamer | поиск по `streamer/` не находит ключ |

## 8. Неизвестно

Код `streamer/` не даёт ответа на перечисленные вопросы. Каждый пункт важен для совместного использования схемы, Redis и формата секретов.

1. Полный DDL таблиц. Стример читает только перечисленные колонки, а тестовые `CREATE TABLE` это фикстуры, а не миграции (`streamer/internal/providers/helpers_test.go:20`, `streamer/internal/calendar/load_test.go:14`). Типы, `NOT NULL`, значения по умолчанию, индексы, внешние ключи и уникальные ограничения production-схемы неизвестны.
2. Кто и когда пишет справочники `exchanges`, `trading_sessions`, `special_sessions`, `market_holidays`. В `streamer/` есть только чтение (`streamer/internal/calendar/calendar.go:139`).
3. Кто и когда пишет `symbols`, `symbol_provider_mappings`, `provider_exchanges`, `provider_endpoints`, `provider_connections`. В `streamer/` есть только чтение (`streamer/internal/providers/resolve.go:27`, `streamer/internal/providers/routes.go:40`).
4. Формат записи `quotes`. Неизвестны `INSERT ... ON CONFLICT`, набор колонок OHLCV, транзакционность, источник данных и набор хранимых таймфреймов. Стример читает только `interval = '1min'` (`streamer/internal/providers/last_quote.go:28`).
5. Кто читает `live:open` и `live:bars` кроме стримера, с какой частотой, и удаляет ли backend эти ключи. В `streamer/` запись есть, чтения `live:open` нет, чтение `live:bars` ограничено `LastBar` (`streamer/internal/pipeline/pipeline.go:73`).
6. Существуют ли `live:progress`, `live:state` и лидерские ключи в других сервисах. В `streamer/` они не встречаются.
7. Шаг SSE-цикла backend. Из кода стримера выводится только требование к интервалу продления, меньшему TTL (`streamer/internal/watch/watch.go:34`).
8. Политика ротации мастер-ключа. Стример принимает только `key_version = 1` (`streamer/internal/vault/vault.go:16`, `streamer/internal/vault/vault.go:43`). Кода ротации и хранения нескольких версий нет.
9. Набор шифруемых полей. Стример расшифровывает все строки `provider_connection_secrets` и не задаёт их перечень (`streamer/internal/providers/routes.go:112`). Известен только потребитель `token` у Finam (`streamer/internal/provider/finam.go:52`).
10. Уникальность nonce и её проверка на стороне записи. Стример nonce не генерирует и не проверяет (`streamer/internal/vault/vault.go:46`). Тестовая схема ограничения на nonce не задаёт (`streamer/internal/providers/helpers_test.go:49-55`).
11. Приоритет при нескольких активных маппингах одного символа. Запрос не задаёт порядок внутри символа, а карта в памяти оставляет последнюю подписку (`streamer/internal/providers/resolve.go:77`, `streamer/internal/app/app.go:106`).
12. Выбор служебного подключения при нескольких активных подключениях одного провайдера. `DISTINCT ON` и `ORDER BY` не содержат признака, который различает такие строки (`streamer/internal/providers/routes.go:126`, `streamer/internal/providers/routes.go:144`).
13. Поведение при нескольких репликах streamer. В коде нет координации, блокировок и лидерских ключей (`streamer/internal/pipeline/pipeline.go:43`, `streamer/internal/pipeline/pipeline.go:61`). Если реплики используют одну базу Redis, они будут писать одни ключи без согласования.
14. Production-адреса провайдеров. Код берёт их из `provider_endpoints` (`streamer/internal/providers/routes.go:137`). Значения тестовой фикстуры не доказывают production-данные (`streamer/internal/providers/helpers_test.go:88`).
15. Таймаут HTTP-запросов истории и сессии. Адаптеры используют `http.DefaultClient` без таймаута (`streamer/internal/provider/hyperliquid.go:22`, `streamer/internal/provider/finam.go:26`). Практическое поведение при зависшем провайдере кодом не задано.
16. Судьба `live:open` после остановки потока. Стример пишет снапшот только из обработчика тика провайдера (`streamer/internal/app/app.go:176-183`, `streamer/internal/pipeline/pipeline.go:33`). Финальный `closed = true` при закрытии потока или истечении watch не пишется. Синтезирует ли backend закрытие, неизвестно.
17. Ограничения на символы и коды бирж. Стример сравнивает строки точно и не валидирует регистр или допустимые символы (`streamer/internal/providers/resolve.go:76`). Ограничения каталога неизвестны.
18. Часовой пояс сессии PostgreSQL и значения колонок `timestamptz` за пределами UTC. Стример читает `time.Time` и приводит результат к UTC (`streamer/internal/providers/last_quote.go:21`). Настройки сервера и данные других писателей неизвестны.
