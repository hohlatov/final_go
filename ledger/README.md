# Ledger

Бизнес-логика учёта расходов: транзакции, бюджеты по категориям, валидация, отчёты.

**Данные хранятся в PostgreSQL** (таблицы `budgets` и `expenses`), **отчёты кешируются в Redis** на 30 секунд.
С ДЗ 8 код разделён на слои по принципам чистой архитектуры.

**С ДЗ 12 Ledger — отдельный процесс с gRPC-сервером** `ledger.v1.LedgerService` на `0.0.0.0:$GRPC_PORT`
(по умолчанию `50051`). Gateway вызывает его по gRPC. Контракт — [proto/ledger/v1/ledger.proto](../proto/ledger/v1/ledger.proto),
сгенерированный код — пакет `ledger/ledger/v1` (`make proto`). Фасад `pkg/ledger` удалён: он был нужен только Gateway,
который раньше подключал Ledger как библиотеку.

## gRPC-сервер (ДЗ 12)

```
main.go → serve(ctx)
  grpcserver.ConfigFromEnv()           # GRPC_PORT, SHUTDOWN_TIMEOUT
  app.Open(ctx)                        # DATABASE_URL → пул PostgreSQL + Ping, Redis, service.New(...) (ДЗ 8)
  grpcserver.Run(ctx, cfg, svc, ping)  # LedgerService + health + reflection на 0.0.0.0:50051
```

`internal/grpcserver.Server` реализует сгенерированный интерфейс `ledgerv1.LedgerServiceServer` и проксирует вызовы
в слой сервиса. Бизнес-логики в нём нет: только преобразование protobuf ↔ домен и ошибок в статусы.

| Метод gRPC | Что делает (через `service.Service`) |
|------------|--------------------------------------|
| `AddTransaction` | дата `ГГГГ-ММ-ДД` → `time.Time` → валидация → правило бюджета → `INSERT` в одной SQL-транзакции → `Transaction` |
| `ListTransactions` | чтение из БД, новые первыми |
| `SetBudget` / `ListBudgets` | UPSERT бюджета / список по алфавиту |
| `GetReportSummary` | конкурентный расчёт по категориям (ДЗ 9), кеш Redis → `totals` (карта) + `categories` + `from_cache` |
| `ImportTransactions` | пул воркеров на каналах (ДЗ 10); элементы с неверной датой отклоняются сразу, индексы ошибок — индексы запроса |

Доменные ошибки → статусы gRPC ([internal/grpcserver/errors.go](internal/grpcserver/errors.go)):

| Ошибка сервиса | Код gRPC | Сообщение |
|----------------|----------|-----------|
| `*domain.ValidationError`, `ErrInvalidPeriod`, неверный формат даты | `INVALID_ARGUMENT` | текст ошибки |
| `domain.ErrBudgetExceeded` | `FAILED_PRECONDITION` | `budget exceeded: категория "еда", лимит …` |
| истёк дедлайн клиента / отмена | `DEADLINE_EXCEEDED` / `CANCELED` | — |
| всё остальное (БД недоступна и т. п.) | `INTERNAL` | `internal server error`, причина — только в лог |

