# Управление проектом CashCraft. Список целей: make help
#
# Ledger, Auth и Gateway — отдельные Go-модули, поэтому `go test ./...` из корня
# не сработает: цели запускают команды в каждом модуле по очереди.
#
# Настройки берутся из .env (пример — .env.example), а если его нет — из значений
# по умолчанию ниже. Любую можно переопределить: make migrate-up DATABASE_URL=postgres://...

MODULES := ledger auth gateway

-include .env

POSTGRES_USER     ?= cashapp
POSTGRES_PASSWORD ?= cashapp
POSTGRES_DB       ?= cashapp
DB_HOST_PORT      ?= 5432
LEDGER_GRPC_PORT  ?= 50051
AUTH_GRPC_PORT    ?= 50052
HTTP_PORT         ?= 8080
GATEWAY_HOST_PORT ?= 8080
# DSN для goose и локального запуска: база compose через проброшенный порт.
DATABASE_URL      ?= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@localhost:$(DB_HOST_PORT)/$(POSTGRES_DB)?sslmode=disable
TEST_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/cashapp_test?sslmode=disable
# 1 — перед миграциями поднять db в compose; 0 — база своя (локальный PostgreSQL и т. п.).
COMPOSE_DB        ?= 1

MIGRATIONS       := ./ledger/migrations
AUTH_MIGRATIONS  := ./auth/migrations
# У Auth своя таблица версий goose: номера миграций сервисов не пересекаются.
AUTH_GOOSE_TABLE := auth_goose_db_version
GOBIN      := $(shell go env GOPATH 2>/dev/null)/bin
# goose из PATH или $GOPATH/bin; если его нет — запуск через go run (нужен только Go).
GOOSE      ?= $(or $(shell command -v goose 2>/dev/null),$(wildcard $(GOBIN)/goose),go run github.com/pressly/goose/v3/cmd/goose@v3.30.2)

.PHONY: help build test test-db cover proto proto-tools \
	migrate-up migrate-down migrate-status migrate-test db-up \
	compose-up compose-down compose-ps logs docker-build run-ledger run-auth run-gateway \
	demo clean

help: ## список целей
	@grep -hE '^[a-z-]+:.*## ' Makefile | awk -F':.*## ' '{printf "  make %-15s %s\n", $$1, $$2}'

# ---------- Сборка и тесты ----------

build: ## собрать бинарники bin/ledger, bin/auth и bin/gateway
	@mkdir -p bin
	@for m in $(MODULES); do \
		(cd $$m && CGO_ENABLED=0 go build -trimpath -o ../bin/$$m .) || exit 1; \
	done

test: ## go test ./... -race во всех модулях (без внешних сервисов)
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

# Сгенерированный gRPC-код (*.pb.go) из отчёта исключается: его не тестируют.
cover: ## покрытие: cover.out и cover.html в каждом модуле (без *.pb.go)
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test ./... -count=1 -cover -coverprofile=cover.out >/dev/null \
			&& grep -v '\.pb\.go:' cover.out > cover.tmp && mv cover.tmp cover.out \
			&& go tool cover -html=cover.out -o cover.html \
			&& go tool cover -func=cover.out | tail -1) || exit 1; \
	done

# ---------- gRPC ----------

proto-tools: ## установить protoc-gen-go и protoc-gen-go-grpc
	go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

# Один .proto → одинаковый код в нескольких модулях: каждый сервис импортирует
# свой локальный пакет, общих модулей не нужно.
#   ledger.proto → ledger/ledger/v1 (сервер) и gateway/ledger/v1 (клиент)
#   auth.proto   → auth/auth/v1 (сервер)     и gateway/auth/v1 (клиент)
PROTOC := PATH="$$PATH:$(GOBIN)" protoc -I ./proto

proto: ## сгенерировать gRPC-код из proto/ (ledger.proto, auth.proto)
	@for m in ledger gateway; do \
		$(PROTOC) --go_out=./$$m --go_opt=paths=source_relative \
			--go-grpc_out=./$$m --go-grpc_opt=paths=source_relative \
			proto/ledger/v1/ledger.proto || exit 1; \
	done
	@for m in auth gateway; do \
		$(PROTOC) --go_out=./$$m --go_opt=paths=source_relative \
			--go-grpc_out=./$$m --go-grpc_opt=paths=source_relative \
			proto/auth/v1/auth.proto || exit 1; \
	done
	@echo "gRPC-код сгенерирован: ledger/ledger/v1, gateway/ledger/v1, auth/auth/v1, gateway/auth/v1"

