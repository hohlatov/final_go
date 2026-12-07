# Домашние задания по Go — Gateway и Ledger

Два Go-сервиса в одном репозитории, у каждого свой `go.mod`. **С ДЗ 12 это два процесса, связанных по gRPC:**

- **Ledger** — бизнес-логика: транзакции, бюджеты, валидация, отчёты, пакетный импорт. Данные хранятся
  в PostgreSQL, отчёты кешируются в Redis. Наружу — gRPC-сервер `ledger.v1.LedgerService` на `0.0.0.0:50051`.
- **Gateway** — HTTP-шлюз (REST API) и gRPC-клиент: каждый HTTP-эндпоинт вызывает Ledger по gRPC
  (`LEDGER_ADDR`). Ни бизнес-логики, ни кода Ledger, ни подключения к БД в Gateway нет.

```
curl ──HTTP :8080──► gateway ──gRPC ledger:50051──► ledger ──► PostgreSQL (db:5432)
                     /ping /ready                    health      └──► Redis (redis:6379)
```

Подробнее о каждом сервисе: [ledger/README.md](ledger/README.md), [gateway/README.md](gateway/README.md).
Деплой на виртуальную машину: [gateway/README_DEPLOY.md](gateway/README_DEPLOY.md).

Нужны: **Docker** с Compose v2, **make**, **Go 1.26+** и [Goose](https://github.com/pressly/goose) для миграций
(`go install github.com/pressly/goose/v3/cmd/goose@latest`; если goose не установлен, Makefile запустит его через `go run`).
Для `make proto` — ещё `protoc` и плагины (`make proto-tools`).

## Быстрый старт (ДЗ 12)

```bash
cp .env.example .env     # заполнить значения (по умолчанию всё готово для локального запуска)
make migrate-up          # поднять db в compose и применить миграции Goose (DATABASE_URL из .env)
make compose-up          # поднять db + ledger + gateway (сам повторит migrate-up и дождётся healthy)
# проверки:
curl http://localhost:8080/ping
curl http://localhost:8080/api/transactions
```

`make compose-up` разворачивает стенд и сам: PostgreSQL → миграции → сборка образов → Redis, Ledger, Gateway.
Флаг `--wait` ждёт, пока все healthcheck станут `healthy`. Шаг `make migrate-up` отдельно нужен, если миграции
применяются к своей базе, а не к базе compose (тогда в `.env` поставьте `COMPOSE_DB=0`).

```
NAME                IMAGE                    SERVICE   STATUS                    PORTS
cashapp-db-1        postgres:18-alpine       db        Up 3 minutes (healthy)    127.0.0.1:5432->5432/tcp
cashapp-gateway-1   cashapp-gateway:latest   gateway   Up 12 seconds (healthy)   0.0.0.0:8080->8080/tcp
cashapp-ledger-1    cashapp-ledger:latest    ledger    Up 18 seconds (healthy)   50051/tcp
cashapp-redis-1     redis:7-alpine           redis     Up 23 seconds (healthy)   6379/tcp
```

> **Порт 5432 занят** локальным PostgreSQL? В `.env` поставьте `DB_HOST_PORT=5433` и тот же порт в `DATABASE_URL`
> (`…@localhost:5433/cashapp…`). Порт Gateway на хосте меняет `GATEWAY_HOST_PORT`.

## Makefile

Все цели читают `.env` (если его нет — значения по умолчанию из Makefile); любую переменную можно переопределить:
`make migrate-up DATABASE_URL=postgres://…`. Полный список — `make help`.

| Цель | Что делает |
|------|------------|
| `make build` | собирает бинарники `bin/ledger` и `bin/gateway` |
| `make test` | `go test -race -count=1 ./...` в обоих модулях, без внешних сервисов |
| `make test-db` | то же против PostgreSQL (`TEST_DATABASE_URL`) |
| `make migrate-up` / `make migrate-down` | `goose up` / `goose down` по `DATABASE_URL` из `.env`; при `COMPOSE_DB=1` `migrate-up` сначала поднимает `db` |
| `make migrate-status` | состояние миграций |
| `make compose-up` / `make compose-down` | развернуть стенд (с миграциями) / остановить (данные остаются в томе `pgdata`) |
| `make logs` | поток логов `gateway`, `ledger` и `db` (`docker compose logs -f`) |
| `make proto` | генерация gRPC-кода из `proto/ledger/v1/ledger.proto` в оба сервиса (см. ниже) |
| `make proto-tools` | установка `protoc-gen-go` и `protoc-gen-go-grpc` |
| `make run-ledger` / `make run-gateway` | запуск сервисов локально, без Docker (`go run`) |
| `make db-up`, `make compose-ps`, `make docker-build`, `make cover`, `make clean` | вспомогательные |

## Переменные окружения

Конфигурация обоих сервисов — только через переменные окружения. `docker-compose.yml` берёт значения из `.env`
(шаблон — [.env.example](.env.example)) и передаёт их в контейнеры.

| Переменная | По умолчанию | Кто читает | Назначение |
|------------|--------------|------------|------------|
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | `cashapp` | compose (`db`) | пользователь, пароль и имя базы |
| `DB_HOST_PORT` | `5432` | compose (`db`) | порт PostgreSQL на хосте (для goose) |
| `DATABASE_URL` | `postgres://cashapp:cashapp@localhost:5432/cashapp?sslmode=disable` | Makefile (goose), Ledger | DSN. В `.env` — адрес с хоста (`localhost`); в контейнер Ledger compose передаёт `LEDGER_DATABASE_URL` |
| `LEDGER_DATABASE_URL` | собирается из `POSTGRES_*`, хост `db` | compose → Ledger | DSN внутри сети compose |
| `COMPOSE_DB` | `1` | Makefile | `1` — `migrate-up` сначала поднимает `db` в compose |
| `REDIS_ADDR`, `REDIS_DB`, `REDIS_PASSWORD` | `localhost:6379` (в compose `redis:6379`), `0`, пусто | Ledger | кеш отчётов; без Redis Ledger работает без кеша |
| `GRPC_PORT` (в `.env` — `LEDGER_GRPC_PORT`) | `50051` | Ledger | gRPC-сервер слушает `0.0.0.0:GRPC_PORT` |
| `LEDGER_ADDR` | `localhost:50051` (в compose `ledger:50051`) | Gateway | адрес gRPC-сервера Ledger |
| `HTTP_PORT` | `8080` | Gateway | порт HTTP-сервера в контейнере / процессе |
| `GATEWAY_HOST_PORT` | `8080` | compose (`gateway`) | порт Gateway на хосте |
| `REQUEST_TIMEOUT` | `2s` | Gateway | таймаут обработки HTTP-запроса; уходит в Ledger дедлайном gRPC, по истечении — `504` |
| `SHUTDOWN_TIMEOUT` | `10s` | Gateway, Ledger | сколько ждать активные запросы/вызовы при остановке |

Длительности — в формате Go: `500ms`, `2s`, `1m`. При некорректном значении сервис не запускается и пишет,
какая переменная неверна.

## gRPC между Gateway и Ledger (ДЗ 12)

Контракт — [proto/ledger/v1/ledger.proto](proto/ledger/v1/ledger.proto):

```proto
service LedgerService {
  rpc AddTransaction(CreateTransactionRequest) returns (Transaction);
  rpc ListTransactions(google.protobuf.Empty) returns (ListTransactionsResponse);
  rpc SetBudget(CreateBudgetRequest) returns (Budget);
  rpc ListBudgets(google.protobuf.Empty) returns (ListBudgetsResponse);
  rpc GetReportSummary(ReportSummaryRequest) returns (ReportSummaryResponse);
  rpc ImportTransactions(ImportTransactionsRequest) returns (ImportTransactionsResponse);
}
```

Даты передаются строками `ГГГГ-ММ-ДД`, суммы — `double`. `ReportSummaryResponse` содержит `map<string,double> totals`
из задания, а также `from`, `to`, `total`, `categories` (с количеством) и `from_cache`: без них HTTP-ответ отчёта
и заголовок `X-Cache` изменились бы. Шестой метод, `ImportTransactions`, нужен `POST /api/transactions/bulk`:
пул воркеров (ДЗ 10) остаётся в Ledger, и весь пакет уходит туда одним вызовом.

### Генерация кода

```bash
make proto-tools   # go install …/protoc-gen-go@latest и …/protoc-gen-go-grpc@latest
make proto         # две команды protoc ниже
```

```bash
# генерация в пакет ledger
protoc -I ./proto \
  --go_out=./ledger --go_opt=paths=source_relative \
  --go-grpc_out=./ledger --go-grpc_opt=paths=source_relative \
  proto/ledger/v1/ledger.proto
# генерация в пакет gateway
protoc -I ./proto \
  --go_out=./gateway --go_opt=paths=source_relative \
  --go-grpc_out=./gateway --go-grpc_opt=paths=source_relative \
  proto/ledger/v1/ledger.proto
```

Каждый сервис получает свою копию кода и импортирует локальный пакет, без общего модуля:
Ledger — `ledger/ledger/v1`, Gateway — `gateway/ledger/v1` (`option go_package = "ledger/v1;ledgerv1"` задаёт имя
пакета, а путь — расположение файла, `paths=source_relative`). Сгенерированные файлы лежат в репозитории, поэтому
для сборки `protoc` не нужен. После изменения `.proto` запустите `make proto` и закоммитьте результат.

### Ошибки: домен → gRPC → HTTP

| Ошибка в Ledger | Код gRPC | HTTP в Gateway |
|-----------------|----------|----------------|
| `*ValidationError`, неверная дата, `from` позже `to` | `INVALID_ARGUMENT` | `400` с текстом ошибки |
| `ErrBudgetExceeded` | `FAILED_PRECONDITION` (Gateway так же обрабатывает `ABORTED`) | `409 {"error":"budget exceeded"}` |
| истёк дедлайн (`REQUEST_TIMEOUT`) / отмена | `DEADLINE_EXCEEDED` / `CANCELED` | `504` |
| внутренняя ошибка (БД и т. п.), Ledger недоступен | `INTERNAL` / `UNAVAILABLE` / прочие | `500 {"error":"internal server error"}` |

## Docker Compose (ДЗ 11–12)

[docker-compose.yml](docker-compose.yml):

| Сервис | Образ | Что делает |
|--------|-------|------------|
| `db` | `postgres:18-alpine` | `POSTGRES_*` из `.env`, том `pgdata`, порт `127.0.0.1:${DB_HOST_PORT}:5432` для goose (только с хоста), healthcheck `pg_isready` |
| `redis` | `redis:7-alpine` | кеш отчётов, healthcheck `redis-cli ping` |
| `ledger` | сборка `./ledger` | gRPC-сервер; `DATABASE_URL` с хостом `db`, `REDIS_ADDR=redis:6379`, `GRPC_PORT`; порт `50051` наружу не публикуется (`expose`); `depends_on: db, redis` (healthy); healthcheck `/app/ledger -healthcheck` (gRPC health) |
| `gateway` | сборка `./gateway` | `${GATEWAY_HOST_PORT}:${HTTP_PORT}`, `LEDGER_ADDR=ledger:50051`, `REQUEST_TIMEOUT`; `depends_on: db, ledger` (healthy); healthcheck `wget /ready` |

Миграции Goose применяются с хоста до старта приложений (`make migrate-up`). Если их нет, Ledger выходит
с подсказкой и перезапускается (`restart: unless-stopped`), пока таблицы не появятся.

### По шагам

```bash
docker compose up -d --wait db       # PostgreSQL, ждёт healthy
make migrate-up                      # goose up по DATABASE_URL из .env
docker compose up -d --build ledger  # лог: «Ledger: gRPC-сервер слушает [::]:50051»
docker compose up -d --build gateway # лог: «Gateway: подключено к Ledger ledger:50051 (gRPC)»
make logs                            # или: docker compose logs -f gateway ledger db
```

```
ledger-1   | ledger: подключено к PostgreSQL postgres://cashapp:xxxxx@db:5432/cashapp?sslmode=disable (пул: max open 10, max idle 5)
ledger-1   | ledger: подключено к Redis redis:6379 (db 0)
ledger-1   | Ledger: gRPC-сервер слушает [::]:50051 (сервис ledger.v1.LedgerService)
gateway-1  | Gateway: Ledger по gRPC — LEDGER_ADDR=ledger:50051; таймаут запроса 2s, таймаут остановки 10s
gateway-1  | Gateway listening on [::]:8080
gateway-1  | Gateway: подключено к Ledger ledger:50051 (gRPC)
```

### Проверка

```bash
curl http://localhost:8080/ping                                   # {"message":"pong"}
curl http://localhost:8080/ready                                  # {"status":"ready"}

curl -X POST http://localhost:8080/api/budgets -H "Content-Type: application/json" \
  -d '{"category":"еда","limit":5000}'                             # 201 {"category":"еда","limit":5000}
curl http://localhost:8080/api/budgets                            # [{"category":"еда","limit":5000}]

curl -X POST http://localhost:8080/api/transactions -H "Content-Type: application/json" \
  -d '{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}'   # 201
curl http://localhost:8080/api/transactions

curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
# X-Cache: MISS  {"from":"2025-09-01","to":"2025-09-30","total":…,"categories":[…]}

curl -X POST "http://localhost:8080/api/transactions/bulk?workers=4" -H "Content-Type: application/json" \
  -d '[{"amount":300,"category":"транспорт","date":"2025-09-12"},{"amount":100,"category":"еда","date":"2025-09-13"},{"amount":-1,"category":"кино"},{"amount":5,"category":"кино","date":"13.09.2025"}]'
# {"total":4,"accepted":2,"rejected":2,"errors":[
#   {"index":2,"error":"некорректная транзакция: сумма должна быть больше 0 (получено -1)"},
#   {"index":3,"error":"поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"13.09.2025\""}]}
```

Маппинг ошибок:

```bash
curl -X POST http://localhost:8080/api/transactions -H "Content-Type: application/json" -d '{"amount":-5,"category":""}'
# 400 {"error":"некорректная транзакция: сумма должна быть больше 0 (получено -5); категория не может быть пустой"}
curl -X POST http://localhost:8080/api/transactions -H "Content-Type: application/json" -d '{"amount":4600,"category":"еда","date":"2025-09-11"}'
# 409 {"error":"budget exceeded"}
curl "http://localhost:8080/api/reports/summary?from=2025-09-30&to=2025-09-01"
# 400 {"error":"начало периода не может быть позже конца: 2025-09-30 — 2025-09-01"}

REQUEST_TIMEOUT=1ms docker compose up -d gateway                  # таймаут → DEADLINE_EXCEEDED → 504
curl "http://localhost:8080/api/reports/summary?from=2024-01-01&to=2024-12-31"
# 504 {"error":"превышено время обработки запроса (таймаут 1ms)"}
docker compose up -d gateway                                      # вернуть REQUEST_TIMEOUT из .env
```

Что логика действительно идёт через gRPC, видно в логе Ledger — каждый вызов с кодом ответа:

```
ledger-1  | grpc /ledger.v1.LedgerService/SetBudget OK 4.888ms
ledger-1  | grpc /ledger.v1.LedgerService/ImportTransactions OK 7.258ms
ledger-1  | grpc /ledger.v1.LedgerService/AddTransaction InvalidArgument 19µs
ledger-1  | grpc /ledger.v1.LedgerService/AddTransaction FailedPrecondition 817µs
ledger-1  | ledger: отчёт за 2024-01-01 — 2024-12-31: расчёт прерван по ctx.Done() (context deadline exceeded), все горутины завершены
ledger-1  | grpc /ledger.v1.LedgerService/GetReportSummary DeadlineExceeded 827µs
```

Данные лежат в томе `pgdata` и переживают `docker compose restart` и `down`/`up`. Удалить их: `docker compose down -v`.

## Готовность `/ready` и корректное завершение (ДЗ 12)

- `GET /ping` — процесс Gateway жив (liveness). `GET /ready` — можно слать трафик (readiness): `200`, если Ledger
  отвечает `SERVING` по gRPC Health Checking Protocol, иначе `503`. Ledger сам переходит в `NOT_SERVING`,
  если перестал отвечать PostgreSQL. Healthcheck-и compose: `gateway` — `/ready`, `ledger` — `ledger -healthcheck`.
- Остановка по `SIGTERM` (`docker compose stop`/`down`, `Ctrl+C`):
  - **Gateway** — `/ready` → `503`, `http.Server.Shutdown` ждёт активные запросы до `SHUTDOWN_TIMEOUT`, затем
    закрывает gRPC-подключение;
  - **Ledger** — health → `NOT_SERVING`, `GracefulStop` ждёт активные вызовы до `SHUTDOWN_TIMEOUT` (потом `Stop`),
    затем закрывает пул PostgreSQL и Redis.

  `stop_grace_period: 15s` в compose больше `SHUTDOWN_TIMEOUT`, поэтому Docker не убьёт процесс раньше.

```bash
docker compose stop ledger && curl -i http://localhost:8080/ready    # 503 — Ledger недоступен
docker compose start ledger && sleep 3 && curl http://localhost:8080/ready   # 200 — клиент переподключился сам
docker compose logs ledger | tail -3
# Ledger: получен сигнал остановки, health → NOT_SERVING, ждём активные вызовы (до 10s)
# Ledger: gRPC-сервер остановлен
# Ledger: подключения к PostgreSQL и Redis закрыты
```

## Архитектура

```
proto/ledger/v1/ledger.proto   # контракт gRPC (источник для make proto)
ledger/
├── main.go                    # serve: env → app.Open → grpcserver.Run; флаги -status, -demo, -healthcheck
├── ledger/v1/                 # сгенерированный код (пакет ledgerv1)
├── internal/
│   ├── domain/                # сущности, Validate(), ошибки, интерфейсы репозиториев и кеша
│   ├── repository/{pg,memory,rediscache}/
│   ├── service/               # бизнес-логика: правило бюджета, конкурентный отчёт, пул воркеров импорта
│   ├── grpcserver/            # транспорт: LedgerServiceServer, ошибки → коды, health, корректная остановка (ДЗ 12)
│   ├── app/                   # сборка: env → PostgreSQL + Redis → репозитории → service.New
│   ├── db/, cache/, testdb/
└── migrations/                # Goose
gateway/
├── main.go                    # env → ledgerclient.New(LEDGER_ADDR) → api.NewRouter → HTTP-сервер, корректная остановка
├── ledger/v1/                 # сгенерированный код (тот же .proto)
└── internal/
    ├── ledgerclient/          # gRPC-клиент Ledger, health-проверка, лог подключения
    └── api/                   # DTO ↔ protobuf, обработчики, коды gRPC → HTTP, /ready, middleware
```

Зависимости внутри Ledger направлены к домену (ДЗ 8): `grpcserver → service → domain ← repository/*`,
конкретные реализации знает только `app`. Gateway зависит только от сгенерированного контракта:
`gateway → gateway/ledger/v1 ⇢ (gRPC) ⇢ ledger/internal/grpcserver`.
Правила проверяют `ledger/architecture_test.go` и `gateway/architecture_test.go`: они разбирают импорты и падают
при запрещённой зависимости. В частности, Gateway не может импортировать модуль `ledger/...`, `database/sql`, pgx и Redis.

**Что изменилось по сравнению с ДЗ 11.** Раньше Gateway подключал Ledger как библиотеку
(`replace ledger => ../ledger`, фасад `ledger/pkg/ledger`), и весь Ledger работал внутри процесса Gateway.
Теперь фасад удалён, `go.mod` Gateway не ссылается на ledger, а образ Gateway собирается из одного контекста
`./gateway`. Домен, сервис, репозитории и HTTP-контракты не менялись.

## Каналы и пакетный импорт (ДЗ 10)

- **Gateway.** `POST /api/transactions/bulk?workers=N` принимает JSON-массив транзакций в формате одиночного POST
  и передаёт его в Ledger одним gRPC-вызовом `ImportTransactions` (ДЗ 12).
  Ответ `200` со сводкой `{"total","accepted","rejected","errors":[{"index","error"}]}`, даже если часть элементов
  отклонена. При таймауте или отмене — `504` (частичные счётчики — в логе Ledger). `workers` — от 1 до 16, по умолчанию 4.
- **Ledger.** `ImportTransactions(ctx, txs, workers)` — конвейер `jobs` → пул воркеров (`sync.WaitGroup`) →
  `results` → collector. Счётчики `accepted`/`rejected` меняются через `atomic.AddInt64`, срез ошибок пополняет
  только collector. Воркеры проверяют `ctx.Done()` перед каждым заданием.
- Гонок нет: `go test ./... -race` в обоих модулях, ручная проверка на сервере, собранном с `go build -race`.

```bash
curl -X POST "http://localhost:8080/api/transactions/bulk?workers=4" -H "Content-Type: application/json" \
  -d '[{"amount":400,"category":"еда","date":"2025-09-10"},{"amount":-5,"category":"кино"}]'
# {"total":2,"accepted":1,"rejected":1,"errors":[{"index":1,"error":"некорректная транзакция: сумма должна быть больше 0 (получено -5)"}]}
```

Подробности: [gateway/README.md](gateway/README.md#пакетный-импорт-post-apitransactionsbulk-дз-10),
[ledger/README.md](ledger/README.md#пакетный-импорт-каналы-и-пул-воркеров-дз-10).

## Многопоточность и таймауты (ДЗ 9)

- **Ledger.** `GetReportSummary` считает суммы по категориям параллельно, по горутине на категорию
  (`sync.WaitGroup`), с heartbeat на `time.Ticker` раз в 300 мс. Отмена `ctx` обрывает SQL-запросы и горутины.
  Подробности в [ledger/README.md](ledger/README.md#конкурентный-расчёт-отчёта-дз-9).
- **Gateway.** Middleware `Timeout` даёт каждому запросу `context.WithTimeout`: по умолчанию **2s**,
  меняется через `REQUEST_TIMEOUT`, например `REQUEST_TIMEOUT=500ms`. При превышении API отвечает
  **`504 Gateway Timeout`** `{"error":"превышено время обработки запроса (таймаут 2s)"}`. С ДЗ 12 дедлайн уходит
  в Ledger вместе с gRPC-вызовом, и расчёт прерывается в другом процессе (`DEADLINE_EXCEEDED`).
  Эндпоинт отчёта, примеры и раздел «Таймауты запросов» — в [gateway/README.md](gateway/README.md#таймауты-запросов-дз-9).

```bash
curl "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
# {"from":"2025-09-01","to":"2025-09-30","total":1300,"categories":[{"category":"еда","total":1000,"count":3},{"category":"транспорт","total":300,"count":1}]}
```

## Запуск без Docker (ДЗ 7, обновлено в ДЗ 12)

Своя база вместо compose: в `.env` поставьте `COMPOSE_DB=0` и свой `DATABASE_URL`.

### 1. PostgreSQL и база данных

Локальный PostgreSQL:

```bash
createdb cashapp          # рабочая база
createdb cashapp_test     # база для тестов (необязательно)
```

Или в Docker:

```bash
docker run --name cashcraft-pg -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=cashapp \
  -p 5432:5432 -d postgres:16-alpine
docker exec cashcraft-pg createdb -U postgres cashapp_test
```

### 2. Redis

```bash
docker run -p 6379:6379 --name cashcraft-redis -d redis:7-alpine
```

### 3. Переменные окружения

```bash
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"
export REDIS_ADDR=localhost:6379   # по умолчанию localhost:6379
export REDIS_DB=0                  # по умолчанию 0
export REDIS_PASSWORD=             # необязательно
```

Если `DATABASE_URL` не задана, DSN собирается из `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASS`, `DB_NAME`
(по умолчанию `localhost:5432`, `postgres`/`postgres`, база `cashapp`, `sslmode=disable`).

### 4. Миграции Goose

Применяйте миграции **перед первым запуском** и после каждого изменения схемы:

```bash
go install github.com/pressly/goose/v3/cmd/goose@latest
export PATH="$PATH:$(go env GOPATH)/bin"

goose -dir ./ledger/migrations postgres "$DATABASE_URL" up       # применить
goose -dir ./ledger/migrations postgres "$DATABASE_URL" status   # посмотреть состояние
goose -dir ./ledger/migrations postgres "$DATABASE_URL" down     # откатить последнюю миграцию
```

Или через Makefile: `make migrate-up`, `make migrate-status`, `make migrate-down` (переменная `DATABASE_URL`).

### 5. Запуск сервисов

Только после успешного `goose up`. Сначала Ledger, потом Gateway (в двух терминалах):

```bash
make run-ledger     # cd ledger && DATABASE_URL=… GRPC_PORT=50051 go run .  — gRPC-сервер на :50051
make run-gateway    # cd gateway && LEDGER_ADDR=localhost:50051 go run .     — HTTP API на :8080
```

```
ledger: подключено к PostgreSQL postgres://postgres:xxxxx@localhost:5432/cashapp?sslmode=disable (пул: max open 10, max idle 5)
ledger: подключено к Redis localhost:6379 (db 0)
Ledger: gRPC-сервер слушает [::]:50051 (сервис ledger.v1.LedgerService)

Gateway listening on [::]:8080
Gateway: подключено к Ledger localhost:50051 (gRPC)
```

Если база недоступна или миграции не применены, Ledger выводит понятное сообщение и завершается с кодом 1:

```
Ledger не запущен: в базе нет таблицы budgets: ... Примените миграции: goose -dir ./ledger/migrations postgres "$DATABASE_URL" up
```

Gateway в БД не ходит и стартует, даже если Ledger ещё не запущен: пока Ledger недоступен, `/ready` отвечает `503`,
а API — `500`. Состояние базы без gRPC-сервера показывает `cd ledger && go run . -status`.

### 6. Проверка через cURL

```bash
# Бюджет: 201, строка появляется в budgets
curl -i -X POST http://localhost:8080/api/budgets \
  -H "Content-Type: application/json" -d '{"category":"еда","limit":5000}'
psql "$DATABASE_URL" -c "SELECT * FROM budgets"

# Транзакция в пределах лимита: 201, строка появляется в expenses
curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}'
psql "$DATABASE_URL" -c "SELECT * FROM expenses"

# Превышение лимита: 409 {"error":"budget exceeded"}, вставки нет
curl -i -X POST http://localhost:8080/api/transactions \
  -H "Content-Type: application/json" \
  -d '{"amount":4600,"category":"еда","description":"банкет","date":"2025-09-12"}'
psql "$DATABASE_URL" -c "SELECT count(*) FROM expenses"   # по-прежнему 1

# Списки — из БД
curl http://localhost:8080/api/transactions
curl http://localhost:8080/api/budgets

# Отчёт два раза подряд: первый считается в БД (X-Cache: MISS), второй берётся из Redis (X-Cache: HIT)
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
docker exec cashcraft-redis redis-cli TTL report:summary:2025-09-01:2025-09-30   # ≤ 30
```

Ответ отчёта:

```
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
X-Cache: HIT

{"from":"2025-09-01","to":"2025-09-30","total":450,"categories":[{"category":"еда","total":450,"count":1}]}
```

### 7. Данные переживают перезапуск

Остановите Gateway (`Ctrl+C`), запустите снова и повторите `GET /api/transactions` и `GET /api/budgets`:
ответы те же, новые транзакции получают следующий `id` из последовательности БД.
Запуск `cd ledger && go run . -status` показывает те же бюджеты и транзакции из базы.

## Структура

```
.
├── proto/ledger/v1/ledger.proto   # контракт gRPC (ДЗ 12)
├── docker-compose.yml             # db + redis + ledger (gRPC) + gateway (HTTP)
├── .env.example                   # все переменные окружения стенда
├── Makefile                       # build, test, migrate-*, compose-*, logs, proto … (make help)
├── gateway/                       # HTTP-шлюз и gRPC-клиент; README_DEPLOY.md — деплой на ВМ
│   ├── Dockerfile                 # двухэтапная сборка, контекст ./gateway
│   ├── go.mod                     # grpc, protobuf; модуля ledger здесь нет
│   ├── main.go, ledger/v1/, internal/{api,ledgerclient}/
│   └── architecture_test.go       # Gateway не импортирует модуль ledger
└── ledger/                        # бизнес-логика и gRPC-сервер
    ├── Dockerfile                 # двухэтапная сборка, EXPOSE 50051
    ├── main.go, ledger/v1/, internal/{domain,service,repository,grpcserver,app,…}/
    ├── migrations/                # миграции Goose
    ├── budgets.json               # пример бюджетов для -budgets / -demo
    └── architecture_test.go       # направление зависимостей между слоями
```

## Gateway — REST API (ДЗ 1, 5, 7, 9, 10)

| Метод | Путь                   | Описание                                   | Успех |
|-------|------------------------|--------------------------------------------|-------|
| GET   | `/ping`                | процесс жив (liveness)                     | `200` `{"message":"pong"}` |
| GET   | `/ready`               | готов к трафику: Ledger отвечает (ДЗ 12)   | `200` `{"status":"ready"}`, иначе `503` |
| POST  | `/api/transactions`    | создать транзакцию                         | `201` транзакция |
| GET   | `/api/transactions`    | список транзакций (новые первыми)          | `200` массив (`[]`, если пусто) |
| POST  | `/api/transactions/bulk?workers=N` | пакетный импорт (ДЗ 10)        | `200` `{total, accepted, rejected, errors}` |
| POST  | `/api/budgets`         | создать бюджет или обновить лимит          | `201` бюджет |
| GET   | `/api/budgets`         | список бюджетов                            | `200` массив (`[]`, если пусто) |
| GET   | `/api/reports/summary` | расходы по категориям за период (ДЗ 7)    | `200` отчёт + заголовок `X-Cache: HIT/MISS` |

Параметры отчёта: `from`, `to` в формате `ГГГГ-ММ-ДД`, обе даты включаются в период.
По умолчанию берётся период с 1-го числа текущего месяца по сегодня.

Все ответы приходят с `Content-Type: application/json; charset=utf-8`. Ошибки возвращаются в формате `{"error":"..."}`:

| Статус | Когда |
|--------|-------|
| `400` | ошибка валидации (`Validate()`), битый JSON, неверный тип или неизвестное поле, неверная дата, `from` > `to` |
| `409` | транзакция превышает бюджет категории: `{"error":"budget exceeded"}` |
| `404` / `405` | неизвестный маршрут / неподдерживаемый метод (с заголовком `Allow`) |
| `413` | тело запроса больше 1 МБ |
| `504` | запрос не уложился в таймаут (`REQUEST_TIMEOUT`, по умолчанию 2s) или отменён клиентом (ДЗ 9) |
| `500` | ошибка БД, Ledger недоступен или другая внутренняя ошибка: `{"error":"internal server error"}`, причина пишется в лог |
| `503` | только `/ready`: Ledger не готов или идёт остановка |

Поля JSON:

- транзакция: `amount` (> 0, не больше 2 знаков после запятой), `category` (непустая строка), `description`,
  `date` (`ГГГГ-ММ-ДД`, по умолчанию сегодня). В ответе ещё есть `id`;
- бюджет: `category` (непустая строка), `limit` (> 0, не больше 2 знаков после запятой).

Категории хранятся в нижнем регистре без пробелов по краям: «Еда», «еда» и « ЕДА » — одна категория.

Middleware на всех маршрутах: `Logging` (метод, путь, статус, длительность), `Recover` (паника → 500), `JSONContentType`.
DTO отделены от сообщений gRPC и преобразуются функциями `ToProto()` / `New...Response()`.

## Ledger — PostgreSQL и Redis (ДЗ 7)

### Схема

```sql
-- 00001_create_budgets.sql
CREATE TABLE budgets (
    id           SERIAL PRIMARY KEY,
    category     TEXT UNIQUE NOT NULL,
    limit_amount NUMERIC(14, 2) NOT NULL CHECK (limit_amount > 0)
);
-- 00002_create_expenses.sql
CREATE TABLE expenses (
    id          SERIAL PRIMARY KEY,
    amount      NUMERIC(14, 2) NOT NULL CHECK (amount <> 0),
    category    TEXT NOT NULL,
    description TEXT,
    date        DATE NOT NULL
);
CREATE INDEX expenses_category_date_idx ON expenses (category, date);
```

Goose хранит Up и Down в одном файле (`-- +goose Up` / `-- +goose Down`), поэтому каждая таблица — отдельный SQL-файл миграции.

### Методы сервиса и SQL

| Метод `Service` | Что делает сервис | Репозиторий и SQL (`repository/pg`) |
|-----------------|-------------------|-------------------------------------|
| `SetBudget(ctx, b) (Budget, error)` | `Validate()`, нормализация категории | `BudgetRepository.Upsert`: `INSERT … ON CONFLICT (category) DO UPDATE SET limit_amount = EXCLUDED.limit_amount` |
| `GetBudget(ctx, category)` | нормализация категории | `BudgetRepository.GetByCategory`: `SELECT limit_amount FROM budgets WHERE category = $1` |
| `ListBudgets(ctx)` | — | `BudgetRepository.List`: `SELECT category, limit_amount FROM budgets ORDER BY category` (через декоратор с кешем `budgets:all`) |
| `AddTransaction(ctx, tx) (Transaction, error)` | `Validate()`, нормализация, затем в `TxManager.WithinTx`: бюджет → потрачено → `spent + amount ≤ limit` → запись | `GetByCategory` (в транзакции — `FOR UPDATE`), `ExpenseRepository.SumByCategory`: `SELECT COALESCE(SUM(amount),0) …`, `Add`: `INSERT … RETURNING id` |
| `ListTransactions(ctx)` | — | `ExpenseRepository.List`: `SELECT … FROM expenses ORDER BY date DESC, id DESC` |
| `SpentByCategory(ctx, category)` | нормализация категории | `ExpenseRepository.SumByCategory` |
| `GetReportSummary(ctx, from, to)` | проверка периода, кеш `ReportCache`, горутины + `WaitGroup` + heartbeat, итог | `CategoriesInPeriod` (`SELECT DISTINCT category`), затем параллельно по горутине на категорию `SumByCategoryInPeriod` (`SUM(amount), COUNT(*)`) |
| `LoadBudgets(ctx, r)` | разбор JSON, `Validate()` всех элементов, затем `SetBudget` | — |
| `ImportTransactions(ctx, txs, workers)` | каналы `jobs`/`results`, пул воркеров + `WaitGroup`, collector, `atomic` счётчики; каждый элемент — как `AddTransaction` | те же, что у `AddTransaction` |

Если бюджета для категории нет, транзакция добавляется без лимита, как и в предыдущих ДЗ.
Бизнес-правило проверяет сервис, но шаги выполняются внутри `TxManager.WithinTx`. В PostgreSQL это одна
SQL-транзакция, в которой `GetByCategory` блокирует строку бюджета (`FOR UPDATE`). Поэтому параллельные запросы
по одной категории не могут вместе превысить лимит, это проверено тестом.

Пул соединений: `SetMaxOpenConns(10)`, `SetMaxIdleConns(5)`, `SetConnMaxLifetime(30m)`, `SetConnMaxIdleTime(5m)`.

### Кеш Redis

| Ключ | Значение | TTL | Сброс |
|------|----------|-----|-------|
| `report:summary:<from>:<to>` | отчёт в JSON | 30 с | только по TTL: в течение 30 секунд отчёт может не учитывать новые транзакции |
| `budgets:all` | список бюджетов в JSON | 30 с | `DEL` после каждого `SetBudget` |

Кеш подключает фабрика `app`: отчёты — через интерфейс `domain.ReportCache`, список бюджетов —
декоратором `rediscache.BudgetRepository` вокруг репозитория PostgreSQL. Gateway о кеше не знает. Если Redis недоступен при старте, Ledger пишет предупреждение и работает
напрямую с PostgreSQL. Ошибки Redis во время работы тоже не ломают запросы: данные читаются из БД.

## ДЗ 2–4: бизнес-логика Ledger

- **ДЗ 2.** `Transaction{ID, Amount, Category, Description, Date}`, `AddTransaction`, `ListTransactions`.
- **ДЗ 3.** `Budget{Category, Limit}`, `SetBudget`, запрет превышения бюджета (`ErrBudgetExceeded`,
  проверяется через `errors.Is`), можно потратить ровно до лимита. Суммы сравниваются с точностью до копеек.
  `LoadBudgets(io.Reader)` загружает JSON-массив бюджетов с понятными ошибками.
  Если хотя бы один элемент некорректен, бюджеты из файла не применяются.
- **ДЗ 4.** Интерфейс `Validatable { Validate() error }`, реализации для `Transaction` и `Budget`,
  `CheckValid(v Validatable)`. `Validate()` не логирует и возвращает `*ValidationError` со всеми проблемами сразу:
  ```
  некорректная транзакция: сумма должна быть больше 0 (получено -300); категория не может быть пустой; дата не указана
  ```

С ДЗ 8 эти операции — методы интерфейса `Service` (`SetBudget`, `AddTransaction`, `LoadBudgets(ctx, r)` …),
а модели и `Validate()` лежат в `internal/domain`.

Консольная демонстрация этих сценариев работает на сервисе в памяти (`app.NewInMemory()`) и базу не трогает:

```bash
cd ledger && go run . -demo
```

## Тестирование (ДЗ 6, обновлено в ДЗ 7–12)

```bash
make test       # все тесты без внешних сервисов: репозитории в памяти, Redis — miniredis
make test-db    # то же + тесты против PostgreSQL (TEST_DATABASE_URL), пакеты по очереди (-p 1)
make cover      # cover.out и cover.html в каждом модуле
```

Вручную, в папке модуля:

```bash
go test -race ./...
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" go test -race -p 1 ./...
```

С внедрением зависимостей тесты больше не делят глобальное хранилище (`ledger.Reset()` удалён):
каждый тест собирает свой экземпляр сервиса.

| Где | Что проверяется |
|-----|-----------------|
| `ledger/internal/domain` | таблицы `Validate()`, `CheckValid`, ограничения `NUMERIC(14,2)` |
| `ledger/internal/service` | правило бюджета, нормализация, отчёт и кеш (miniredis), `LoadBudgets`, 50 параллельных транзакций; заглушки репозиториев: ошибки хранилища, вызов `WithinTx`. С `TEST_DATABASE_URL` те же тесты идут через `repository/pg` |
| `ledger/internal/repository/pg` | SQL, порядок, NULL в описании, CHECK/UNIQUE, сохранность, откат `WithinTx`, блокировка `FOR UPDATE` (нужна `TEST_DATABASE_URL`) |
| `ledger/internal/repository/memory`, `rediscache` | реализации в памяти, кеш отчётов, декоратор `budgets:all` |
| `ledger/internal/app` | фабрика: ошибки подключения (пароль скрыт), `ctx` уходит в `Ping`, сборка с PostgreSQL и Redis, без Redis, `close` |
| `ledger/internal/grpcserver` | gRPC через `bufconn` поверх сервиса в памяти: сценарии бюджет → транзакция → превышение, все `INVALID_ARGUMENT`, отчёт (`totals`, `categories`), импорт, дедлайн → `DEADLINE_EXCEEDED`, `INTERNAL` без деталей; health вслед за БД, корректная остановка, `GRPC_PORT`/`SHUTDOWN_TIMEOUT` |
| `gateway/internal/api` | подменный `LedgerServiceClient`: DTO → gRPC-запрос, ответ → JSON, таблица «код gRPC → HTTP», ошибки разбора до Ledger не доходят; настоящий gRPC (`bufconn`): дедлайн доходит до сервера; `/ready` |
| `gateway` (`main_test.go`), `gateway/internal/ledgerclient` | конфигурация из env, корректная остановка HTTP-сервера, health-проверка Ledger, лог подключения |
| `*/architecture_test.go` | направление зависимостей |

Тестовой базе нужны применённые миграции. Тесты очищают таблицы, поэтому имя базы обязано содержать `test`.

**Покрытие тестами:**

| Модуль | Без БД (`make test`) | Вместе с прогоном на PostgreSQL |
|--------|---------------------|---------------------------------|
| ledger | 77.5% (`grpcserver` — 96.5%) | **91.1%** (замер ДЗ 8–11) |
| gateway | **95.0%** | — |

Сгенерированный код (`*/ledger/v1`) в покрытие не входит. Без БД не выполняется код `repository/pg` и сборки поверх PostgreSQL в `app`, поэтому для Ledger полную картину
даёт сумма двух прогонов: `go test -cover -coverpkg=./... ./... -args -test.gocoverdir=DIR` для каждого режима,
затем `go tool covdata percent -i=DIR1,DIR2`. Не покрыты `main()` (флаги, сигналы) и редкие ветки ошибок БД.
