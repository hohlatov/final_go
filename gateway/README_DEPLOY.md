# Деплой стенда на виртуальную машину (ДЗ 12)

Чек-лист публикации стенда `db + redis + ledger + gateway` на любой ВМ с Docker Compose.
Снаружи открыт только HTTP-порт Gateway (`8080`). Ledger (`50051`) доступен лишь внутри сети compose,
PostgreSQL — только с самой ВМ (`127.0.0.1:5432`, для миграций).

**Требования к ВМ:** Linux (Ubuntu 22.04+ или другой актуальный дистрибутив), 2 vCPU, 2 ГБ RAM, 1 публичный IP,
доступ по SSH. Команды ниже — для Ubuntu, архитектура x86_64.

## 1. Подключиться по SSH

```bash
ssh root@<VM_IP>
```

## 2. Установить Docker с Compose-плагином, git и make

```bash
sudo apt update && sudo apt -y upgrade
sudo apt -y install git make curl
curl -fsSL https://get.docker.com | sudo sh     # Docker Engine + docker compose (официальный скрипт Docker)
sudo usermod -aG docker $USER                   # необязательно: docker без sudo (перелогиньтесь)
docker --version && docker compose version
```

Вместо скрипта можно поставить пакеты Ubuntu: `sudo apt -y install docker.io docker-compose-v2`
(в стандартных репозиториях Ubuntu плагин называется `docker-compose-v2`; `docker-compose-plugin` есть только
в репозитории Docker).

## 3. Установить goose (миграции)

Готовый бинарь из релизов goose — Go на ВМ не нужен:

```bash
sudo curl -fsSL -o /usr/local/bin/goose \
  https://github.com/pressly/goose/releases/download/v3.30.2/goose_linux_x86_64   # на ARM: goose_linux_arm64
sudo chmod +x /usr/local/bin/goose
goose --version
```

## 4. Клонировать репозиторий и подготовить окружение

```bash
git clone <URL_вашего_репозитория>.git cashapp && cd cashapp
cp .env.example .env
nano .env
```

Что поменять в `.env`:

- `POSTGRES_PASSWORD` — свой пароль. Тот же пароль впишите в `DATABASE_URL`:
  `postgres://cashapp:<пароль>@localhost:5432/cashapp?sslmode=disable`;
- `LEDGER_ADDR=ledger:50051` — оставить как есть (адрес Ledger внутри сети compose);
- при необходимости — `GATEWAY_HOST_PORT` (порт снаружи), `REQUEST_TIMEOUT`, `SHUTDOWN_TIMEOUT`.

Если пароль содержит спецсимволы (`@`, `:`, `/`, `?`, `#`), в `DATABASE_URL` их нужно закодировать (`@` → `%40`);
проще взять пароль из букв и цифр.

## 5. Открыть порт в фаерволе (если UFW включён)

```bash
sudo ufw status
sudo ufw allow OpenSSH          # не потерять SSH, если UFW включается впервые
sudo ufw allow 8080/tcp
```

Docker публикует порты в обход UFW, поэтому в `docker-compose.yml` порт PostgreSQL привязан к `127.0.0.1`:
снаружи ВМ база недоступна, даже если правила UFW её не закрывают. Ledger порт не публикует вообще.

## 6. Применить миграции

```bash
make migrate-up        # поднимет db (docker compose up -d --wait db) и выполнит goose up по DATABASE_URL из .env
make migrate-status    # обе миграции в статусе Applied
```

То же без make:

```bash
docker compose up -d --wait db
goose -dir ./ledger/migrations postgres "postgres://cashapp:<пароль>@localhost:5432/cashapp?sslmode=disable" up
```

## 7. Запустить сервисы

```bash
make compose-up        # соберёт образы и поднимет redis, ledger, gateway; --wait ждёт healthy
docker compose ps
```

```
NAME                IMAGE                    SERVICE   STATUS                    PORTS
cashapp-db-1        postgres:18-alpine       db        Up 2 minutes (healthy)    127.0.0.1:5432->5432/tcp
cashapp-gateway-1   cashapp-gateway:latest   gateway   Up 10 seconds (healthy)   0.0.0.0:8080->8080/tcp
cashapp-ledger-1    cashapp-ledger:latest    ledger    Up 16 seconds (healthy)   50051/tcp
cashapp-redis-1     redis:7-alpine           redis     Up 20 seconds (healthy)   6379/tcp
```

Первая сборка образов на 2 vCPU занимает несколько минут: скачиваются `golang:1.26-alpine` и Go-зависимости.

## 8. Проверить извне

С локальной машины:

```bash
curl http://<VM_IP>:8080/ping                  # {"message":"pong"}
curl http://<VM_IP>:8080/ready                 # {"status":"ready"}
curl http://<VM_IP>:8080/api/transactions      # [] на новой базе
curl -X POST http://<VM_IP>:8080/api/budgets -H "Content-Type: application/json" \
  -d '{"category":"еда","limit":5000}'          # 201
```

На ВМ — что запросы идут через gRPC:

```bash
make logs              # docker compose logs -f gateway ledger db; выход — Ctrl+C
# ledger-1  | grpc /ledger.v1.LedgerService/SetBudget OK 4.9ms
```

## Обновление и остановка

```bash
git pull
make compose-up        # применит новые миграции и пересоберёт образы
make compose-down      # остановить; данные остаются в томе pgdata
```

`docker compose down -v` удаляет и том с данными — на рабочем стенде так не делайте.

## Если что-то не так

| Симптом | Где смотреть |
|---------|--------------|
| `ledger` в `Restarting` | `docker compose logs ledger`: «в базе нет таблицы budgets» — не выполнен `make migrate-up` |
| `gateway` не `healthy`, `/ready` → `503` | `docker compose logs gateway`: Ledger недоступен или не готов (`NOT_SERVING` — Ledger потерял PostgreSQL) |
| `curl` извне не отвечает | `sudo ufw status`, правила фаервола у облачного провайдера (security group), `GATEWAY_HOST_PORT` в `.env` |
| `make migrate-up`: `password authentication failed` | пароль в `DATABASE_URL` не совпадает с `POSTGRES_PASSWORD`. Пароль задаётся только при первом создании тома: после смены нужен `docker compose down -v` (данные удалятся) |
