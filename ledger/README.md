# Ledger

gRPC-сервис учёта трат (`ledger.v1.LedgerService`, порт 50051): бюджеты, транзакции, отчёты, импорт и экспорт CSV. Данные хранятся в PostgreSQL, отчёты и список бюджетов кешируются в Redis. Контракт — [proto/ledger/v1/ledger.proto](../proto/ledger/v1/ledger.proto). [Запуск и примеры cURL](../README.md).

## Слои

- `internal/domain` — сущности, валидация, ошибки, интерфейсы репозиториев и кеша (только стандартная библиотека);
- `internal/service` — бизнес-логика: правило бюджета, отчёт, импорт;
- `internal/repository/pg` — PostgreSQL; `repository/memory` — хранилище в памяти для тестов;
- `internal/repository/rediscache` — кеш отчётов и бюджетов поверх Redis;
- `internal/csvio` — разбор и запись CSV;
- `internal/grpcserver` — gRPC-сервер: protobuf ↔ домен, ошибки → коды gRPC, health, `x-user-id`;
- `internal/app` — сборка зависимостей.

`architecture_test.go` проверяет, что слои не импортируют лишнего.

## Как работает

Бюджет сохраняется через UPSERT по `(user_id, category)`. Проверка «потрачено + сумма ≤ лимит» и вставка траты выполняются в одной SQL-транзакции с `SELECT … FOR UPDATE`; при превышении возвращается `budget exceeded` (`FAILED_PRECONDITION`), трата не сохраняется.

Отчёт: суммы по категориям за период считаются параллельно в горутинах, к ним добавляются лимит и процент бюджета. Результат кешируется в Redis под ключом `report:summary:<from>:<to>` на 30 секунд. Список бюджетов кешируется под ключом `budgets:all` на 30 секунд, `SetBudget` делает `DEL budgets:all`. Новая трата или импорт сбрасывают кеш отчётов. Ключи получают префикс пользователя `user:<id>:`. Если Redis недоступен, Ledger работает без кеша.

Импорт CSV и bulk обрабатывает пул воркеров: каналы jobs/results, `sync.WaitGroup`, атомарные счётчики. Ошибочные строки не прерывают импорт. При отмене контекста воркеры останавливаются.

Health: `SERVING`, пока отвечает PostgreSQL. При `SIGTERM` — `GracefulStop`, потом закрываются PostgreSQL и Redis.

## Запуск без Docker

```bash
docker compose up -d --wait db redis
make migrate-up
make run-ledger
```

Переменные: `DATABASE_URL`, `REDIS_ADDR=localhost:6379`, `REDIS_DB=0`, `REDIS_PASSWORD`, `GRPC_PORT=50051`, `SHUTDOWN_TIMEOUT=10s`. Миграции — `migrations/` (Goose).

## Тесты

```bash
go test -race ./...
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable" go test -race -p 1 ./...
```

Без БД сервис тестируется на `repository/memory`, Redis заменяет miniredis, gRPC проверяется через bufconn. С `TEST_DATABASE_URL` те же тесты идут на PostgreSQL (имя базы должно содержать `test`).
