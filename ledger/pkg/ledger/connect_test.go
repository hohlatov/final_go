package ledger

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
)

// restoreState возвращает глобальное хранилище, которое было до теста:
// Connect и Close подменяют его.
func restoreState(t *testing.T) {
	t.Helper()
	stateMu.RLock()
	s, conn, c := current, dbConn, cacheC
	stateMu.RUnlock()
	t.Cleanup(func() {
		stateMu.Lock()
		current, dbConn, cacheC = s, conn, c
		stateMu.Unlock()
	})
}

func TestConnectErrors(t *testing.T) {
	restoreState(t)

	t.Run("db_unreachable", func(t *testing.T) {
		before := getStore()
		t.Setenv("DATABASE_URL", "postgres://u:secret@127.0.0.1:1/cashapp?sslmode=disable&connect_timeout=2")
		err := Connect(context.Background())
		if err == nil || !strings.Contains(err.Error(), "не удалось подключиться к PostgreSQL") {
			t.Fatalf("ожидалась понятная ошибка подключения, получено %v", err)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("пароль попал в текст ошибки: %v", err)
		}
		if getStore() != before {
			t.Error("при ошибке подключения хранилище не должно меняться")
		}
	})

	t.Run("bad_redis_db", func(t *testing.T) {
		dsn := os.Getenv("TEST_DATABASE_URL")
		if dsn == "" {
			t.Skip("TEST_DATABASE_URL не задана")
		}
		t.Setenv("DATABASE_URL", dsn)
		t.Setenv("REDIS_DB", "abc")
		if err := Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "REDIS_DB") {
			t.Errorf("ожидалась ошибка REDIS_DB, получено %v", err)
		}
	})
}

func TestConnectAndClose(t *testing.T) {
	requirePostgres(t)
	restoreState(t)
	mr := miniredis.RunT(t)

	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	t.Setenv("REDIS_ADDR", mr.Addr())
	if err := Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if _, ok := getStore().(*postgresStore); !ok || getCache() == nil {
		t.Fatalf("после Connect ожидались PostgreSQL и кеш, получено %T, cache=%v", getStore(), getCache())
	}
	Reset()
	if _, err := ListBudgets(); err != nil || !mr.Exists(budgetsCacheKey) {
		t.Errorf("ListBudgets через Connect: err=%v, кеш записан=%v", err, mr.Exists(budgetsCacheKey))
	}

	if err := Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if _, ok := getStore().(*memoryStore); !ok || getCache() != nil {
		t.Errorf("после Close ожидалось хранилище в памяти без кеша, получено %T", getStore())
	}
}

func TestConnectWithoutRedis(t *testing.T) {
	requirePostgres(t)
	restoreState(t)

	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	t.Setenv("REDIS_ADDR", "127.0.0.1:1")
	if err := Connect(context.Background()); err != nil {
		t.Fatalf("недоступный Redis не должен мешать запуску: %v", err)
	}
	if getCache() != nil {
		t.Error("кеш должен быть выключен")
	}
	_ = Close()
}
