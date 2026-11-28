# Gateway

HTTP-шлюз (REST API) поверх Ledger. Gateway **не знает про базу данных**: он не импортирует `database/sql`, pgx,
Redis и репозитории Ledger. Из Ledger он берёт только пакет `ledger/pkg/ledger` (`require ledger` +
`replace ledger => ../ledger` в `go.mod`) — интерфейс сервиса `ledger.Service` и фабрику `ledger.New`.

## Как инициализируется сервис (ДЗ 8)

```go
// main.go → start(ctx, addr)
svc, closeFn, err := ledger.New(ctx)          // фабрика Ledger: env → DSN → sql.Open → Ping(ctx) → сервис
if err != nil {
    return err                                // main логирует «Gateway не запущен: …» и выходит с кодом 1
}
defer closeFn()                               // закрыть пул PostgreSQL и Redis
timeout, _ := api.RequestTimeoutFromEnv()     // REQUEST_TIMEOUT, по умолчанию 2s (ДЗ 9)
handler := api.NewRouter(api.NewHandler(svc), timeout) // сервис передаётся в конструктор обработчиков
return run(ctx, addr, handler, nil)
```

`api.Handler` хранит `svc ledger.Service`, и каждый обработчик вызывает его метод:

| Обработчик | Метод сервиса |
|------------|---------------|
| `POST /api/budgets` | `svc.SetBudget(ctx, b)` |
| `GET /api/budgets` | `svc.ListBudgets(ctx)` |
| `POST /api/transactions` | `svc.AddTransaction(ctx, tx)` |
| `GET /api/transactions` | `svc.ListTransactions(ctx)` |
| `GET /api/reports/summary` | `svc.GetReportSummary(ctx, from, to)` |

Валидацию выполняет сервис. HTTP-слой только разбирает JSON в DTO и переводит ошибки в статусы (`serviceError`):
отмена по `ctx` (таймаут) → 504, `*ledger.ValidationError` и `ErrInvalidPeriod` → 400,
`ErrBudgetExceeded` → 409 `{"error":"budget exceeded"}`, остальное → 500.
DTO, маршруты и формат ошибок не изменились по сравнению с ДЗ 5 и 7.

## Запуск

Сначала создайте базу и примените миграции (см. [ledger/README.md](../ledger/README.md)), затем:

```bash
cd gateway
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"
export REDIS_ADDR=localhost:6379 REDIS_DB=0 REDIS_PASSWORD=
export REQUEST_TIMEOUT=2s   # таймаут запроса, по умолчанию 2s (см. «Таймауты запросов»)
go run .              # :8080
go run . -addr :9090  # другой порт
```

Если PostgreSQL недоступен или миграции не применены, фабрика возвращает ошибку. Gateway выводит понятное сообщение
и не запускается. Без Redis фабрика собирает сервис без кеша.

## Эндпоинты

| Метод | Путь | Успех |
|-------|------|-------|
| GET  | `/ping` | `200` `{"message":"pong"}` |
| POST | `/api/budgets` | `201` бюджет (UPSERT в `budgets`) |
| GET  | `/api/budgets` | `200` массив из `budgets` |
| POST | `/api/transactions` | `201` транзакция (`INSERT` в `expenses`), `409` при превышении бюджета |
| GET  | `/api/transactions` | `200` массив из `expenses`, новые первыми |
| GET  | `/api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД` | `200` суммы по категориям за период, заголовок `X-Cache: MISS` (посчитан в БД) или `HIT` (из Redis) |

Ошибки: `{"error":".."}` со статусом `400` (валидация, битый JSON, неверная дата), `409` (`budget exceeded`),
`404`/`405`, `413`, `504` (таймаут или отмена запроса), `500` (ошибка БД и прочие внутренние ошибки).
Все ответы приходят с `Content-Type: application/json; charset=utf-8`.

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
| `400` | неверная дата или `from` позже `to` | `{"error":"параметр \"from\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"01.09.2025\""}` |
| `504` | расчёт не уложился в таймаут запроса или клиент отменил запрос | `{"error":"превышено время обработки запроса (таймаут 2s)"}` |
| `500` | ошибка БД | `{"error":"internal server error"}` |

## Таймауты запросов (ДЗ 9)

