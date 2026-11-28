# Домашние задания по Go — Gateway и Ledger

Два Go-сервиса в одном репозитории, у каждого свой `go.mod`:

- **Ledger** — бизнес-логика: транзакции, бюджеты, валидация, отчёты. Данные хранятся в PostgreSQL (ДЗ 7),
  отчёты кешируются в Redis на 30 секунд. **С ДЗ 8 Ledger разделён на слои: domain → repository → service.**
- **Gateway** — HTTP-шлюз (REST API). Он получает готовый сервис Ledger из фабрики и вызывает его методы.
  Про базу данных Gateway не знает. HTTP-контракты, DTO и формат ошибок те же, что в ДЗ 5.

Подробнее о каждом сервисе: [ledger/README.md](ledger/README.md), [gateway/README.md](gateway/README.md).

Нужны: **Go 1.26+**, PostgreSQL 14+, Redis 7, утилита миграций [Goose](https://github.com/pressly/goose).
Или Docker: стенд из PostgreSQL, Redis и Gateway запускается через `docker compose` (см. «Docker и Docker Compose»).

## Архитектура (ДЗ 8)

```
ledger/
├── internal/
│   ├── domain/            # сущности Transaction, Budget, ReportSummary + Validate(), ошибки,
│   │                      #   интерфейсы BudgetRepository, ExpenseRepository, TxManager, ReportCache
│   ├── repository/
│   │   ├── pg/            # реализация интерфейсов на PostgreSQL (SQL из ДЗ 7)
│   │   ├── memory/        # реализация в памяти (тесты, -demo)
│   │   └── rediscache/    # кеш отчётов и декоратор BudgetRepository с кешем budgets:all
│   ├── service/           # интерфейс Service и его реализация: валидация, нормализация, правило бюджета,
│   │                      #   конкурентный отчёт (горутины, WaitGroup, heartbeat)
│   ├── app/               # слой сборки: конфигурация из env → sql.Open + Ping → репозитории → service.New
│   ├── db/, cache/        # подключение к PostgreSQL (pgx, пул) и клиент Redis
│   └── testdb/            # помощник для тестов против тестовой базы
└── pkg/ledger/            # публичный вход для Gateway: Service, фабрика New, доменные типы и ошибки
gateway/
├── main.go                # ledger.New(ctx) → api.NewHandler(svc) → api.NewRouter(h) → HTTP-сервер
└── internal/api/          # DTO, обработчики (структура Handler с полем svc), маршруты, middleware (вкл. Timeout)
```

Зависимости направлены внутрь, к домену:

```
gateway ──► ledger/pkg/ledger ──► internal/app ──► internal/service ──► internal/domain
                                       │                                    ▲
                                       └──► internal/repository/{pg,memory,rediscache} ──┘
```

- **domain** ни от чего не зависит: в нём нет SQL, Redis и HTTP.
- **repository/\*** зависят от domain, но не от сервиса, Gateway и HTTP.
- **service** зависит только от domain. С данными он работает через интерфейсы, полученные в конструкторе
  `service.New(budgets, expenses, txManager, reportCache)`.
- **app** — единственное место, где известны реализации: здесь сервис собирается из конкретных репозиториев.
- **Gateway** импортирует только `ledger/pkg/ledger`, без `database/sql`, `pgx`, `repository/*` и Redis.

Правила проверяет тест: `ledger/architecture_test.go` и `gateway/architecture_test.go` разбирают импорты
и падают при запрещённой зависимости.

**Зачем `pkg/ledger`.** Go не даёт другому модулю импортировать пакеты `internal/`. Поэтому Gateway не может
взять `ledger/internal/service` напрямую. `pkg/ledger` — тонкий фасад:

- `type Service = service.Service`;
- фабрика `New` вызывает `app.New`;
- псевдонимы доменных типов и ошибок, так что `errors.Is` и `errors.As` работают как с оригиналами.

Репозитории остаются в `internal/`, поэтому компилятор не даст Gateway до них добраться.

### Как инициализируется сервис в Gateway

```go
// gateway/main.go
svc, closeFn, err := ledger.New(ctx) // env → DSN → sql.Open("pgx") → Ping(ctx) → репозитории → сервис
if err != nil {
    return err                       // main: log.Fatalf("Gateway не запущен: %v", err), код выхода 1
}
defer closeFn()                      // закрывает пул PostgreSQL и клиент Redis

return run(ctx, addr, api.NewRouter(api.NewHandler(svc)), nil)
```

Фабрика принимает `context.Context` и передаёт его в `Ping`. Миграции она не запускает: это по-прежнему шаг `goose up`.
Если Redis недоступен, фабрика пишет предупреждение и собирает сервис без кеша.
Обработчики вызывают методы интерфейса (`h.svc.AddTransaction(r.Context(), tx)` и т. д.) и переводят ошибки сервиса
в HTTP-статусы: `*ValidationError` → 400, `ErrBudgetExceeded` → 409, остальное → 500.

## Docker и Docker Compose (ДЗ 11)

Локальный стенд — [docker-compose.yml](docker-compose.yml):

| Сервис | Образ | Что делает |
|--------|-------|------------|
| `db` | `postgres:18-alpine` | `POSTGRES_USER`/`POSTGRES_PASSWORD`/`POSTGRES_DB` (по умолчанию `cashapp`/`cashapp`/`cashapp`), том `pgdata`, healthcheck `pg_isready` |
| `redis` | `redis:7-alpine` | кеш отчётов (ДЗ 7), healthcheck `redis-cli ping` |
| `gateway` | сборка `./gateway/Dockerfile` | порт `8080:8080`, `DATABASE_URL=postgres://cashapp:cashapp@db:5432/cashapp?sslmode=disable`, `REDIS_ADDR=redis:6379`, `depends_on: db, redis` с `condition: service_healthy`, healthcheck `wget -qO- http://localhost:8080/ping` |

Внутри сети compose сервисы видят друг друга по именам: база — `db:5432`, Redis — `redis:6379`.
База называется `cashapp`, как в ДЗ 7 (в примере задания — `cashcraft`). Имя меняется переменной `POSTGRES_DB`
в `.env`, а `DATABASE_URL` Gateway собирается из тех же переменных.
Ledger в compose не запускается: он работает как библиотека внутри Gateway, отдельный контейнер появится в ДЗ 12.

### Порядок запуска

Нужны Docker с Compose v2 и [Goose](https://github.com/pressly/goose) на хосте (`go install github.com/pressly/goose/v3/cmd/goose@latest`).

**1. Запустить PostgreSQL и дождаться healthy:**

```bash
docker compose up -d db
docker compose ps db            # STATUS: Up … (healthy)
# или одной командой, которая ждёт healthcheck: docker compose up -d --wait db
```

**2. Применить миграции Goose** к базе в compose через проброшенный порт 5432 (как в ДЗ 7):

```bash
goose -dir ./ledger/migrations postgres \
  "postgres://cashapp:cashapp@localhost:5432/cashapp?sslmode=disable" up
```

Без этого шага Gateway не стартует. В `docker compose ps` он будет в состоянии `Restarting`, а в
`docker compose logs gateway` появится `в базе нет таблицы budgets … Примените миграции`. После `goose up`
он поднимется сам благодаря `restart: unless-stopped`.

**3. Запустить Gateway** (Redis поднимется как зависимость):

```bash
docker compose up -d gateway    # при первом запуске соберёт образ; после изменений кода: --build
docker compose ps
```

```
NAME                IMAGE                    SERVICE   STATUS                    PORTS
cashapp-db-1        postgres:18-alpine       db        Up 16 seconds (healthy)   0.0.0.0:5432->5432/tcp
cashapp-gateway-1   cashapp-gateway:latest   gateway   Up 5 seconds (healthy)    0.0.0.0:8080->8080/tcp
cashapp-redis-1     redis:7-alpine           redis     Up 10 seconds (healthy)   6379/tcp
```

**4. Проверить эндпоинты:**

```bash
curl http://localhost:8080/ping                                   # {"message":"pong"}
docker compose exec gateway wget -qO- http://localhost:8080/ping  # изнутри контейнера

curl -X POST http://localhost:8080/api/budgets -H "Content-Type: application/json" \
  -d '{"category":"еда","limit":5000}'                             # 201
curl http://localhost:8080/api/budgets                            # [{"category":"еда","limit":5000}]

curl -X POST http://localhost:8080/api/transactions -H "Content-Type: application/json" \
  -d '{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}'   # 201, id 1
curl http://localhost:8080/api/transactions

curl -X POST "http://localhost:8080/api/transactions/bulk?workers=4" -H "Content-Type: application/json" \
  -d '[{"amount":300,"category":"транспорт","date":"2025-09-12"},{"amount":100,"category":"еда","date":"2025-09-13"},{"amount":-1,"category":"кино"}]'
# {"total":3,"accepted":2,"rejected":1,"errors":[{"index":2,"error":"некорректная транзакция: сумма должна быть больше 0 (получено -1)"}]}

curl -i "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
# X-Cache: MISS
# {"from":"2025-09-01","to":"2025-09-30","total":850,"categories":[{"category":"еда","total":550,"count":2},{"category":"транспорт","total":300,"count":1}]}

docker compose exec db psql -U cashapp -d cashapp -c "SELECT * FROM expenses"   # данные в БД
```

Данные лежат в томе `pgdata` и переживают `docker compose restart` и `down`/`up`. Полностью удалить их можно
командой `docker compose down -v`.

То же через Makefile: `make compose-db`, `make compose-migrate`, `make compose-up`, `make compose-ps`, `make compose-down`.

### Если порт 5432 или 8080 занят

Порты на хосте задаются переменными `DB_HOST_PORT` (по умолчанию 5432) и `GATEWAY_HOST_PORT` (8080).
Удобнее всего положить их в `.env` рядом с `docker-compose.yml` (пример — [.env.example](.env.example)).
Тогда все команды `docker compose` и `make` используют одно и то же значение:

```bash
cp .env.example .env && sed -i '' 's/DB_HOST_PORT=5432/DB_HOST_PORT=5433/' .env   # на Linux: sed -i
docker compose up -d --wait db
goose -dir ./ledger/migrations postgres "postgres://cashapp:cashapp@localhost:5433/cashapp?sslmode=disable" up
```

Если задавать порт только в одной команде (`DB_HOST_PORT=5433 docker compose up -d db`), то следующая команда
без переменной пересоздаст контейнер `db` с портом 5432. Данные не пропадут, они в томе, но порт поменяется.

### Образы по отдельности

```bash
# Gateway собирается из ./gateway, но ему нужны и исходники Ledger (replace ledger => ../ledger),
# поэтому они передаются вторым именованным контекстом (в compose — build.additional_contexts).
docker build --build-context ledger=./ledger -t cashapp-gateway ./gateway
docker build -t cashapp-ledger ./ledger            # или: make docker-build

# Gateway при старте подключается к БД (ДЗ 8), поэтому для docker run нужна база,
# например db из compose (сеть cashapp_default):
docker run --rm -p 8080:8080 --network cashapp_default \
  -e DATABASE_URL="postgres://cashapp:cashapp@db:5432/cashapp?sslmode=disable" -e REDIS_ADDR=redis:6379 \
  cashapp-gateway
curl http://localhost:8080/ping                    # {"message":"pong"}

docker run --rm cashapp-ledger -demo               # Ledger: демонстрация в памяти, без БД
```

Оба Dockerfile двухэтапные:

- **builder** — `golang:1.26-alpine` (версия Go из `go.mod`). Сначала копируются `go.mod`/`go.sum` и выполняется
  `go mod download`, поэтому слой зависимостей кешируется. Затем копируются исходники и собирается бинарь:
  `CGO_ENABLED=0 go build -ldflags "-s -w"`.
- **runner** — `alpine:3.22`, рабочая директория `/app`, только бинарь, непривилегированный пользователь `app`.
  Команда запуска в exec-форме, поэтому `docker stop` присылает SIGTERM прямо Gateway, и он корректно
  завершает запросы и закрывает пул БД.

Размер образов — около 30 МБ.

## Каналы и пакетный импорт (ДЗ 10)

- **Gateway.** `POST /api/transactions/bulk?workers=N` принимает JSON-массив транзакций в формате одиночного POST.
  Ответ `200` со сводкой `{"total","accepted","rejected","errors":[{"index","error"}]}`, даже если часть элементов
  отклонена. При таймауте или отмене — `504` с частичным результатом. `workers` — от 1 до 16, по умолчанию 4.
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
  **`504 Gateway Timeout`** `{"error":"превышено время обработки запроса (таймаут 2s)"}`.
  Эндпоинт отчёта, примеры и раздел «Таймауты запросов» — в [gateway/README.md](gateway/README.md#таймауты-запросов-дз-9).

```bash
curl "http://localhost:8080/api/reports/summary?from=2025-09-01&to=2025-09-30"
# {"from":"2025-09-01","to":"2025-09-30","total":1300,"categories":[{"category":"еда","total":1000,"count":3},{"category":"транспорт","total":300,"count":1}]}
```

## Быстрый старт (ДЗ 7)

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

Только после успешного `goose up`:

```bash
cd ledger  && go run .   # проверяет подключение к PostgreSQL и Redis и показывает данные из БД
cd gateway && go run .   # HTTP API на :8080
```

```
ledger: подключено к PostgreSQL postgres://postgres:xxxxx@localhost:5432/cashapp?sslmode=disable (пул: max open 10, max idle 5)
ledger: подключено к Redis localhost:6379 (db 0)
Gateway listening on [::]:8080
```

Если база недоступна или миграции не применены, сервис выводит понятное сообщение и завершается с кодом 1:

```
Gateway не запущен: в базе нет таблицы budgets: ... Примените миграции: goose -dir ./ledger/migrations postgres "$DATABASE_URL" up
```

> **Как связаны процессы.** Gateway получает сервис Ledger из фабрики `ledger.New`, поэтому код Ledger
> и подключение к PostgreSQL/Redis работают внутри процесса Gateway. Отдельный процесс `ledger`
> собирает такой же сервис через `app.New` и показывает состояние той же базы. gRPC-сервер появится в следующих темах.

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
Запуск `cd ledger && go run .` показывает те же бюджеты и транзакции из базы.

## Структура

```
.
├── docker-compose.yml             # db (PostgreSQL) + redis + gateway (ДЗ 11)
├── .env.example                  # переменные compose: пользователь, пароль, база, порты
├── Makefile                      # test, test-db, cover, migrate-*, docker-build, compose-*
├── gateway/                      # HTTP-шлюз (REST API)
│   ├── Dockerfile                # двухэтапная сборка (контексты ./gateway + ledger)
│   ├── go.mod                    # require ledger + replace ledger => ../ledger
│   ├── main.go                   # фабрика ledger.New + HTTP-сервер на :8080, остановка по Ctrl+C
│   ├── architecture_test.go      # Gateway импортирует из Ledger только pkg/ledger
│   └── internal/api/             # DTO, Handler, маршруты, middleware и их тесты
└── ledger/
    ├── Dockerfile                # двухэтапная сборка
    ├── go.mod
    ├── main.go                   # app.New + вывод состояния БД; -demo — демонстрация ДЗ 3–4 в памяти
    ├── architecture_test.go      # направление зависимостей между слоями
    ├── budgets.json              # пример бюджетов для -budgets / -demo
    ├── migrations/               # миграции Goose (00001_create_budgets.sql, 00002_create_expenses.sql)
    ├── internal/                 # domain, repository/{pg,memory,rediscache}, service, app, db, cache, testdb
    └── pkg/ledger/               # публичный фасад для Gateway
```

## Gateway — REST API (ДЗ 1, 5, 7, 9, 10)

| Метод | Путь                   | Описание                                   | Успех |
|-------|------------------------|--------------------------------------------|-------|
| GET   | `/ping`                | проверка доступности                       | `200` `{"message":"pong"}` |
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
| `500` | ошибка БД или другая внутренняя ошибка: `{"error":"internal server error"}`, причина пишется в лог |

Поля JSON:

- транзакция: `amount` (> 0, не больше 2 знаков после запятой), `category` (непустая строка), `description`,
  `date` (`ГГГГ-ММ-ДД`, по умолчанию сегодня). В ответе ещё есть `id`;
- бюджет: `category` (непустая строка), `limit` (> 0, не больше 2 знаков после запятой).

Категории хранятся в нижнем регистре без пробелов по краям: «Еда», «еда» и « ЕДА » — одна категория.

Middleware на всех маршрутах: `Logging` (метод, путь, статус, длительность), `Recover` (паника → 500), `JSONContentType`.
DTO отделены от доменных моделей и преобразуются функциями `ToDomain()` / `New...Response()`.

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

## Тестирование (ДЗ 6, обновлено в ДЗ 7–10)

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
| `gateway/internal/api` | cURL-сценарии ДЗ 5 через `httptest` поверх `ledger.NewInMemory()`; заглушка `ledger.Service`: `X-Cache: HIT`, 500 при ошибке БД, соответствие ошибок статусам |
| `*/architecture_test.go` | направление зависимостей |

Тестовой базе нужны применённые миграции. Тесты очищают таблицы, поэтому имя базы обязано содержать `test`.

**Покрытие тестами:**

| Модуль | Без БД (`make test`) | Вместе с прогоном на PostgreSQL |
|--------|---------------------|---------------------------------|
| ledger | 75.0% | **91.1%** |
| gateway | **92.9%** | — |

Без БД не выполняется код `repository/pg` и сборки поверх PostgreSQL в `app`, поэтому для Ledger полную картину
даёт сумма двух прогонов: `go test -cover -coverpkg=./... ./... -args -test.gocoverdir=DIR` для каждого режима,
затем `go tool covdata percent -i=DIR1,DIR2`. Не покрыты `main()` (флаги, сигналы) и редкие ветки ошибок БД.
