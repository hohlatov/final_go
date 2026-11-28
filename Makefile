# Gateway и Ledger — отдельные Go-модули, поэтому `go test ./...` из корня
# не сработает. Эти цели запускают команды в каждом модуле по очереди.
#
# Переменные можно переопределить: make migrate-up DATABASE_URL=postgres://...

MODULES := ledger gateway

# Переменные docker compose (ДЗ 11): берутся из .env, если он есть (пример — .env.example).
-include .env
POSTGRES_USER     ?= cashapp
POSTGRES_PASSWORD ?= cashapp
POSTGRES_DB       ?= cashapp
DB_HOST_PORT      ?= 5432
export DB_HOST_PORT
COMPOSE_DB_URL    ?= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@localhost:$(DB_HOST_PORT)/$(POSTGRES_DB)?sslmode=disable

DATABASE_URL      ?= postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable
TEST_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable
GOOSE             ?= $(shell go env GOPATH)/bin/goose
MIGRATIONS        := ./ledger/migrations

.PHONY: test test-db cover migrate-up migrate-down migrate-status migrate-test redis-up clean \
	docker-build compose-db compose-migrate compose-up compose-down compose-ps

# Все тесты с детектором гонок, без внешних сервисов (репозитории в памяти, Redis — miniredis).
test:
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test -race -count=1 ./...) || exit 1; \
	done

# Те же тесты против PostgreSQL (TEST_DATABASE_URL): сервис, репозитории pg и фабрика.
# Таблицы тестовой базы очищаются, имя базы обязано содержать "test".
# -p 1: пакеты пользуются одной базой, поэтому выполняются по очереди.
test-db: migrate-test
	@for m in $(MODULES); do \
		echo "== $$m (PostgreSQL)"; \
		(cd $$m && TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 -p 1 ./...) || exit 1; \
	done

# Покрытие: cover.out и cover.html в каждом модуле + итог по модулю.
cover:
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test ./... -count=1 -cover -coverprofile=cover.out \
			&& go tool cover -html=cover.out -o cover.html \
			&& go tool cover -func=cover.out | tail -1) || exit 1; \
	done

# Миграции Goose для рабочей базы.
migrate-up:
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" up

migrate-down:
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" down

migrate-status:
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" status

# Миграции для тестовой базы.
migrate-test:
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(TEST_DATABASE_URL)" up

# Redis в Docker (как в задании).
redis-up:
	docker start cashcraft-redis 2>/dev/null || docker run -p 6379:6379 --name cashcraft-redis -d redis:7-alpine

# ---------- Docker (ДЗ 11) ----------

# Образы: gateway собирается с вторым контекстом ledger (replace ledger => ../ledger).
docker-build:
	docker build --build-context ledger=./ledger -t cashapp-gateway ./gateway
	docker build -t cashapp-ledger ./ledger

# 1. PostgreSQL в compose; --wait ждёт, пока healthcheck станет healthy.
compose-db:
	docker compose up -d --wait db

# 2. Миграции Goose в базу compose через проброшенный порт.
compose-migrate:
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(COMPOSE_DB_URL)" up

# 3. Gateway (и Redis); --wait ждёт healthy по /ping.
compose-up:
	docker compose up -d --build --wait gateway

compose-ps:
	docker compose ps

# Остановить стенд. Данные БД остаются в томе pgdata; удалить их: docker compose down -v
compose-down:
	docker compose down

clean:
	rm -f ledger/cover.out ledger/cover.html gateway/cover.out gateway/cover.html