- **По умолчанию 2 секунды** (`api.DefaultRequestTimeout`).
- **Изменить** можно переменной окружения `REQUEST_TIMEOUT` в формате Go-длительности: `500ms`, `5s`, `1m`.
  При некорректном значении (`2`, `0s`, `быстро`) Gateway не запускается. Текущее значение пишется в лог при старте:
  `Gateway: таймаут запроса 2s (REQUEST_TIMEOUT)`.
- **Как работает.** Middleware `Timeout` оборачивает все маршруты. Для каждого запроса он создаёт
  `context.WithTimeout` и передаёт его дальше через `r.WithContext`. Обработчики передают `r.Context()` в методы
  сервиса, а сервис — во все запросы к БД (`QueryContext`/`ExecContext`) и Redis. Поэтому по таймауту прерываются
  и SQL-запросы, и горутины расчёта отчёта.
- **Что вернёт API:** **`504 Gateway Timeout`** с `{"error":"превышено время обработки запроса (таймаут 2s)"}`.
  Если запрос отменил клиент (закрыл соединение), код тот же, сообщение `запрос отменён до завершения обработки`.
  Если обработчик завершился, ничего не записав, 504 пишет сам middleware.

Проверка с малым таймаутом:

```bash
REQUEST_TIMEOUT=1ms go run .
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-02&to=2025-09-30"
# HTTP/1.1 504 Gateway Timeout
# {"error":"превышено время обработки запроса (таймаут 1ms)"}
```

Отчёт берите за период, которого нет в кеше: из Redis ответ приходит быстрее любого таймаута.

Лог Gateway: расчёт оборван по `ctx.Done()`, heartbeat остановлен, горутины завершены. Этот лог получен на 4 млн строк
и `REQUEST_TIMEOUT=400ms`. Сразу после ответа в `pg_stat_activity` нет активных запросов к `expenses`.

```
ledger: отчёт за 2025-09-02 — 2025-09-30: расчёт по 4 категориям, по горутине на категорию
ledger: отчёт за 2025-09-02 — 2025-09-30: heartbeat остановлен — контекст отменён (context deadline exceeded)
ledger: отчёт за 2025-09-02 — 2025-09-30: расчёт прерван по ctx.Done() (context deadline exceeded), все горутины завершены
запрос GET /api/reports/summary прерван: отчёт за 2025-09-02 — 2025-09-30 прерван: context deadline exceeded
GET /api/reports/summary -> 504 (401.540709ms)
```

С таймаутом по умолчанию тот же отчёт считается около 0.54 с, и в логе виден heartbeat:

```
ledger: отчёт за 2025-09-01 — 2025-09-30: расчёт по 4 категориям, по горутине на категорию
ledger: отчёт за 2025-09-01 — 2025-09-30: идёт расчёт… (302ms)
ledger: отчёт за 2025-09-01 — 2025-09-30: готов за 538.938ms
GET /api/reports/summary -> 200 (542.118417ms)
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

В логе Gateway видно, откуда взят отчёт:

```
ledger: отчёт за 2025-09-01 — 2025-09-30: cache miss, посчитан в БД и сохранён в кеш
GET /api/reports/summary -> 200 (3.53675ms)
ledger: отчёт за 2025-09-01 — 2025-09-30: cache hit
GET /api/reports/summary -> 200 (1.819083ms)
```

Проверка сохранности: остановите Gateway (`Ctrl+C`), запустите снова и повторите `GET /api/transactions`.
Данные на месте, новые транзакции получают следующий `id`.

## Тесты

```bash
go test -race ./...    # без внешних сервисов
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" \
  go test -race ./...  # + TestStartWithPostgres: полный путь main через фабрику
```

Обработчики получают сервис через конструктор, поэтому тесты подставляют свою реализацию:

- `newTestServer(t)` — API поверх `ledger.NewInMemory()`, у каждого теста свои данные (cURL-сценарии ДЗ 5);
- `newTestServerWith(stubService{…})` — заглушка `ledger.Service` для веток, которые трудно получить вживую:
  `X-Cache: HIT`, ошибка БД → 500 без деталей, соответствие ошибок сервиса статусам;
- `timeout_test.go` проверяет `REQUEST_TIMEOUT`, дедлайн в `r.Context()`, ответ 504 из middleware и через весь роутер:
  заглушка сервиса ждёт `ctx.Done()`, клиент получает 504 через ~50ms, метод сервиса к этому моменту уже завершён;
- `architecture_test.go` проверяет, что Gateway не импортирует `database/sql`, pgx, Redis и `ledger/internal/*`.

Покрытие: 90.9%.
