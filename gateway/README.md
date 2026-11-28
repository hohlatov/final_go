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
handler := api.NewRouter(api.NewHandler(svc)) // сервис передаётся в конструктор обработчиков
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
`*ledger.ValidationError` и `ErrInvalidPeriod` → 400, `ErrBudgetExceeded` → 409 `{"error":"budget exceeded"}`, остальное → 500.
DTO, маршруты и формат ошибок не изменились по сравнению с ДЗ 5 и 7.

## Запуск

Сначала создайте базу и примените миграции (см. [ledger/README.md](../ledger/README.md)), затем:

```bash
cd gateway
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"
export REDIS_ADDR=localhost:6379 REDIS_DB=0 REDIS_PASSWORD=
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
| GET  | `/api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД` | `200` отчёт, заголовок `X-Cache: MISS` (посчитан в БД) или `HIT` (из Redis) |

Ошибки: `{"error":".."}` со статусом `400` (валидация, битый JSON, неверная дата), `409` (`budget exceeded`),
`404`/`405`, `413`, `500` (ошибка БД и прочие внутренние ошибки). Все ответы приходят с `Content-Type: application/json; charset=utf-8`.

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
- `architecture_test.go` проверяет, что Gateway не импортирует `database/sql`, pgx, Redis и `ledger/internal/*`.

Покрытие: 90.8%.
