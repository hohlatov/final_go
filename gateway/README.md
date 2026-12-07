# Gateway

HTTP-шлюз (REST API) поверх Ledger. **С ДЗ 12 Gateway — gRPC-клиент**: каждый HTTP-эндпоинт формирует gRPC-запрос
и вызывает отдельный процесс Ledger по адресу `LEDGER_ADDR`. В Gateway нет ни бизнес-логики, ни кода Ledger:
модуль `ledger` убран из `go.mod`, вместо него — локально сгенерированный пакет `gateway/ledger/v1`
(`make proto`, источник — [proto/ledger/v1/ledger.proto](../proto/ledger/v1/ledger.proto)).

```
gateway/
├── main.go                    # конфигурация из env → gRPC-клиент → обработчики → HTTP-сервер, корректная остановка
├── ledger/v1/                 # сгенерированный код: ledger.pb.go, ledger_grpc.pb.go (не править руками)
└── internal/
    ├── ledgerclient/          # grpc.NewClient(LEDGER_ADDR), проверка готовности Ledger (gRPC health), лог подключения
    └── api/                   # DTO ↔ protobuf, обработчики, коды gRPC → HTTP, /ready, middleware (Timeout и др.)
```

## Как Gateway вызывает Ledger (ДЗ 12)

```go
// main.go → start(ctx)
cfg, _ := configFromEnv()                         // HTTP_PORT, LEDGER_ADDR, REQUEST_TIMEOUT, SHUTDOWN_TIMEOUT
client, _ := ledgerclient.New(cfg.LedgerAddr)     // grpc.NewClient: подключение ленивое, старт не ждёт Ledger
go client.WatchConnection(ctx)                    // лог «Gateway: подключено к Ledger ledger:50051 (gRPC)»
ready := api.NewReadiness(client.Ready)           // /ready = Ledger отвечает SERVING по gRPC health
router := api.NewRouter(api.NewHandler(client), ready, cfg.RequestTimeout)
return run(ctx, cfg.Addr, router, ready, cfg.ShutdownTimeout, nil)
```

`api.Handler` хранит `ledgerv1.LedgerServiceClient`. Обработчик разбирает JSON в DTO, переводит DTO в protobuf
и вызывает метод с `r.Context()` — в нём дедлайн от middleware `Timeout`. gRPC передаёт дедлайн в Ledger
(заголовок `grpc-timeout`), поэтому по таймауту прерывается и работа Ledger с БД.

| Эндпоинт | Вызов gRPC |
|----------|------------|
| `POST /api/budgets` | `SetBudget(CreateBudgetRequest)` |
| `GET /api/budgets` | `ListBudgets(Empty)` |
| `POST /api/transactions` | `AddTransaction(CreateTransactionRequest)` |
| `GET /api/transactions` | `ListTransactions(Empty)` |
| `POST /api/transactions/bulk` | `ImportTransactions(ImportTransactionsRequest)` — весь пакет одним вызовом |
| `GET /api/reports/summary` | `GetReportSummary(ReportSummaryRequest)` |

Коды статуса gRPC переводятся в HTTP-статусы (`grpcError` в [internal/api/handlers.go](internal/api/handlers.go)):

| Код gRPC (от Ledger) | HTTP | Тело |
|----------------------|------|------|
| `INVALID_ARGUMENT` — валидация, неверная дата, `from` позже `to` | `400` | текст ошибки от Ledger |
| `FAILED_PRECONDITION` / `ABORTED` — превышен бюджет | `409` | `{"error":"budget exceeded"}`, подробности — в лог |
| `DEADLINE_EXCEEDED` / `CANCELED` — таймаут или отмена запроса | `504` | `{"error":"превышено время обработки запроса (таймаут 2s)"}` |
| прочие (`INTERNAL`, `UNAVAILABLE` — Ledger недоступен, …) | `500` | `{"error":"internal server error"}` |

HTTP-контракты наружу не изменились: те же пути, DTO, формат ошибок и заголовок `X-Cache`.
Ошибки разбора запроса (битый JSON, неизвестное поле, неверный `workers`, неверная дата в `from`/`to`) Gateway
отдаёт сам, не вызывая Ledger. Формат даты в теле транзакции проверяет Ledger, ответ тот же: `400`.

## Переменные окружения

