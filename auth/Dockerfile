# syntax=docker/dockerfile:1
#
# Образ Auth: двухэтапная сборка. gRPC-сервер auth.v1.AuthService на 0.0.0.0:$GRPC_PORT (50052).
#
#   docker build -t cashapp-auth ./auth

# ---------- builder ----------
FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/auth .

# ---------- runner ----------
FROM alpine:3.22

RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/auth /app/auth
USER app

EXPOSE 50052
# Healthcheck в compose: /app/auth -healthcheck (gRPC Health Checking Protocol).
ENTRYPOINT ["/app/auth"]
