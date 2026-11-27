# Ledger

Бизнес-логика учёта расходов: транзакции, бюджеты по категориям, валидация, отчёты.

**Данные хранятся в PostgreSQL** (таблицы `budgets` и `expenses`), **отчёты кешируются в Redis** на 30 секунд.
Пакет `pkg/ledger` импортирует Gateway. Отдельный процесс `ledger` проверяет подключение и показывает,
что лежит в базе.

## 1. Создать базу данных

```bash
createdb cashapp
# или в Docker:
docker run --name cashcraft-pg -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=cashapp -p 5432:5432 -d postgres:16-alpine
```

## 2. Применить миграции Goose

Команды выполняются из корня репозитория:

```bash
go install github.com/pressly/goose/v3/cmd/goose@latest
export PATH="$PATH:$(go env GOPATH)/bin"
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"

goose -dir ./ledger/migrations postgres "$DATABASE_URL" up      # применить
goose -dir ./ledger/migrations postgres "$DATABASE_URL" down    # откатить последнюю
goose -dir ./ledger/migrations postgres "$DATABASE_URL" status
```

Миграции:
- `00001_create_budgets.sql` — `budgets(id, category UNIQUE, limit_amount NUMERIC(14,2) > 0)`;
- `00002_create_expenses.sql` — `expenses(id, amount NUMERIC(14,2) <> 0, category, description, date)`
  и индекс `(category, date)`.

## 3. Запустить Redis

```bash
docker run -p 6379:6379 --name cashcraft-redis -d redis:7-alpine
```

## 4. Запустить Ledger

```bash
cd ledger
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"
export REDIS_ADDR=localhost:6379 REDIS_DB=0 REDIS_PASSWORD=

go run .                          # подключиться и показать бюджеты, транзакции и отчёт за месяц
go run . -budgets budgets.json    # сначала загрузить бюджеты из файла в БД (UPSERT)
go run . -demo                    # демонстрация ДЗ 3–4 в памяти, база не используется
```

| Переменная | По умолчанию | Назначение |
|------------|--------------|------------|
| `DATABASE_URL` | — | DSN PostgreSQL, приоритетный |
| `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASS`, `DB_NAME`, `DB_SSLMODE` | `localhost`, `5432`, `postgres`, `postgres`, `cashapp`, `disable` | используются, если `DATABASE_URL` не задана |
| `REDIS_ADDR` | `localhost:6379` | адрес Redis |
| `REDIS_DB` | `0` | номер базы Redis |
| `REDIS_PASSWORD` | пусто | пароль Redis |

Пример вывода:

```
Ledger service started
ledger: подключено к PostgreSQL postgres://postgres:xxxxx@localhost:5432/cashapp?sslmode=disable (пул: max open 10, max idle 5)
ledger: подключено к Redis localhost:6379 (db 0)

=== Бюджеты ===
Категория         Лимит  Потрачено    Остаток
еда             5000.00     550.00    4450.00

=== Транзакции: всего 3, последние 3 ===
ID   Дата         Категория         Сумма  Описание
3    2025-09-13   еда              100.00  кофе
2    2025-09-11   транспорт        300.00  такси
1    2025-09-10   еда              450.00  ланч
```

Ошибки при старте:
- PostgreSQL недоступен — понятное сообщение (пароль скрыт) и выход с кодом 1;
- нет таблиц — подсказка выполнить `goose … up` и выход с кодом 1;
- Redis недоступен — предупреждение, Ledger работает без кеша.

## Что изменилось в ДЗ 7

- `SetBudget` выполняет UPSERT по `category`, `ListBudgets` читает `ORDER BY category`.
- `AddTransaction` / `CreateTransaction` в одной SQL-транзакции блокируют бюджет (`FOR UPDATE`),
  считают `SUM(amount)` и при превышении возвращают `budget exceeded` без вставки. Иначе выполняют `INSERT … RETURNING id`.
- `ListTransactions` читает `ORDER BY date DESC, id DESC`.
- Функции чтения теперь возвращают ошибку: `ListBudgets() ([]Budget, error)`, `ListTransactions() ([]Transaction, error)`.
- `GetReportSummary(ctx, from, to)` — отчёт `SUM(amount) GROUP BY category`, кеш `report:summary:<from>:<to>` на 30 с.
- `ListBudgets` кешируется в `budgets:all` на 30 с, `SetBudget` делает `DEL budgets:all`.
- Валидация (`Validate()`) вызывается до записи, как и раньше. Дополнительно она проверяет ограничения
  `NUMERIC(14,2)`: не больше 2 знаков после запятой и не больше 999 999 999 999.99.
- Категории хранятся в нижнем регистре, поэтому `UNIQUE(category)` не даёт дублей «Еда» / «еда».
- Пул: `SetMaxOpenConns(10)`, `SetMaxIdleConns(5)`, `SetConnMaxLifetime(30m)`.

## Тесты

```bash
go test -race ./...                                    # без внешних сервисов
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" \
  go test -race ./...                                  # те же тесты против PostgreSQL
```

Тестовой базе нужны применённые миграции. Её имя должно содержать `test`: тесты очищают таблицы.
Redis в тестах заменяет miniredis. Покрытие: 71.5% без БД, 87.7% вместе с прогоном на PostgreSQL.