| Переменная | По умолчанию | Назначение |
|------------|--------------|------------|
| `HTTP_PORT` | `8080` | порт HTTP-сервера (слушает `:HTTP_PORT`) |
| `LEDGER_ADDR` | `localhost:50051` | адрес gRPC-сервера Ledger; в compose — `ledger:50051` |
| `REQUEST_TIMEOUT` | `2s` | таймаут обработки одного запроса; уходит в Ledger дедлайном gRPC |
| `SHUTDOWN_TIMEOUT` | `10s` | сколько ждать активные запросы при остановке |

Некорректное значение (`HTTP_PORT=восемь`, `REQUEST_TIMEOUT=2`, `SHUTDOWN_TIMEOUT=0s`) — Gateway не запускается
и пишет, какая переменная неверна.

## Запуск

Сначала запустите Ledger (см. [ledger/README.md](../ledger/README.md)), затем:

```bash
cd gateway
LEDGER_ADDR=localhost:50051 go run .     # или из корня: make run-gateway
```

```
Gateway: Ledger по gRPC — LEDGER_ADDR=localhost:50051; таймаут запроса 2s, таймаут остановки 10s
Gateway listening on [::]:8080
Gateway: подключено к Ledger localhost:50051 (gRPC)
```

Gateway стартует, даже если Ledger ещё не запущен: подключение gRPC ленивое. Пока Ledger недоступен,
`/ready` отвечает `503`, вызовы API — `500`. Когда Ledger поднимется, клиент переподключится сам.

## Готовность `/ready` и корректное завершение (ДЗ 12)

- `GET /ping` — **liveness**: процесс жив, всегда `200 {"message":"pong"}`, в Ledger не ходит.
- `GET /ready` — **readiness**: можно ли слать трафик. `200 {"status":"ready"}`, если Ledger ответил `SERVING`
  по gRPC Health Checking Protocol (Ledger сам переходит в `NOT_SERVING`, если потерял PostgreSQL). Иначе `503`:

```bash
curl -i http://localhost:8080/ready
# 200 {"status":"ready"}
docker compose stop ledger && curl -i http://localhost:8080/ready
# 503 {"error":"не готов: Ledger ledger:50051 недоступен: rpc error: code = Unavailable desc = connection error: ..."}
```

Healthcheck Gateway в compose — `wget -qO- http://localhost:$HTTP_PORT/ready`. Успешные проверки `/ready` не логируются.

**Корректное завершение** по `SIGTERM` (`docker compose stop`/`down`) или `Ctrl+C`:

1. `/ready` сразу начинает отвечать `503 {"error":"сервис останавливается"}`: балансировщик перестаёт присылать запросы;
2. `http.Server.Shutdown`: новые соединения не принимаются, активные запросы дорабатывают (до `SHUTDOWN_TIMEOUT`);
3. если не уложились — оставшиеся соединения закрываются принудительно;
4. закрывается gRPC-подключение к Ledger.

```
Gateway shutting down: /ready → 503, ждём активные запросы (до 10s)...
Gateway stopped
Gateway: подключение к Ledger закрыто
```

## Docker

```bash
docker build -t cashapp-gateway ./gateway    # из корня репозитория; второй контекст с Ledger больше не нужен
```