# ---------- Миграции Goose с хоста (DATABASE_URL из .env) ----------
# В compose миграции применяет сервис migrate сам; эти цели — для своей базы или ручного запуска.

# При COMPOSE_DB=1 сначала поднимает db в compose и ждёт healthcheck.
db-up: ## поднять PostgreSQL в compose и дождаться healthy
	docker compose up -d --wait db

migrate-up: $(if $(filter 1,$(COMPOSE_DB)),db-up) ## применить миграции Ledger и Auth (goose up)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" up
	$(GOOSE) -dir $(AUTH_MIGRATIONS) -table $(AUTH_GOOSE_TABLE) postgres "$(DATABASE_URL)" up

migrate-down: ## откатить последнюю миграцию Ledger (goose down)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" down

migrate-status: ## состояние миграций Ledger и Auth
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(DATABASE_URL)" status
	$(GOOSE) -dir $(AUTH_MIGRATIONS) -table $(AUTH_GOOSE_TABLE) postgres "$(DATABASE_URL)" status

migrate-test: ## миграции Ledger и Auth для тестовой базы (TEST_DATABASE_URL)
	$(GOOSE) -dir $(MIGRATIONS) postgres "$(TEST_DATABASE_URL)" up
	$(GOOSE) -dir $(AUTH_MIGRATIONS) -table $(AUTH_GOOSE_TABLE) postgres "$(TEST_DATABASE_URL)" up

# ---------- Docker Compose ----------

# Одна команда: db → migrate (goose в контейнере) → redis, ledger, auth → gateway.
# --wait ждёт, пока все healthcheck станут healthy (ledger/auth: gRPC health, gateway: /ready).
compose-up: ## развернуть стенд: db + redis + миграции + ledger + auth + gateway
	docker compose up -d --build --wait
	@echo "Стенд готов: curl http://localhost:$(GATEWAY_HOST_PORT)/ping; Swagger UI: http://localhost:$(GATEWAY_HOST_PORT)/docs"

compose-down: ## остановить стенд (данные БД остаются в томе pgdata)
	docker compose down

compose-ps: ## состояние контейнеров
	docker compose ps -a

logs: ## поток логов gateway, ledger, auth и migrate
	docker compose logs -f --tail=100 gateway ledger auth migrate

docker-build: ## собрать образы по отдельности, без compose
	docker build -t cashapp-ledger ./ledger
	docker build -t cashapp-auth ./auth
	docker build -t cashapp-gateway ./gateway

demo: ## сценарий проверки по cURL против запущенного стенда (scripts/demo.sh)
	./scripts/demo.sh http://localhost:$(GATEWAY_HOST_PORT)

# ---------- Локальный запуск без Docker (база — из compose или своя) ----------

run-ledger: ## запустить Ledger локально (gRPC на :LEDGER_GRPC_PORT)
	cd ledger && DATABASE_URL='$(DATABASE_URL)' GRPC_PORT=$(LEDGER_GRPC_PORT) go run .

run-auth: ## запустить Auth локально (gRPC на :AUTH_GRPC_PORT)
	cd auth && DATABASE_URL='$(DATABASE_URL)' GRPC_PORT=$(AUTH_GRPC_PORT) JWT_SECRET='$(JWT_SECRET)' go run .

run-gateway: ## запустить Gateway локально (Ledger и Auth на localhost)
	cd gateway && HTTP_PORT=$(HTTP_PORT) LEDGER_ADDR=localhost:$(LEDGER_GRPC_PORT) \
		AUTH_ADDR=localhost:$(AUTH_GRPC_PORT) JWT_SECRET='$(JWT_SECRET)' go run .

clean: ## удалить бинарники и отчёты покрытия
	rm -rf bin ledger/cover.out ledger/cover.html gateway/cover.out gateway/cover.html
