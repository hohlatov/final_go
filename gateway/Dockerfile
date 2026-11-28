# syntax=docker/dockerfile:1
#
# Образ Gateway: двухэтапная сборка.
#
# Gateway подключает Ledger как локальный модуль (replace ledger => ../ledger
# в go.mod), поэтому кроме основного контекста ./gateway сборке нужен второй,
# именованный контекст "ledger" с исходниками ../ledger:
#
#   docker build --build-context ledger=./ledger -t cashapp-gateway ./gateway
#
# В docker-compose.yml это задано через build.additional_contexts.

# ---------- builder ----------
FROM golang:1.26-alpine AS builder

WORKDIR /src/gateway

# Сначала только go.mod/go.sum обоих модулей: слой с зависимостями
# кешируется и не пересобирается, пока они не изменились.
COPY --from=ledger go.mod go.sum /src/ledger/
COPY go.mod go.sum ./
RUN go mod download

# Исходники Ledger (на него указывает replace ../ledger) и Gateway.
COPY --from=ledger . /src/ledger/
COPY . .

# Статический бинарь без отладочной информации.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/gateway .

# ---------- runner ----------
FROM alpine:3.22

# Отдельный непривилегированный пользователь; wget из busybox нужен healthcheck.
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/gateway /app/gateway
USER app

EXPOSE 8080
# exec-форма: gateway — PID 1 и сам получает SIGTERM от docker stop
# (корректная остановка сервера и закрытие пула БД).
ENTRYPOINT ["/app/gateway"]
CMD ["-addr", ":8080"]
