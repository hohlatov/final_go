# CashCraft — система аналитики личных трат

Итоговый проект. Автор: Александр Хохлатов.

Система аналитики личных трат: HTTP Gateway → gRPC Ledger / Auth → PostgreSQL и Redis. Три независимых Go-модуля: `gateway`, `ledger`, `auth`. Gateway проверяет JWT и переводит HTTP в gRPC; Ledger хранит бюджеты и траты, строит отчёты, импортирует и выгружает CSV; Auth регистрирует пользователей и выдаёт токены. Интерфейс — Google Таблица с Apps Script.

## Локальный запуск

Нужны Docker Compose, Make и OpenSSL. Для тестов — Go 1.26+. Порты 8080, 5432, 6379 и 9090 на хосте меняются в `.env`.

```bash
cp .env.example .env
openssl rand -hex 32
```

Вставьте полученное значение в `JWT_SECRET` в `.env` (секрет общий для Auth и Gateway, `.env` не коммитится). Затем:

```bash
make compose-up
curl http://localhost:8080/ping
curl http://localhost:8080/ready
make demo
```

Без `make` (например, в Windows) вместо `make compose-up` выполните:

```bash
docker compose up -d --build --wait
```

Проект одинаково собирается на Windows, macOS и Linux: переводы строк во всех файлах — LF (`.gitattributes`). Команды из этого файла рассчитаны на bash или zsh; в Windows используйте Git Bash (в PowerShell `curl` — это другая команда). В Git Bash кириллицу в `curl -d` передавайте через stdin, иначе она исказится: `echo '{"category":"еда","limit":1000}' | curl ... --data-binary @-`.

`make compose-up` поднимает `db`, `migrate` (Goose применяет миграции и завершается), `redis`, `ledger`, `auth`, `gateway`. Данные PostgreSQL хранятся в томе `pgdata`. Swagger UI — `http://localhost:8080/docs`, спецификация — [openapi.yaml](gateway/internal/api/openapi.yaml). `make demo` прогоняет весь сценарий через cURL ([scripts/demo.sh](scripts/demo.sh)).

```bash
make logs           # логи gateway, ledger, auth
make compose-down   # остановить стенд, данные сохраняются
```

## Авторизация и API

Публичные маршруты: `/ping`, `/ready`, `/docs`, `/api/auth/register`, `/api/auth/login`. Остальные `/api/*` требуют `Authorization: Bearer <JWT>`. Пароли хранятся как bcrypt-хеши, токен HS256 подписывается `JWT_SECRET`; Gateway проверяет подпись, алгоритм, срок действия, issuer и subject.

```bash
API=http://localhost:8080
curl -X POST $API/api/auth/register -H 'Content-Type: application/json' \
  -d '{"login":"alice","password":"secret123"}'
curl -X POST $API/api/auth/login -H 'Content-Type: application/json' \
  -d '{"login":"alice","password":"secret123"}'
export TOKEN='вставьте access_token из ответа'

curl -X POST $API/api/budgets -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"category":"еда","limit":1000}'
curl $API/api/budgets -H "Authorization: Bearer $TOKEN"
curl -X POST $API/api/transactions -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"amount":800,"category":"еда","description":"продукты","date":"2026-12-01"}'
curl $API/api/transactions -H "Authorization: Bearer $TOKEN"
```

Бюджеты и траты разделены по пользователям: Gateway передаёт ID из токена в Ledger через gRPC-метаданные, запросы к БД фильтруются по `user_id`. Повторный POST бюджета обновляет лимит. Проверка лимита и вставка траты выполняются в одной SQL-транзакции; превышение даёт 409, запись не создаётся.

Список бюджетов кешируется в Redis на 30 секунд под ключом `user:<id>:v<версия>:budgets:all`. В логах Ledger видны `cache miss` / `cache hit`.

| Метод | Путь | Результат |
| --- | --- | --- |
| POST / GET | `/api/budgets` | Установить бюджет (`201`) / список (`200`) |
| POST / GET | `/api/transactions` | Добавить трату (`201`) / список (`200`) |
| GET | `/api/reports/summary?from=...&to=...` | Отчёт по категориям за период |
| GET | `/api/reports/summary/export.csv?from=...&to=...` | Отчёт в CSV |
| POST | `/api/transactions/bulk?workers=4` | Импорт JSON-массива |
| POST | `/api/transactions/import?workers=4` | Импорт CSV |
| GET | `/api/transactions/export.csv` | Выгрузка трат в CSV |

## Отчёты

```bash
curl -i "$API/api/reports/summary?from=2026-12-01&to=2026-12-31" -H "Authorization: Bearer $TOKEN"
```

```json
{"from":"2026-12-01","to":"2026-12-31","total":800,
 "categories":[{"category":"еда","total":800,"count":1,"limit":1000,"budget_used_percent":80}],
 "budget_limit":1000,"budget_spent":800,"budget_used_percent":80}
```

Суммы по категориям считаются параллельно в горутинах. Без `from`/`to` берётся текущий месяц.

Отчёт кешируется в Redis под ключом `user:<id>:v<версия>:report:summary:<from>:<to>` на 30 секунд (JSON-строка). Первый запрос считает отчёт в PostgreSQL и отдаёт `X-Cache: MISS`, повторный берёт из Redis и отдаёт `X-Cache: HIT`. Подключение к Redis — `REDIS_ADDR`, `REDIS_DB`, `REDIS_PASSWORD`; при старте Ledger пишет `подключено к Redis`.

