package api

// По умолчанию тесты API работают с ledger в памяти. Если задана
// TEST_DATABASE_URL, те же тесты идут через настоящий PostgreSQL:
//
//	TEST_DATABASE_URL="postgres://localhost:5432/cashapp_test?sslmode=disable" go test ./...
//
// Redis в этом режиме подключается, только если задана TEST_REDIS_ADDR
// (тогда проверяется и X-Cache: HIT). Тесты очищают таблицы, поэтому имя
// базы обязано содержать "test".

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"ledger/pkg/ledger"
)

func TestMain(m *testing.M) {
	if dsn := os.Getenv("TEST_DATABASE_URL"); dsn != "" {
		u, err := url.Parse(dsn)
		if err != nil || !strings.Contains(strings.TrimPrefix(u.Path, "/"), "test") {
			fmt.Fprintln(os.Stderr, "TEST_DATABASE_URL должна указывать на базу с \"test\" в имени: тесты очищают таблицы")
			os.Exit(1)
		}
		os.Setenv("DATABASE_URL", dsn)
		if addr := os.Getenv("TEST_REDIS_ADDR"); addr != "" {
			os.Setenv("REDIS_ADDR", addr)
		} else {
			os.Setenv("REDIS_ADDR", "127.0.0.1:1") // заведомо недоступен — кеш выключен
		}
		if err := ledger.Connect(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = ledger.Close()
	os.Exit(code)
}
