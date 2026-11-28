# syntax=docker/dockerfile:1
#
# Образ Ledger: двухэтапная сборка. В ДЗ 11 Ledger работает как библиотека
# внутри Gateway и в compose не запускается; образ собирается для будущих задач.
#
#   docker build -t cashapp-ledger ./ledger
#   docker run --rm cashapp-ledger -demo                      # демонстрация в памяти, без БД
#   docker run --rm -e DATABASE_URL=... cashapp-ledger        # состояние БД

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

ENTRYPOINT ["/app/ledger"]
