// Package db открывает подключение к PostgreSQL по настройкам из окружения.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // регистрирует драйвер "pgx" для database/sql
)

// Параметры пула соединений.
const (
	MaxOpenConns    = 10
	MaxIdleConns    = 5
	ConnMaxLifetime = 30 * time.Minute
	ConnMaxIdleTime = 5 * time.Minute

	pingTimeout = 5 * time.Second
)

// DSNFromEnv возвращает строку подключения.
//
// Приоритет у DATABASE_URL. Если она не задана, DSN собирается из
// DB_HOST, DB_PORT, DB_USER, DB_PASS, DB_NAME, DB_SSLMODE со значениями
// по умолчанию для локальной разработки:
// postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable.
func DSNFromEnv() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(getenv("DB_USER", "postgres"), getenv("DB_PASS", "postgres")),
		Host:     net.JoinHostPort(getenv("DB_HOST", "localhost"), getenv("DB_PORT", "5432")),
		Path:     "/" + getenv("DB_NAME", "cashapp"),
		RawQuery: "sslmode=" + url.QueryEscape(getenv("DB_SSLMODE", "disable")),
	}
	return u.String()
}

// Redact скрывает пароль в DSN, чтобы его можно было писать в лог.
func Redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		return "<DSN в нестандартном формате>"
	}
	return u.Redacted()
}

// Open открывает пул соединений через драйвер pgx, настраивает его
// и проверяет доступность базы через Ping.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("некорректная строка подключения: %w", err)
	}

	conn.SetMaxOpenConns(MaxOpenConns)
	conn.SetMaxIdleConns(MaxIdleConns)
	conn.SetConnMaxLifetime(ConnMaxLifetime)
	conn.SetConnMaxIdleTime(ConnMaxIdleTime)

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := conn.PingContext(pingCtx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("база данных не отвечает: %w", err)
	}
	return conn, nil
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
