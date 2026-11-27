package ledger

// Общая настройка тестов пакета.
//
// По умолчанию тесты работают с хранилищем в памяти и не требуют БД.
// Если задана TEST_DATABASE_URL, ВСЕ тесты пакета выполняются против PostgreSQL:
//
//	TEST_DATABASE_URL="postgres://localhost:5432/cashapp_test?sslmode=disable" go test ./...
//
// Тесты очищают таблицы (TRUNCATE), поэтому имя базы обязано содержать "test".

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"ledger/internal/db"
)

// testDB — подключение к тестовой базе, nil если TEST_DATABASE_URL не задана.
var testDB *postgresStore

func TestMain(m *testing.M) {
	if dsn := os.Getenv("TEST_DATABASE_URL"); dsn != "" {
		if err := checkTestDSN(dsn); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		conn, err := db.Open(context.Background(), dsn)
		if err == nil {
			err = verifySchema(context.Background(), conn)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "TEST_DATABASE_URL: %v\n", err)
			os.Exit(1)
		}
		testDB = newPostgresStore(conn)
		useStore(testDB, nil)
		fmt.Fprintf(os.Stderr, "ledger tests: PostgreSQL %s\n", db.Redact(dsn))
	}
	code := m.Run()
	if testDB != nil {
		_ = testDB.db.Close()
	}
	os.Exit(code)
}

// checkTestDSN не даёт случайно запустить TRUNCATE на рабочей базе.
func checkTestDSN(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("TEST_DATABASE_URL: %w", err)
	}
	if name := strings.TrimPrefix(u.Path, "/"); !strings.Contains(name, "test") {
		return fmt.Errorf("TEST_DATABASE_URL указывает на базу %q: тесты очищают таблицы, "+
			"поэтому имя базы должно содержать \"test\" (например, cashapp_test)", name)
	}
	return nil
}

// requirePostgres пропускает тест, если тестовая база не настроена.
func requirePostgres(t *testing.T) *postgresStore {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL не задана — тест PostgreSQL пропущен")
	}
	return testDB
}

func listTx(t *testing.T) []Transaction {
	t.Helper()
	txs, err := ListTransactions()
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	return txs
}

func listBudgets(t *testing.T) []Budget {
	t.Helper()
	bs, err := ListBudgets()
	if err != nil {
		t.Fatalf("ListBudgets: %v", err)
	}
	return bs
}

func spent(t *testing.T, category string) float64 {
	t.Helper()
	s, err := SpentByCategory(category)
	if err != nil {
		t.Fatalf("SpentByCategory: %v", err)
	}
	return s
}

func getBudget(t *testing.T, category string) (Budget, bool) {
	t.Helper()
	b, ok, err := GetBudget(category)
	if err != nil {
		t.Fatalf("GetBudget: %v", err)
	}
	return b, ok
}