Дедлайн клиента (таймаут Gateway) приходит в `ctx` метода и дальше — во все SQL-запросы и горутины отчёта.
Перехватчики: каждый вызов пишется в лог (`grpc /ledger.v1.LedgerService/AddTransaction OK 5.6ms`), паника
обработчика превращается в `INTERNAL`, процесс не падает. Зарегистрирован reflection — сервер можно исследовать
[grpcurl](https://github.com/fullstorydev/grpcurl), если пробросить порт:
`grpcurl -plaintext localhost:50051 list`.

### Готовность и корректное завершение

- **Health** — стандартный gRPC Health Checking Protocol (`grpc.health.v1.Health`). Статус `SERVING`, пока
  PostgreSQL отвечает: `Ping` раз в 5 с; если база пропала — `NOT_SERVING`, вернулась — снова `SERVING`.
  Gateway смотрит на этот статус в своём `/ready`. Healthcheck в compose — `ledger -healthcheck`: бинарь
  спрашивает статус у сервера на `localhost:$GRPC_PORT` и завершается с кодом 0 или 1.
- **Остановка** по `SIGTERM`/`SIGINT`: health → `NOT_SERVING`, `GracefulStop` (новые вызовы не принимаются,
  активные дорабатывают), через `SHUTDOWN_TIMEOUT` — принудительный `Stop`, затем закрываются пул БД и Redis.

```
Ledger: получен сигнал остановки, health → NOT_SERVING, ждём активные вызовы (до 10s)
Ledger: gRPC-сервер остановлен
Ledger: подключения к PostgreSQL и Redis закрыты
```

## Слои (ДЗ 8)

| Пакет | Что внутри | Зависит от |
|-------|------------|------------|
| `internal/domain` | `Transaction`, `Budget`, `ReportSummary` и их `Validate()`; `Validatable`, `CheckValid`, `ValidationError`; ошибки `ErrBudgetExceeded`, `ErrInvalidPeriod`; интерфейсы `BudgetRepository`, `ExpenseRepository`, `TxManager`, `ReportCache` | только стандартная библиотека |
| `internal/repository/pg` | `BudgetRepository`, `ExpenseRepository`, `TxManager` на PostgreSQL; `CheckSchema` | `domain`, `database/sql` |
| `internal/repository/memory` | те же интерфейсы в памяти (тесты, `-demo`) | `domain` |
| `internal/repository/rediscache` | `ReportCache` (ключ `report:summary:<from>:<to>`) и декоратор `BudgetRepository` с кешем `budgets:all` | `domain`, `internal/cache` |
| `internal/service` | интерфейс `Service` и реализация: валидация, нормализация, правило бюджета, отчёт, загрузка JSON | только `domain` |
| `internal/app` | `ConfigFromEnv`, `Open(ctx)` (сервис + `Ping` БД + `Close`), `New`, `NewInMemory` — сборка сервиса | все реализации |
| `internal/grpcserver` | gRPC-сервер (ДЗ 12): `Server` (методы `LedgerService`), ошибки → коды, `Run` с health и корректной остановкой | `service`, `domain`, `ledger/v1`, grpc |
| `ledger/v1` | сгенерированный код из `proto/ledger/v1/ledger.proto` (`make proto`), не править руками | protobuf, grpc |
| `internal/db`, `internal/cache` | DSN из env, `sql.Open("pgx")`, пул, `Ping`; клиент Redis | pgx, go-redis |

Интерфейсы репозиториев описывают то, что нужно бизнес-логике:

```go
type BudgetRepository interface {
    Upsert(ctx, b Budget) error                                // добавить или обновить
    GetByCategory(ctx, category string) (Budget, bool, error)  // получить по категории
    List(ctx) ([]Budget, error)                                // все бюджеты
}
type ExpenseRepository interface {
    Add(ctx, tx Transaction) (Transaction, error)              // добавить, вернуть с ID
    List(ctx) ([]Transaction, error)                           // все расходы
    SumByCategory(ctx, category string) (float64, error)       // сумма по категории
    CategoriesInPeriod(ctx, from, to time.Time) ([]string, error)          // для отчёта (ДЗ 9)
    SumByCategoryInPeriod(ctx, category string, from, to time.Time) (CategorySummary, error)
}
type TxManager interface { // атомарность «проверить лимит + вставить»
    WithinTx(ctx, fn func(ctx context.Context) error) error
}
```

Сервис собирается конструктором `service.New(budgets, expenses, txManager, reportCache)` и обращается к данным только
через эти интерфейсы. Фабрика `app.New(ctx)` возвращает `(service.Service, closeFn, error)`. Она читает env, открывает пул
PostgreSQL с `Ping(ctx)`, проверяет схему, подключает Redis (если он недоступен, работает без кеша) и собирает сервис.
Миграции фабрика не запускает.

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

go run .                          # gRPC-сервер на 0.0.0.0:50051 (из корня: make run-ledger)
go run . -budgets budgets.json    # то же, но сначала загрузить бюджеты из файла в БД (UPSERT)
go run . -status                  # без сервера: показать бюджеты, транзакции и отчёт за месяц и выйти
go run . -demo                    # демонстрация ДЗ 3–4 на app.NewInMemory(), база не используется
go run . -healthcheck             # проверить health запущенного сервера (код выхода 0/1)
```

```
ledger: подключено к PostgreSQL postgres://cashapp:xxxxx@db:5432/cashapp?sslmode=disable (пул: max open 10, max idle 5)
ledger: подключено к Redis redis:6379 (db 0)
Ledger: gRPC-сервер слушает [::]:50051 (сервис ledger.v1.LedgerService)
grpc /ledger.v1.LedgerService/SetBudget OK 4.888ms
```

| Переменная | По умолчанию | Назначение |
|------------|--------------|------------|
| `GRPC_PORT` | `50051` | порт gRPC-сервера (слушает `0.0.0.0:GRPC_PORT`) |
| `SHUTDOWN_TIMEOUT` | `10s` | сколько ждать активные вызовы при остановке |
| `DATABASE_URL` | — | DSN PostgreSQL, приоритетный |
| `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASS`, `DB_NAME`, `DB_SSLMODE` | `localhost`, `5432`, `postgres`, `postgres`, `cashapp`, `disable` | используются, если `DATABASE_URL` не задана |
| `REDIS_ADDR` | `localhost:6379` | адрес Redis |
| `REDIS_DB` | `0` | номер базы Redis |
| `REDIS_PASSWORD` | пусто | пароль Redis |

Пример вывода `-status`:

```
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

## Docker

```bash
docker build -t cashapp-ledger ./ledger
docker run --rm cashapp-ledger -demo                         # демонстрация ДЗ 3–4 в памяти
docker run --rm --network cashapp_default \
  -e DATABASE_URL="postgres://cashapp:cashapp@db:5432/cashapp?sslmode=disable" \
  cashapp-ledger -status                                     # состояние базы из docker compose
```

Двухэтапная сборка, как у Gateway: `golang:1.26-alpine` → `alpine:3.22`, внутри бинарь и `budgets.json`.
С ДЗ 12 в `docker-compose.yml` это сервис `ledger`: gRPC-сервер внутри сети compose (`ledger:50051`, наружу порт
не публикуется), `depends_on: db, redis` (healthy), healthcheck `/app/ledger -healthcheck`.
Миграции (`migrations/`) применяются goose с хоста до старта (`make migrate-up`); без них Ledger выходит
с подсказкой и перезапускается, пока таблицы не появятся.

## Пакетный импорт: каналы и пул воркеров (ДЗ 10)

`Service.ImportTransactions(ctx, txs, workers) (ImportSummary, error)` в `internal/service/import.go`:

```
producer ──jobs──► N воркеров ──results──► collector ──► ImportSummary{Total, Accepted, Rejected, Errors}
```

1. **Producer** по одному отправляет элементы `{index, tx}` в небуферизованный канал `jobs`. Когда элементы
   кончились (или `ctx` отменён), он закрывает `jobs`.
2. **N воркеров** читают `jobs` через `for job := range jobs`. Перед каждым заданием воркер проверяет
   `select { case <-ctx.Done(): return; default: }`. Затем вызывает `AddTransaction(ctx, tx)`: валидация,
   правило бюджета и `INSERT` в одной транзакции БД с `FOR UPDATE`. Итог `{index, err}` уходит в канал `results`.
3. Отдельная горутина ждёт воркеров через `sync.WaitGroup` и **закрывает `results`** после `wg.Wait()`.
4. **Collector** читает `results`, пока канал не закрыт. Счётчики `accepted` и `rejected` он увеличивает через
   `atomic.AddInt64`: их одновременно читает heartbeat (`time.Ticker`, 300 мс), который пишет в лог
   `импорт: обработано X из N`. Срез ошибок пополняет только collector, поэтому мьютекс не нужен. Метод ждёт,
   пока collector завершится, и только потом читает срез (порядок гарантирует закрытие канала `collected`).
   Ошибки сортируются по индексу.

Число воркеров: `workers ≤ 0` — `DefaultImportWorkers` (4), больше `MaxImportWorkers` (16) — 16,
и не больше числа элементов.

**Отмена.** При `ctx.Done()` producer перестаёт отправлять задания, воркеры не берут новые, а начатый `INSERT`
прерывается драйвером (транзакция БД откатывается, элемент считается необработанным). Метод возвращает
частичную сводку и ошибку `импорт прерван: принято A, отклонено R, не обработано K из N: context deadline exceeded`
(`errors.Is(err, context.DeadlineExceeded)`). Gateway отвечает на неё `504`. Уже принятые транзакции остаются
в БД. После возврата не работает ни одна горутина конвейера.

Тесты (`internal/service/import_test.go`, запускать с `-race`):

- смешанный пакет: индексы и причины ошибок;
- 50 × 50 при лимите 1000 на 8 воркерах дают ровно 20 принятых, и в памяти, и на PostgreSQL;
- 4 воркера пишут одновременно: 8 записей по 100 мс укладываются примерно в 200 мс;
- таймаут посреди импорта даёт частичную сводку, лишних записей после отмены нет, все воркеры вышли, heartbeat остановлен;
- при уже отменённом `ctx` записи не начинаются;
- ошибка хранилища по одному элементу не останавливает остальные.

## Конкурентный расчёт отчёта (ДЗ 9)

`Service.GetReportSummary(ctx, from, to)` при промахе кеша считает отчёт так (`internal/service/report.go`):

1. `ExpenseRepository.CategoriesInPeriod`: `SELECT DISTINCT category FROM expenses WHERE date BETWEEN $1 AND $2`.
2. Для каждой категории запускается горутина с `SumByCategoryInPeriod`:
   `SELECT COALESCE(SUM(amount),0), COUNT(*) … WHERE category = $1 AND date BETWEEN $2 AND $3`.
   Завершение координирует `sync.WaitGroup`.
3. Пока горутины работают, фоновая горутина с `time.Ticker` раз в 300 мс (`DefaultHeartbeatInterval`) пишет в лог
   `отчёт за …: идёт расчёт… (302ms)`. После `wg.Wait()` или при отмене `ctx` тикер останавливается, и горутина завершается.
   Метод дожидается её выхода.
4. Гонок нет: горутина `i` пишет только в свои `results[i]` и `errs[i]`, а читаются они после `wg.Wait()`.
   Затем результаты собираются в `ReportSummary` в одном месте.

Все обращения к БД получают `ctx` из аргумента метода (`QueryContext`, `QueryRowContext`, `ExecContext`,
`BeginTx`), так что при `ctx.Done()` драйвер прерывает SQL. Горутина, которая ещё не начала запрос, видит
`ctx.Err()` и выходит сразу. Метод всегда дожидается всех горутин, поэтому после возврата ничего не «висит».
При отмене возвращается ошибка, оборачивающая `ctx.Err()`, и Gateway отвечает 504. Репозитории в памяти тоже
проверяют `ctx.Err()`, чтобы отмена вела себя одинаково в тестах и с PostgreSQL.

Настройки сервиса: `service.New(…, service.WithHeartbeatInterval(d), service.WithLogger(l))`.

Тесты (`internal/service/concurrency_test.go`) используют медленную заглушку репозитория (200 мс на категорию) и проверяют:

- 5 категорий считаются примерно за 200 мс, а не за 1 с: запросы идут одновременно;
- heartbeat пишет в лог во время расчёта;
- таймаут 100 мс обрывает расчёт, который иначе шёл бы 5 с; после возврата нет работающих горутин, а heartbeat больше не пишет;
- при уже отменённом `ctx` запросы к хранилищу не начинаются;
- ошибка одной горутины возвращается вызывающему.

`repository/pg` дополнительно проверяет, что `pg_sleep(5)` прерывается по таймауту `ctx`.

## Что изменилось в ДЗ 8

- Пакетные функции и глобальное хранилище (`ledger.Connect`, `ledger.AddTransaction`, `ledger.Reset` …) заменены
  интерфейсом `Service`, который собирает фабрика. Глобального состояния больше нет.
- `SetBudget` возвращает сохранённый бюджет, `AddTransaction` возвращает транзакцию с ID. Все методы принимают `ctx`.
- Логика из старого `postgresStore.createTransaction` перенесена: правило бюджета теперь проверяет сервис,
  а в `repository/pg` остались только SQL-запросы. Атомарность обеспечивает `TxManager.WithinTx`: SQL-транзакция,
  в которой `GetByCategory` выполняет `SELECT … FOR UPDATE`.
- Кеш `budgets:all` — декоратор репозитория, кеш отчётов — интерфейс `domain.ReportCache`. Сервис не знает про Redis.

## Что было сделано в ДЗ 7

- `SetBudget` — UPSERT по `category`, `ListBudgets` — `ORDER BY category`.
- Проверка лимита и вставка — в одной SQL-транзакции с `FOR UPDATE`; при превышении `budget exceeded` без вставки.
- `ListTransactions` — `ORDER BY date DESC, id DESC`.
- `GetReportSummary` — `SUM(amount) GROUP BY category`, кеш `report:summary:<from>:<to>` на 30 с;
  `ListBudgets` кешируется в `budgets:all` на 30 с, `SetBudget` делает `DEL budgets:all`.
- `Validate()` дополнительно проверяет ограничения `NUMERIC(14,2)`: не больше 2 знаков после запятой и не больше 999 999 999 999.99.
- Категории хранятся в нижнем регистре, поэтому `UNIQUE(category)` не даёт дублей «Еда» / «еда».
- Пул: `SetMaxOpenConns(10)`, `SetMaxIdleConns(5)`, `SetConnMaxLifetime(30m)`.

## Тесты

```bash
go test -race ./...                                    # без внешних сервисов
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" \
  go test -race -p 1 ./...                             # + тесты PostgreSQL
```

Без БД тесты сервиса идут на `repository/memory`, а с `TEST_DATABASE_URL` — те же тесты на `repository/pg`.
Тесты `repository/pg` и сборки в `app` с PostgreSQL выполняются только при заданной `TEST_DATABASE_URL`.
Тестовой базе нужны применённые миграции, а её имя должно содержать `test`: тесты очищают таблицы.
`-p 1` нужен, потому что несколько пакетов пользуются одной тестовой базой.
Redis в тестах заменяет miniredis. `architecture_test.go` проверяет направление зависимостей между слоями.

Тесты gRPC-сервера (`internal/grpcserver`) идут через настоящий транспорт gRPC в памяти (`bufconn`) поверх сервиса
в памяти: полный сценарий бюджет → транзакция → превышение (`FAILED_PRECONDITION`), все случаи `INVALID_ARGUMENT`,
отчёт с `totals` и `categories`, импорт смешанного пакета с переводом индексов, дедлайн клиента доходит до сервиса
(`DEADLINE_EXCEEDED`), `INTERNAL` без внутренних деталей, паника → `INTERNAL`. `run_test.go` проверяет `GRPC_PORT`
и `SHUTDOWN_TIMEOUT`, health `SERVING`/`NOT_SERVING` вслед за БД и корректную остановку: активный вызов
дорабатывает, а не уложившийся в `SHUTDOWN_TIMEOUT` обрывается.
Покрытие: 75.0% без БД, 91.1% вместе с прогоном на PostgreSQL.
