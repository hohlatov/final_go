# Деплой стенда на виртуальную машину

Нужна ВМ с Linux (например, Ubuntu 22.04+), 2 vCPU, 2 ГБ RAM, публичный IP и доступ по SSH. Снаружи открыт только порт Gateway 8080; Ledger и Auth доступны только внутри сети compose, PostgreSQL и Redis — только с самой ВМ.

```bash
ssh root@<VM_IP>
sudo apt update && sudo apt -y install git make curl openssl
curl -fsSL https://get.docker.com | sudo sh

git clone <URL_репозитория>.git cashcraft && cd cashcraft
cp .env.example .env
openssl rand -hex 32        # вставить в JWT_SECRET в .env
nano .env                   # свой POSTGRES_PASSWORD (буквы и цифры)

sudo ufw allow OpenSSH && sudo ufw allow 8080/tcp   # если UFW включён
make compose-up             # db → migrate → redis, ledger, auth → gateway
```

Миграции применяет сервис `migrate` внутри compose, ставить Goose на ВМ не нужно. Первая сборка образов занимает несколько минут.

Проверка с локальной машины:

```bash
curl http://<VM_IP>:8080/ping       # {"message":"pong"}
curl http://<VM_IP>:8080/ready      # {"status":"ready"}
```

Обновление: `git pull && make compose-up`. Остановка: `make compose-down` (данные остаются в томе `pgdata`; `docker compose down -v` удалит и их).

Если что-то не так: смотрите `docker compose ps` и `make logs`. `/ready` → 503 — не готов Ledger или Auth. Извне не отвечает — проверьте фаервол ВМ и правила облачного провайдера. Ошибка пароля PostgreSQL после смены `POSTGRES_PASSWORD` — пароль задаётся только при создании тома.
