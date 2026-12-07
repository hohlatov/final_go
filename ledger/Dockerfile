# syntax=docker/dockerfile:1
#
# Образ Ledger: двухэтапная сборка. С ДЗ 12 Ledger — отдельный процесс с
# gRPC-сервером на 0.0.0.0:$GRPC_PORT (по умолчанию 50051).
#
#   docker build -t cashapp-ledger ./ledger
#   docker run --rm -e DATABASE_URL=... -p 50051:50051 cashapp-ledger   # gRPC-сервер
#   docker run --rm cashapp-ledger -demo                                # демонстрация в памяти, без БД
#   docker run --rm -e DATABASE_URL=... cashapp-ledger -status          # состояние БД

# ---------- builder ----------
FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/ledger .

# ---------- runner ----------
FROM alpine:3.22

RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/ledger /app/ledger
# Пример бюджетов для режима -demo и флага -budgets.
COPY --from=builder /src/budgets.json /app/budgets.json
USER app

EXPOSE 50051
# Healthcheck в compose: /app/ledger -healthcheck (gRPC Health Checking Protocol).
# exec-форма: SIGTERM от docker stop получает сам ledger (health → NOT_SERVING,
# GracefulStop, закрытие пула БД).
ENTRYPOINT ["/app/ledger"]