Образ двухэтапный: `golang:1.26-alpine` собирает статический бинарь (`CGO_ENABLED=0`, `-ldflags "-s -w"`),
`alpine:3.22` запускает его от пользователя `app`. В compose Gateway стартует после того, как `ledger` стал healthy,
и получает `LEDGER_ADDR=ledger:50051`. Порядок запуска — [README.md](../README.md#быстрый-старт-дз-12),
публикация на виртуальной машине — [README_DEPLOY.md](README_DEPLOY.md).

## Эндпоинты

| Метод | Путь | Успех |
|-------|------|-------|
| GET  | `/ping` | `200` `{"message":"pong"}` — процесс жив |
| GET  | `/ready` | `200` `{"status":"ready"}` — Ledger готов; `503` — нет или идёт остановка (ДЗ 12) |
| POST | `/api/budgets` | `201` бюджет (UPSERT в `budgets`) |
| GET  | `/api/budgets` | `200` массив из `budgets` |
| POST | `/api/transactions` | `201` транзакция (`INSERT` в `expenses`), `409` при превышении бюджета |
| GET  | `/api/transactions` | `200` массив из `expenses`, новые первыми |
| POST | `/api/transactions/bulk?workers=N` | `200` сводка импорта `{total, accepted, rejected, errors}` (ДЗ 10) |
| GET  | `/api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД` | `200` суммы по категориям за период, заголовок `X-Cache: MISS` (посчитан в БД) или `HIT` (из Redis) |

Ошибки: `{"error":".."}` со статусом `400` (валидация, битый JSON, неверная дата), `409` (`budget exceeded`),
`404`/`405`, `413`, `504` (таймаут или отмена запроса), `500` (ошибка БД, Ledger недоступен и прочие внутренние ошибки).
Все ответы приходят с `Content-Type: application/json; charset=utf-8`.

### Пакетный импорт: `POST /api/transactions/bulk` (ДЗ 10)

Принимает JSON-массив транзакций в том же формате, что и одиночный `POST /api/transactions`:
`amount`, `category`, `description`, `date` (`ГГГГ-ММ-ДД`, по умолчанию сегодня).
Весь пакет уходит в Ledger одним gRPC-вызовом `ImportTransactions`, там его обрабатывает пул воркеров. Каждый элемент проходит те же проверки, что одиночная транзакция:
валидацию и правило бюджета (в одной транзакции БД с `FOR UPDATE`). Отклонённые элементы не прерывают импорт.

**Параметр `workers`** (query, необязательный) задаёт число воркеров: целое от `1` до `16`, по умолчанию `4`
(значение по умолчанию задаёт Ledger: без параметра Gateway передаёт `workers: 0`). Больше 16 не нужно: пул соединений с БД — 10. Если элементов меньше, чем воркеров,
лишние воркеры не запускаются. В одном запросе до 10 000 элементов (и не больше 1 МБ тела).

**Ответ `200 OK`** приходит всегда, когда импорт дошёл до конца, даже если часть элементов отклонена:

| Поле | Значение |
|------|----------|
| `total` | сколько элементов было в запросе |
| `accepted` | сколько сохранено |
| `rejected` | сколько отклонено |
| `errors` | `[{"index": i, "error": "…"}]` — индекс элемента в массиве запроса (с нуля) и причина, по возрастанию `index`; `[]`, если ошибок нет |

Причины отказа те же, что у одиночного POST: текст ошибки валидации, неверная дата, `budget exceeded`.
Ошибка БД по отдельному элементу даёт `internal server error`, детали пишутся в лог.

```bash
curl -i -X POST "http://localhost:8080/api/budgets" \
  -H "Content-Type: application/json" -d '{"category":"еда","limit":1000}'

curl -i -X POST "http://localhost:8080/api/transactions/bulk?workers=4" \
  -H "Content-Type: application/json" \
  -d '[
    {"amount":400,"category":"Еда","description":"продукты","date":"2025-09-10"},
    {"amount":-5,"category":"кино","date":"2025-09-10"},
    {"amount":300,"category":"транспорт","date":"10.09.2025"},
    {"amount":700,"category":"еда","date":"2025-09-11"},
    {"amount":250,"category":"транспорт","date":"2025-09-11"},
    {"amount":1,"category":""}
  ]'
```

```
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"total":6,"accepted":2,"rejected":4,"errors":[
  {"index":1,"error":"некорректная транзакция: сумма должна быть больше 0 (получено -5)"},
  {"index":2,"error":"поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"10.09.2025\""},
  {"index":3,"error":"budget exceeded"},
  {"index":5,"error":"некорректная транзакция: категория не может быть пустой"}]}
```

С несколькими воркерами элементы обрабатываются в произвольном порядке. Поэтому, если бюджета хватает не на всё,
какие именно элементы получат `budget exceeded`, зависит от порядка. Итог по лимиту всегда соблюдается:
в бюджет 1000 из 50 транзакций по 50 попадают ровно 20. `?workers=1` обрабатывает элементы строго по порядку массива.

Ошибки всего запроса:

| Статус | Когда | Пример |
|--------|-------|--------|
| `400` | неверный `workers`, тело не JSON-массив, пустой массив, битый JSON, неверный тип или неизвестное поле в элементе, больше 10 000 элементов | `{"error":"параметр \"workers\": ожидается целое число от 1 до 16, получено \"abc\""}` |
| `504` | импорт прерван таймаутом (`REQUEST_TIMEOUT`) или отменой запроса | см. ниже |
| `405` | метод не `POST` (заголовок `Allow: POST`) | |
| `500` | сервис не смог выполнить импорт целиком | `{"error":"internal server error"}` |

Если импорт прерван, воркеры Ledger перестают брать задания, а уже принятые транзакции остаются в БД. Ответ — `504`.
С ДЗ 12 частичные счётчики в ответ не попадают: по истечении дедлайна gRPC-вызов завершается со статусом
`DEADLINE_EXCEEDED` без тела. Они есть в логе Ledger:

```bash
REQUEST_TIMEOUT=150ms make run-gateway
curl -s -X POST "http://localhost:8080/api/transactions/bulk?workers=4" \
  -H "Content-Type: application/json" --data-binary @big.json   # 3000 транзакций
# HTTP/1.1 504 Gateway Timeout
# {"error":"превышено время обработки запроса (таймаут 150ms); импорт прерван, уже принятые транзакции сохранены (проверьте GET /api/transactions)"}
```

Лог Ledger:

```
ledger: импорт: 3000 транзакций, воркеров: 4
ledger: импорт: heartbeat остановлен — контекст отменён (context deadline exceeded)
ledger: импорт прерван по ctx.Done() (context deadline exceeded): принято 348, отклонено 0, не обработано 2652 из 3000; все воркеры завершены
grpc /ledger.v1.LedgerService/ImportTransactions DeadlineExceeded 150.1ms
```

С таймаутом по умолчанию те же 3000 транзакций на 8 воркерах импортируются примерно за 0.5 с, и heartbeat показывает прогресс:
`ledger: импорт: обработано 1817 из 3000 (300ms)`.

### Отчёт: `GET /api/reports/summary` (ДЗ 9)

Сумма расходов по категориям за период. Сервис Ledger считает каждую категорию в отдельной горутине.

| Параметр | Формат | По умолчанию |
|----------|--------|--------------|
| `from` | `ГГГГ-ММ-ДД`, начало периода (включительно) | 1-е число текущего месяца |
| `to` | `ГГГГ-ММ-ДД`, конец периода (включительно) | сегодня |

```bash
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
```

```
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
X-Cache: MISS

{"from":"2025-09-01","to":"2025-09-30","total":1300,
 "categories":[{"category":"еда","total":1000,"count":3},{"category":"транспорт","total":300,"count":1}]}
```

Суммы по категориям лежат в `categories`: `category` — категория, `total` — сумма за период, `count` — число расходов.
Формат ответа сохранён с ДЗ 7, чтобы не ломать контракт. `X-Cache: HIT` — отчёт взят из Redis (кеш на 30 с).

| Статус | Когда | Пример тела |
|--------|-------|-------------|
| `200` | отчёт посчитан или взят из кеша | см. выше |
| `400` | неверная дата (проверяет Gateway) или `from` позже `to` (`INVALID_ARGUMENT` от Ledger) | `{"error":"параметр \"from\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"01.09.2025\""}` |
| `504` | расчёт не уложился в таймаут запроса или клиент отменил запрос | `{"error":"превышено время обработки запроса (таймаут 2s)"}` |
| `500` | ошибка БД или Ledger недоступен | `{"error":"internal server error"}` |

В gRPC-ответе есть и `totals` (карта категория → сумма, форма из задания), и `categories` (с количеством и порядком).
В HTTP отдаётся прежний формат — из `categories`.

## Таймауты запросов (ДЗ 9)

- **По умолчанию 2 секунды** (`api.DefaultRequestTimeout`).
- **Изменить** можно переменной окружения `REQUEST_TIMEOUT` в формате Go-длительности: `500ms`, `5s`, `1m`.
  При некорректном значении (`2`, `0s`, `быстро`) Gateway не запускается. Текущее значение пишется в лог при старте:
  `Gateway: Ledger по gRPC — LEDGER_ADDR=…; таймаут запроса 2s, …`.
- **Как работает.** Middleware `Timeout` оборачивает все маршруты. Для каждого запроса он создаёт
  `context.WithTimeout` и передаёт его дальше через `r.WithContext`. Обработчики вызывают Ledger по gRPC с
  `r.Context()`, gRPC передаёт дедлайн в Ledger, а Ledger — во все запросы к БД (`QueryContext`/`ExecContext`)
  и Redis. Поэтому по таймауту прерываются и SQL-запросы, и горутины расчёта отчёта в другом процессе.
  Ledger отвечает `DEADLINE_EXCEEDED`, Gateway — `504`.
- **Что вернёт API:** **`504 Gateway Timeout`** с `{"error":"превышено время обработки запроса (таймаут 2s)"}`.
  Если запрос отменил клиент (закрыл соединение), код тот же, сообщение `запрос отменён до завершения обработки`.
  Если обработчик завершился, ничего не записав, 504 пишет сам middleware.

Проверка с малым таймаутом:

```bash
REQUEST_TIMEOUT=1ms docker compose up -d gateway    # или: REQUEST_TIMEOUT=1ms make run-gateway
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-02&to=2025-09-30"
# HTTP/1.1 504 Gateway Timeout
# {"error":"превышено время обработки запроса (таймаут 1ms)"}
```

Отчёт берите за период, которого нет в кеше: из Redis ответ приходит быстрее любого таймаута.

Лог Ledger: расчёт оборван по `ctx.Done()`, heartbeat остановлен, горутины завершены. Этот лог получен на 4 млн строк
и `REQUEST_TIMEOUT=400ms`. Сразу после ответа в `pg_stat_activity` нет активных запросов к `expenses`.

```
ledger: отчёт за 2025-09-02 — 2025-09-30: расчёт по 4 категориям, по горутине на категорию
ledger: отчёт за 2025-09-02 — 2025-09-30: heartbeat остановлен — контекст отменён (context deadline exceeded)
ledger: отчёт за 2025-09-02 — 2025-09-30: расчёт прерван по ctx.Done() (context deadline exceeded), все горутины завершены
grpc /ledger.v1.LedgerService/GetReportSummary DeadlineExceeded 400.9ms
```

Лог Gateway: `GET /api/reports/summary -> 504 (401.540709ms)`.

С таймаутом по умолчанию тот же отчёт считается около 0.54 с, и в логе виден heartbeat:

```
ledger: отчёт за 2025-09-01 — 2025-09-30: расчёт по 4 категориям, по горутине на категорию
ledger: отчёт за 2025-09-01 — 2025-09-30: идёт расчёт… (302ms)
ledger: отчёт за 2025-09-01 — 2025-09-30: готов за 538.938ms
grpc /ledger.v1.LedgerService/GetReportSummary OK 539.2ms
```


## Проверка через cURL

```bash
curl -i -X POST http://localhost:8080/api/budgets \
  -H "Content-Type: application/json" -d '{"category":"еда","limit":5000}'
# 201 {"category":"еда","limit":5000}

curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}'
# 201 {"id":1,"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}

curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":4600,"category":"еда","description":"банкет","date":"2025-09-12"}'
# 409 {"error":"budget exceeded"} — в expenses ничего не добавилось

curl http://localhost:8080/api/transactions   # из PostgreSQL
curl http://localhost:8080/api/budgets        # из PostgreSQL

# Отчёт дважды подряд — видно эффект кеша:
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"   # X-Cache: MISS
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"   # X-Cache: HIT
```

В логе Ledger (`docker compose logs ledger`) видно, что вызовы пришли по gRPC и откуда взят отчёт:

```
ledger: отчёт за 2025-09-01 — 2025-09-30: cache miss, посчитан в БД и сохранён в кеш
grpc /ledger.v1.LedgerService/GetReportSummary OK 2.488ms
ledger: отчёт за 2025-09-01 — 2025-09-30: cache hit
grpc /ledger.v1.LedgerService/GetReportSummary OK 195µs
```

## Тесты

```bash
go test -race ./...    # без внешних сервисов; из корня: make test
```

Gateway не содержит бизнес-логики, поэтому тесты проверяют перевод HTTP ↔ gRPC. Поведение самого Ledger
(валидация, бюджет, отчёт, импорт) проверяют тесты `ledger/internal/grpcserver`.

- `fake_ledger_test.go` — подменный `ledgerv1.LedgerServiceClient`: запоминает запрос, возвращает заданный ответ
  или статус; с `block: true` ждёт дедлайна, как настоящий клиент;
- `handlers_test.go`, `reports_test.go`, `bulk_test.go` — какой gRPC-запрос сформирован из DTO, как ответ стал JSON,
  ошибки разбора запроса (до Ledger они не доходят), таблица «код gRPC → HTTP-статус» из задания;
- `grpc_test.go` — через настоящий транспорт gRPC (`bufconn`): дедлайн `REQUEST_TIMEOUT` доходит до сервера,
  статусы сервера приходят с теми же кодами; Ledger недоступен → `500` и `/ready` `503`;
- `ready_test.go`, `main_test.go` — `/ready`, конфигурация из env, корректная остановка: активный запрос
  дорабатывает, по `SHUTDOWN_TIMEOUT` соединения закрываются принудительно;
- `internal/ledgerclient` — health-проверка (`SERVING`/`NOT_SERVING`/недоступен) и лог подключения;
- `architecture_test.go` — Gateway не импортирует модуль `ledger/...`, `database/sql`, pgx и Redis.
