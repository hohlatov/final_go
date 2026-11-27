# Домашние задания по Go — Gateway и Ledger

Два Go-сервиса в одном репозитории, у каждого свой `go.mod`:

- **Ledger** — бизнес-логика: транзакции, бюджеты, валидация, отчёты.
  **С ДЗ 7 данные хранятся в PostgreSQL**, а отчёты кешируются в Redis на 30 секунд.
- **Gateway** — HTTP-шлюз (REST API). Он обращается к тем же эндпоинтам, что и в ДЗ 5,
  контракты не изменились, но **данные теперь читаются и пишутся в PostgreSQL** и переживают перезапуск.

Подробнее о каждом сервисе: [ledger/README.md](ledger/README.md), [gateway/README.md](gateway/README.md).

Нужны: **Go 1.26+**, PostgreSQL 14+, Redis 7, утилита миграций [Goose](https://github.com/pressly/goose).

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

> **Как связаны процессы.** Gateway импортирует пакет `ledger/pkg/ledger` (ДЗ 5), поэтому код Ledger
> и подключение к PostgreSQL/Redis работают внутри процесса Gateway. Отдельный процесс `ledger`
> подключается к той же базе и показывает её состояние. gRPC-сервер появится в следующих темах.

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
├── Makefile                      # test, test-db, cover, migrate-up/down/status, redis-up
├── gateway/                      # HTTP-шлюз (REST API)
│   ├── go.mod                    # require ledger + replace ledger => ../ledger
│   ├── main.go                   # ledger.Connect() + HTTP-сервер на :8080, остановка по Ctrl+C
│   └── internal/api/             # DTO, обработчики, маршруты, middleware и их тесты
└── ledger/                       # бизнес-логика
    ├── go.mod
    ├── main.go                   # подключение к БД и вывод состояния; -demo — демонстрация ДЗ 3–4
    ├── budgets.json              # пример бюджетов для -budgets / -demo
    ├── migrations/               # миграции Goose
    │   ├── 00001_create_budgets.sql
    │   └── 00002_create_expenses.sql
    ├── internal/
    │   ├── db/                   # DSN из env, sql.Open("pgx"), Ping, настройки пула
    │   └── cache/                # клиент Redis (go-redis/v9), JSON + TTL
    └── pkg/ledger/               # пакет, который импортирует Gateway
        ├── transaction.go, budget.go, validation.go   # модели и Validate()
        ├── ledger.go             # публичные операции и бизнес-правила
        ├── report.go             # GetReportSummary с кешем Redis
        ├── connect.go            # Connect()/Close()
        ├── store.go              # интерфейс хранилища
        ├── postgres_store.go     # хранилище в PostgreSQL
        ├── memory_store.go       # хранилище в памяти (тесты и -demo)
        ├── loader.go, reset.go
        └── *_test.go
```

## Gateway — REST API (ДЗ 1, 5, 7)

| Метод | Путь                   | Описание                                   | Успех |
|-------|------------------------|--------------------------------------------|-------|
| GET   | `/ping`                | проверка доступности                       | `200` `{"message":"pong"}` |
| POST  | `/api/transactions`    | создать транзакцию                         | `201` транзакция |
| GET   | `/api/transactions`    | список транзакций (новые первыми)          | `200` массив (`[]`, если пусто) |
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

### Функции и SQL

| Функция | Что делает |
|---------|------------|
| `SetBudget(b) error` | `b.Validate()`, затем UPSERT: `INSERT … ON CONFLICT (category) DO UPDATE SET limit_amount = EXCLUDED.limit_amount`; сбрасывает кеш `budgets:all` |
| `ListBudgets() ([]Budget, error)` | `SELECT category, limit_amount FROM budgets ORDER BY category`; кешируется в `budgets:all` на 30 с |
| `AddTransaction(tx) error`, `CreateTransaction(tx) (Transaction, error)` | `tx.Validate()`, затем в одной SQL-транзакции: `SELECT limit_amount … FOR UPDATE` → `SELECT COALESCE(SUM(amount),0)` → если `spent + amount > limit`, то `budget exceeded` без вставки → иначе `INSERT … RETURNING id` |
| `ListTransactions() ([]Transaction, error)` | `SELECT id, amount, category, description, date FROM expenses ORDER BY date DESC, id DESC` |
| `GetReportSummary(ctx, from, to)` | `SUM(amount) … GROUP BY category` за период, кешируется в Redis |

Если бюджета для категории нет, транзакция добавляется без лимита, как и в предыдущих ДЗ.
Шаги проверки лимита выполняются в транзакции БД с блокировкой строки бюджета (`FOR UPDATE`).
Поэтому параллельные запросы по одной категории не могут вместе превысить лимит, это проверено тестом.

Пул соединений: `SetMaxOpenConns(10)`, `SetMaxIdleConns(5)`, `SetConnMaxLifetime(30m)`, `SetConnMaxIdleTime(5m)`.

### Кеш Redis

| Ключ | Значение | TTL | Сброс |
|------|----------|-----|-------|
| `report:summary:<from>:<to>` | отчёт в JSON | 30 с | только по TTL: в течение 30 секунд отчёт может не учитывать новые транзакции |
| `budgets:all` | список бюджетов в JSON | 30 с | `DEL` после каждого `SetBudget` |

Кеш прозрачен для Gateway. Если Redis недоступен при старте, Ledger пишет предупреждение и работает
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

Консольная демонстрация этих сценариев работает в памяти и базу не трогает:

```bash
cd ledger && go run . -demo
```

## Тестирование (ДЗ 6, обновлено в ДЗ 7)

```bash
make test       # все тесты без внешних сервисов: ledger в памяти, Redis — miniredis
make test-db    # те же тесты против PostgreSQL и Redis (TEST_DATABASE_URL, TEST_REDIS_ADDR)
make cover      # cover.out и cover.html в каждом модуле
```

Вручную, в папке модуля:

```bash
go test -race ./...
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" \
TEST_REDIS_ADDR=localhost:6379 go test -race ./...

go test ./... -cover -coverprofile=cover.out
go tool cover -html=cover.out -o cover.html
```

Если задана `TEST_DATABASE_URL`, **все** тесты пакетов ledger и api идут через PostgreSQL. Для этого нужна база
с применёнными миграциями. Тесты очищают таблицы, поэтому имя базы обязано содержать `test`, иначе тесты не запустятся.
Тесты, которым нужен только PostgreSQL, сами пропускаются, если базы нет:
- `TestPostgresConcurrentBudget` — 50 параллельных транзакций при лимите 1000;
- `TestPostgresPersistence` и `TestPostgresConstraints` — сохранность данных и CHECK/UNIQUE из миграций;
- `TestConnectAndClose`.

Тесты кеша (`report_test.go`, `internal/cache`) используют [miniredis](https://github.com/alicebob/miniredis):
cache miss → set → hit, истечение TTL, недоступный Redis, сброс `budgets:all`.

**Покрытие тестами: Ledger ~88%, Gateway ~84%.**

| Модуль | Без БД (`make test`) | С PostgreSQL | Оба прогона вместе |
|--------|---------------------|--------------|--------------------|
| ledger | 71.5% | 76.0% | **87.7%** |
| gateway | 83.4% | 83.9% | **83.9%** |

Без БД не выполняется код `postgres_store.go`, а с БД — код `memory_store.go`, поэтому полную картину даёт сумма двух прогонов.
Объединить их можно так: `go test -cover ./... -args -test.gocoverdir=DIR` для каждого режима, затем `go tool covdata percent -i=DIR1,DIR2`.
Кроме того, не покрыты `main()` (флаги, сигналы) и редкие ветки ошибок БД.

Подробно о тестах: unit-тесты домена — `ledger/pkg/ledger/ledger_test.go` (таблицы `Validate`, правило бюджета),
интеграционные тесты HTTP — `gateway/internal/api/handlers_test.go`. В тестах с общим хранилищем вызывается `ledger.Reset()`.
Независимые тесты помечены `t.Parallel()`.
