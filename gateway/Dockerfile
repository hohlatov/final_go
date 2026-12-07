# syntax=docker/dockerfile:1
#
# Образ Gateway: двухэтапная сборка.
#
# С ДЗ 12 Gateway не зависит от модуля ledger: он вызывает Ledger по gRPC через
# локально сгенерированный пакет gateway/ledger/v1, поэтому достаточно контекста ./gateway:
#
#   docker build -t cashapp-gateway ./gateway

# ---------- builder ----------
FROM golang:1.26-alpine AS builder

WORKDIR /src

# Сначала только go.mod/go.sum: слой с зависимостями кешируется
# и не пересобирается, пока они не изменились.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Статический бинарь без отладочной информации.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/gateway .

# ---------- runner ----------
FROM alpine:3.22

# Отдельный непривилегированный пользователь; wget из busybox нужен healthcheck (/ready).
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/gateway /app/gateway
USER app

# Порт HTTP задаётся переменной HTTP_PORT (по умолчанию 8080).
EXPOSE 8080
# exec-форма: gateway — PID 1 и сам получает SIGTERM от docker stop
# (/ready → 503, завершение активных запросов, закрытие подключения к Ledger).
ENTRYPOINT ["/app/gateway"]
