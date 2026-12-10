# Auth

Отдельный gRPC-сервис регистрации и входа (`auth.v1.AuthService`, порт 50052). Контракт — [proto/auth/v1/auth.proto](../proto/auth/v1/auth.proto). Наружу не публикуется: HTTP-маршруты `/api/auth/register` и `/api/auth/login` даёт Gateway. [Запуск и примеры cURL](../README.md).

`Register` создаёт пользователя: логин 3–64 символа (приводится к нижнему регистру), пароль 8–72 байта, хранится bcrypt-хеш. Занятый логин — `ALREADY_EXISTS`. `Login` проверяет пароль и выдаёт JWT HS256 с полями `iss` (`cashcraft-auth`), `sub` (ID пользователя), `login`, `exp`; неверный логин или пароль — `UNAUTHENTICATED`. Токен подписывается общим `JWT_SECRET`, поэтому Gateway проверяет его сам, не обращаясь к Auth.

Код: `internal/domain` — пользователь и правила; `service` — регистрация и вход; `password` — bcrypt; `token` — выпуск JWT; `repository/pg` — таблица `users`; `grpcserver` — gRPC-сервер, ошибки и health. Миграции — `migrations/` (своя таблица версий Goose `auth_goose_db_version`).

Переменные: `DATABASE_URL`, `JWT_SECRET` (обязательны), `JWT_TTL=24h`, `JWT_ISSUER=cashcraft-auth`, `GRPC_PORT=50052`, `SHUTDOWN_TIMEOUT=10s`.

Тесты: `go test -race ./...`; с `TEST_DATABASE_URL` дополнительно проверяется репозиторий PostgreSQL.
