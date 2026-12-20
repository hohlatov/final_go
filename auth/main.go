// Сервис Auth: регистрация и вход пользователей, выпуск JWT.
//
// gRPC-сервер auth.v1.AuthService на 0.0.0.0:$GRPC_PORT (по умолчанию 50052).
// Пользователи хранятся в PostgreSQL (таблица users), пароли — bcrypt-хешами.
// Токен подписывается JWT_SECRET; Gateway проверяет его тем же секретом.
//
// Переменные окружения:
//
//	DATABASE_URL      DSN PostgreSQL (обязательно)
//	JWT_SECRET        секрет подписи HS256, не короче 32 байт (обязательно)
//	JWT_TTL           срок действия токена, по умолчанию 24h
//	JWT_ISSUER        издатель (iss), по умолчанию cashcraft-auth
//	GRPC_PORT         порт gRPC, по умолчанию 50052
//	SHUTDOWN_TIMEOUT  ожидание активных вызовов при остановке, по умолчанию 10s
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"auth/internal/grpcserver"
	"auth/internal/password"
	"auth/internal/repository/pg"
	"auth/internal/service"
	"auth/internal/token"
)

const (
	defaultPort            = "50052"
	defaultShutdownTimeout = 10 * time.Second
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "проверить health-статус сервера на localhost:$GRPC_PORT (для Docker)")
	flag.Parse()

	if *healthcheck {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		port, err := portFromEnv()
		if err == nil {
			// IP, а не localhost: иначе gRPC-клиент идёт в DNS, и медленный
			// DNS в Docker делает здоровый сервис «unhealthy».
			err = grpcserver.Probe(ctx, "127.0.0.1:"+port)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "auth не готов:", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		log.Fatalf("Auth не запущен: %v", err)
	}
}

func serve(ctx context.Context) error {
	port, err := portFromEnv()
	if err != nil {
		return err
	}
	shutdown := defaultShutdownTimeout
	if v := strings.TrimSpace(os.Getenv("SHUTDOWN_TIMEOUT")); v != "" {
		if shutdown, err = time.ParseDuration(v); err != nil || shutdown <= 0 {
			return fmt.Errorf("SHUTDOWN_TIMEOUT должна быть положительной длительностью, получено %q", v)
		}
	}
	tokenCfg, err := token.ConfigFromEnv()
	if err != nil {
		return err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL не задана")
	}

	db, err := pg.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	log.Printf("auth: подключено к PostgreSQL %s", pg.Redact(dsn))

	issuer, err := token.NewIssuer(tokenCfg)
	if err != nil {
		return err
	}
	svc, err := service.New(pg.NewUsers(db), password.NewBcrypt(), issuer)
	if err != nil {
		return err
	}
	log.Printf("auth: JWT HS256, издатель %q, срок действия %s", tokenCfg.Issuer, tokenCfg.TTL)
	return grpcserver.Run(ctx, "0.0.0.0:"+port, svc, shutdown, nil)
}

func portFromEnv() (string, error) {
	v := strings.TrimSpace(os.Getenv("GRPC_PORT"))
	if v == "" {
		return defaultPort, nil
	}
	if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("GRPC_PORT должна быть номером порта 0–65535, получено %q", v)
	}
	return v, nil
}
