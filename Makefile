# Управление проектом (ДЗ 12). Список целей: make help
#
# Gateway и Ledger — отдельные Go-модули, поэтому `go test ./...` из корня
# не сработает: цели запускают команды в каждом модуле по очереди.
#
# Настройки берутся из .env (пример — .env.example), а если его нет — из значений
# по умолчанию ниже. Любую можно переопределить: make migrate-up DATABASE_URL=postgres://...

MODULES := ledger gateway

-include .env

POSTGRES_USER     ?= cashapp
POSTGRES_PASSWORD ?= cashapp
POSTGRES_DB       ?= cashapp
DB_HOST_PORT      ?= 5432
LEDGER_GRPC_PORT  ?= 50051
HTTP_PORT         ?= 8080
# DSN для goose и локального запуска: база compose через проброшенный порт.
DATABASE_URL      ?= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@localhost:$(DB_HOST_PORT)/$(POSTGRES_DB)?sslmode=disable
TEST_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable
# 1 — перед миграциями поднять db в compose; 0 — база своя (локальный PostgreSQL и т. п.).
COMPOSE_DB        ?= 1

MIGRATIONS := ./ledger/migrations
GOBIN      := $(shell go env GOPATH 2>/dev/null)/bin
# goose из PATH или $GOPATH/bin; если его нет — запуск через go run (нужен только Go).
GOOSE      ?= $(or $(shell command -v goose 2>/dev/null),$(wildcard $(GOBIN)/goose),go run github.com/pressly/goose/v3/cmd/goose@v3.30.2)

.PHONY: help build test test-db cover proto proto-tools \
	migrate-up migrate-down migrate-status migrate-test db-up \
	compose-up compose-down compose-ps logs docker-build run-ledger run-gateway clean

help: ## список целей
	@grep -hE '^[a-z-]+:.*## ' Makefile | awk -F':.*## ' '{printf "  make %-15s %s\n", $$1, $$2}'

# ---------- Сборка и тесты ----------

build: ## собрать бинарники bin/ledger и bin/gateway
	@mkdir -p bin
	cd ledger  && CGO_ENABLED=0 go build -trimpath -o ../bin/ledger .
	cd gateway && CGO_ENABLED=0 go build -trimpath -o ../bin/gateway .

test: ## go test ./... -race в обоих модулях (без внешних сервисов)
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test -race -count=1 ./...) || exit 1; \
	done

# Те же тесты против PostgreSQL (TEST_DATABASE_URL); имя базы обязано содержать "test".
# -p 1: пакеты пользуются одной базой, поэтому выполняются по очереди.
test-db: migrate-test ## тесты Ledger против PostgreSQL (TEST_DATABASE_URL)
	@for m in $(MODULES); do \
		echo "== $$m (PostgreSQL)"; \
		(cd $$m && TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 -p 1 ./...) || exit 1; \
	done

cover: ## покрытие: cover.out и cover.html в каждом модуле
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test ./... -count=1 -cover -coverprofile=cover.out \
			&& go tool cover -html=cover.out -o cover.html \
			&& go tool cover -func=cover.out | tail -1) || exit 1; \
	done

# ---------- gRPC ----------

proto-tools: ## установить protoc-gen-go и protoc-gen-go-grpc
	go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

# Один .proto → одинаковый код в двух модулях: ledger/ledger/v1 и gateway/ledger/v1.
# Каждый сервис импортирует свой локальный пакет, общих модулей не нужно.
proto: ## сгенерировать gRPC-код из proto/ledger/v1/ledger.proto в оба сервиса
	PATH="$$PATH:$(GOBIN)" protoc -I ./proto \
		--go_out=./ledger --go_opt=paths=source_relative \
		--go-grpc_out=./ledger --go-grpc_opt=paths=source_relative \
		proto/ledger/v1/ledger.proto
	PATH="$$PATH:$(GOBIN)" protoc -I ./proto \
		--go_out=./gateway --go_opt=paths=source_relative \
		--go-grpc_out=./gateway --go-grpc_opt=paths=source_relative \
		proto/ledger/v1/ledger.proto

# ---------- Миграции Goose (DATABASE_URL из .env) ----------

# При COMPOSE_DB=1 сначала поднимает db в compose и ждёт healthcheck.
db-up: ## поднять PostgreSQL в compose и дождаться healthy
	docker compose up -d --wait db

migrate-up: $(if $(filter 1,$(COMPOSE_DB)),db-up) ## применить миграции (goose up)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" up

migrate-down: ## откатить последнюю миграцию (goose down)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" down

migrate-status: ## состояние миграций
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" status

migrate-test: ## миграции для тестовой базы (TEST_DATABASE_URL)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(TEST_DATABASE_URL)" up

# ---------- Docker Compose ----------

# Одна команда: db → миграции → сборка образов → redis, ledger, gateway.
# --wait ждёт, пока все healthcheck станут healthy (ledger: gRPC health, gateway: /ready).
compose-up: migrate-up ## развернуть стенд: db + миграции + ledger + gateway
	docker compose up -d --build --wait
	@echo "Стенд готов: curl http://localhost:$(or $(GATEWAY_HOST_PORT),8080)/ping"

compose-down: ## остановить стенд (данные БД остаются в томе pgdata)
	docker compose down

compose-ps: ## состояние контейнеров
	docker compose ps

logs: ## поток логов gateway, ledger и db
	docker compose logs -f --tail=100 gateway ledger db

docker-build: ## собрать образы по отдельности, без compose
	docker build -t cashapp-ledger ./ledger
	docker build -t cashapp-gateway ./gateway

# ---------- Локальный запуск без Docker (база — из compose или своя) ----------

run-ledger: ## запустить Ledger локально (gRPC на :LEDGER_GRPC_PORT)
	cd ledger && DATABASE_URL='$(DATABASE_URL)' GRPC_PORT=$(LEDGER_GRPC_PORT) go run .

run-gateway: ## запустить Gateway локально (LEDGER_ADDR=localhost:LEDGER_GRPC_PORT)
	cd gateway && HTTP_PORT=$(HTTP_PORT) LEDGER_ADDR=localhost:$(LEDGER_GRPC_PORT) go run .

clean: ## удалить бинарники и отчёты покрытия
	rm -rf bin ledger/cover.out ledger/cover.html gateway/cover.out gateway/cover.html
