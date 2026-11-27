# Gateway

HTTP-шлюз (REST API) поверх Ledger. Gateway импортирует пакет `ledger/pkg/ledger`
(`require ledger` + `replace ledger => ../ledger` в `go.mod`) и вызывает его функции.

**С ДЗ 7 Gateway обращается к тем же HTTP-эндпоинтам, что и раньше, но Ledger хранит данные в PostgreSQL**:
они переживают перезапуск. Отчёты кешируются в Redis на 30 секунд, для клиента это прозрачно.
Контракты эндпоинтов ДЗ 5 не изменились. Добавлен только `GET /api/reports/summary`.

## Запуск

Сначала создайте базу и примените миграции (см. [ledger/README.md](../ledger/README.md)), затем:

```bash
cd gateway
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"
export REDIS_ADDR=localhost:6379 REDIS_DB=0 REDIS_PASSWORD=
go run .              # :8080
go run . -addr :9090  # другой порт
```

Если PostgreSQL недоступен или миграции не применены, Gateway выводит понятное сообщение и не запускается.
Без Redis Gateway работает, но без кеша.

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
ledger: отчёт report:summary:2025-09-01:2025-09-30 — cache miss, посчитан в БД и сохранён на 30s
GET /api/reports/summary -> 200 (3.17525ms)
ledger: отчёт report:summary:2025-09-01:2025-09-30 — cache hit
GET /api/reports/summary -> 200 (961.25µs)
```

Проверка сохранности: остановите Gateway (`Ctrl+C`), запустите снова и повторите `GET /api/transactions`.
Данные на месте, новые транзакции получают следующий `id`.

## Тесты

```bash
go test -race ./...    # ledger в памяти, без внешних сервисов
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" \
TEST_REDIS_ADDR=localhost:6379 go test -race ./...    # через PostgreSQL и Redis, проверяется X-Cache: HIT
```

Покрытие: ~84%.