Кеш сбрасывается версией, а не удалением ключей. Таблица `data_versions` хранит версию данных каждого пользователя; она растёт тем же SQL-запросом, что и новая трата, импорт или изменение бюджета. После записи читаются уже другие ключи, старые исчезают по TTL. Поэтому запись не обращается к Redis, нет обхода `SCAN`, а отчёт, посчитанный до записи, не может «вернуться» после неё. Цена — один короткий запрос версии в PostgreSQL на каждое чтение из кеша.

### Если Redis недоступен

Redis — только ускорение, поэтому его отказ не ломает запросы:

- клиент создаётся всегда, неудачный пинг при старте лишь пишется в лог; когда Redis появится, кеш заработает без перезапуска Ledger;
- на каждую операцию отводится 250 мс (`ContextTimeoutEnabled`, без повторов);
- запись (трата, бюджет, импорт) к Redis не обращается, поэтому зависший Redis её не задерживает;
- если чтение из кеша не удалось, запись в него в этом запросе пропускается.

### Метрики

Ledger отдаёт метрики Prometheus на `http://localhost:9090/metrics`:

| Метрика | Что показывает |
| --- | --- |
| `cashcraft_cache_requests_total{cache, result}` | обращения к кешу: `cache` — `report` или `budgets`, `result` — `hit`, `miss`, `error`, `skipped` |
| `cashcraft_redis_operation_duration_seconds{operation, status}` | гистограмма длительности команд Redis |

```bash
curl -s http://localhost:9090/metrics | grep cashcraft_cache
docker compose logs ledger | grep cache
docker compose exec redis redis-cli --scan --pattern '*report:summary:*'
```

## Bulk и CSV

```bash
curl -X POST "$API/api/transactions/import" -H "Authorization: Bearer $TOKEN" \
  -F file=@examples/transactions.csv
curl "$API/api/transactions/export.csv" -H "Authorization: Bearer $TOKEN" -o transactions.csv
```

```json
{"total":3,"accepted":1,"rejected":2,"errors":[{"line":2,"index":0,"error":"budget exceeded"},{"line":4,"index":2,"error":"сумма \"abc\" не является числом"}]}
```

CSV: заголовок `date,amount,category,description` (или по-русски `Дата,Сумма,Категория,Описание`), разделитель `,` или `;`, дата `2026-12-01` или `01.12.2026`, сумма `1500.50` или `1 500,50`. До 10 000 строк и 2 МБ. Ошибочные строки не прерывают импорт и попадают в `errors` с номером строки. Пример выписки банка — [examples/bank_statement.csv](examples/bank_statement.csv).

Импорт выполняет пул воркеров в Ledger: каналы jobs/results, `WaitGroup`, атомарные счётчики. По таймауту `IMPORT_TIMEOUT` (30 с) или отмене запроса воркеры останавливаются.

## Ошибки и таймауты

Ошибки: `{"error":"..."}`. `InvalidArgument` → 400, `Unauthenticated` → 401, превышение бюджета (`FailedPrecondition`) → 409, занятый логин (`AlreadyExists`) → 409, `DeadlineExceeded` → 504, остальное → 500. `REQUEST_TIMEOUT=2s` передаётся в Ledger как дедлайн gRPC. `/ready` возвращает 503, если Ledger или Auth недоступны.

## Конфигурация и Make

Настройки берутся из окружения; Compose читает `.env` (пример — [.env.example](.env.example)).

| Переменная | По умолчанию |
| --- | --- |
| `JWT_SECRET` | обязателен, ≥32 байт |
| `JWT_TTL` | 24h |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | cashapp |
| `DATABASE_URL` | DSN для Goose и запуска без Docker |
| `REDIS_ADDR`, `REDIS_DB`, `REDIS_PASSWORD` | localhost:6379 (в Compose redis:6379) / 0 / пусто |
| `LEDGER_ADDR`, `AUTH_ADDR` | ledger:50051 / auth:50052 |
| `HTTP_PORT` | 8080 |
| `REQUEST_TIMEOUT`, `IMPORT_TIMEOUT` | 2s / 30s |

| Цель | Действие |
| --- | --- |
| `make compose-up / compose-down` | Поднять / остановить стенд |
| `make test` | Тесты всех модулей с `-race` (в Windows нужен gcc; без него — `go test ./...`) |
| `make cover` | `cover.out` в каждом модуле |
| `make migrate-up` | Миграции Goose с хоста |
| `make proto` | Генерация gRPC-кода из `proto/` |
| `make demo` | Сценарий проверки через cURL |

## Проверки и Google Таблицы

```bash
make test
make cover
```

Без `make`: `go test ./...` в каталогах `ledger`, `auth`, `gateway`. Тест отказов Redis (`ledger/internal/repository/rediscache/redis_outage_test.go`) поднимает настоящий Redis и toxiproxy через Testcontainers и проверяет, что происходит, когда Redis выключен, завис и вернулся. Ему нужен Docker; без Docker или с `-short` он пропускается.

`make cover` создаёт `cover.out` и `cover.html` в каждом модуле.

[Настройка Google Таблицы и Apps Script](google-sheets/README.md). [Деплой на сервер](gateway/README_DEPLOY.md).
