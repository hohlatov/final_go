// Package testdb — общая настройка тестов, которые идут против PostgreSQL.
// Импортируется только из _test.go файлов.
//
// Тестовая база задаётся переменной TEST_DATABASE_URL. Тесты очищают таблицы
// (TRUNCATE), поэтому имя базы обязано содержать "test" (например, cashapp_test).
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"

	"ledger/internal/db"
	"ledger/internal/repository/pg"
)

// EnvVar — переменная окружения с DSN тестовой базы.
const EnvVar = "TEST_DATABASE_URL"

// Open подключается к тестовой базе. Если EnvVar не задана, возвращает (nil, nil):
// тесты тогда идут на репозиториях в памяти.
func Open(ctx context.Context) (*sql.DB, error) {
	dsn := os.Getenv(EnvVar)
	if dsn == "" {
		return nil, nil
	}
	if err := CheckDSN(dsn); err != nil {
		return nil, err
	}
	conn, err := db.Open(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvVar, err)
	}
	if err := pg.CheckSchema(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%s: %w", EnvVar, err)
	}
	return conn, nil
}

// CheckDSN не даёт случайно запустить TRUNCATE на рабочей базе.
func CheckDSN(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("%s: %w", EnvVar, err)
	}
	if name := strings.TrimPrefix(u.Path, "/"); !strings.Contains(name, "test") {
		return fmt.Errorf("%s указывает на базу %q: тесты очищают таблицы, "+
			"поэтому имя базы должно содержать \"test\" (например, cashapp_test)", EnvVar, name)
	}
	return nil
}

// Truncate очищает таблицы и сбрасывает счётчики id.
func Truncate(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `TRUNCATE expenses, budgets, data_versions RESTART IDENTITY`)
	return err
}
