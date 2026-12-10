# Gateway

HTTP-шлюз: принимает запросы от Google Таблицы и cURL и вызывает Ledger и Auth по gRPC. Бизнес-логики и доступа к БД в нём нет. [Запуск, API и примеры cURL](../README.md).

Код: `internal/api` — DTO, обработчики, middleware (логирование, recover, таймаут, `RequireAuth`), OpenAPI и Swagger UI на `/docs`; `internal/jwtauth` — проверка JWT (HS256, подпись, `exp`, `iss`, `sub`); `internal/ledgerclient` и `internal/authclient` — gRPC-клиенты. Сгенерированный код лежит в `ledger/v1` и `auth/v1` (`make proto`).

Все `/api/*`, кроме `/api/auth/*`, требуют `Authorization: Bearer <JWT>`. ID пользователя из токена передаётся в Ledger через gRPC-метаданные `x-user-id`. Ошибки gRPC переводятся в HTTP: `INVALID_ARGUMENT` → 400, `UNAUTHENTICATED` → 401, `FAILED_PRECONDITION` (превышен бюджет) и `ALREADY_EXISTS` → 409, `DEADLINE_EXCEEDED` / `CANCELED` → 504, остальное → 500. Ошибки всегда в виде `{"error":"..."}`.

`GET /ping` — процесс жив. `GET /ready` — 200, если Ledger и Auth отвечают по gRPC health, иначе 503. При `SIGTERM` Gateway сначала переводит `/ready` в 503, дожидается активных запросов (до `SHUTDOWN_TIMEOUT`) и закрывает gRPC-подключения.

Переменные: `JWT_SECRET` (обязателен), `HTTP_PORT=8080`, `LEDGER_ADDR=localhost:50051`, `AUTH_ADDR=localhost:50052`, `REQUEST_TIMEOUT=2s`, `IMPORT_TIMEOUT=30s` (импорт CSV и bulk), `SHUTDOWN_TIMEOUT=10s`. Таймаут запроса уходит в Ledger дедлайном gRPC.

Запуск без Docker: сначала Ledger и Auth, затем `make run-gateway`. Тесты: `go test -race ./...` — хендлеры через `httptest`, JWT, коды ответов, таймауты. Деплой на ВМ — [README_DEPLOY.md](README_DEPLOY.md).
