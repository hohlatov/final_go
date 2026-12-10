package pg

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"auth/internal/repository/repotest"
)

// Тест против настоящего PostgreSQL: TEST_DATABASE_URL с примененными миграциями
// Auth (имя базы должно содержать "test"). Без переменной — пропускается.
func TestUsers(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" || !strings.Contains(dsn, "test") {
		t.Skip("TEST_DATABASE_URL не задана (или имя базы без \"test\")")
	}
	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repotest.Run(t, NewUsers(db), fmt.Sprintf("pg-test-%d", time.Now().UnixNano()))
}

func TestRedact(t *testing.T) {
	if got := Redact("postgres://u:secret@db:5432/x"); strings.Contains(got, "secret") {
		t.Errorf("пароль не скрыт: %s", got)
	}
	if got := Redact("host=db password=secret"); strings.Contains(got, "secret") {
		t.Errorf("пароль не скрыт: %s", got)
	}
}
