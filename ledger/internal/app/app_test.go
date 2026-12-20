package app

// Тесты фабрики. Сценарии с настоящей БД выполняются, только если задана
// TEST_DATABASE_URL; Redis подменяется miniredis.

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"ledger/internal/domain"
	"ledger/internal/repository/rediscache"
	"ledger/internal/testdb"
)

func requirePostgres(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv(testdb.EnvVar)
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL не задана — тест PostgreSQL пропущен")
	}
	if err := testdb.CheckDSN(dsn); err != nil {
		t.Fatal(err)
	}
	return dsn
}

func TestNewErrors(t *testing.T) {
	t.Run("db_unreachable", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://u:secret@127.0.0.1:1/cashapp?sslmode=disable&connect_timeout=2")
		svc, closeFn, err := New(context.Background())
		if err == nil || !strings.Contains(err.Error(), "не удалось подключиться к PostgreSQL") {
			t.Fatalf("ожидалась понятная ошибка подключения, получено %v", err)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("пароль попал в текст ошибки: %v", err)
		}
		if svc != nil || closeFn != nil {
			t.Error("при ошибке фабрика не должна возвращать сервис и close")
		}
	})

	// Конфигурация проверяется до подключения, поэтому БД не нужна.
	t.Run("bad_redis_db", func(t *testing.T) {
		t.Setenv("REDIS_DB", "abc")
		if _, _, err := New(context.Background()); err == nil || !strings.Contains(err.Error(), "REDIS_DB") {
			t.Errorf("ожидалась ошибка REDIS_DB, получено %v", err)
		}
	})

	t.Run("canceled_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		t.Setenv("DATABASE_URL", "postgres://u@127.0.0.1:5432/cashapp?sslmode=disable")
		if _, _, err := New(ctx); err == nil {
			t.Error("фабрика должна передавать ctx в Ping и вернуть ошибку при отменённом ctx")
		}
	})
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://a@b:1/c")
	t.Setenv("REDIS_ADDR", "redis:6380")
	t.Setenv("REDIS_DB", "2")
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DatabaseURL != "postgres://a@b:1/c" || cfg.Redis.Addr != "redis:6380" || cfg.Redis.DB != 2 {
		t.Errorf("конфигурация %+v", cfg)
	}
}

func TestNewWithPostgresAndRedis(t *testing.T) {
	dsn := requirePostgres(t)
	mr := miniredis.RunT(t)
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("REDIS_ADDR", mr.Addr())
	ctx := context.Background()

	svc, closeFn, err := New(ctx)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	conn, err := testdb.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := testdb.Truncate(ctx, conn); err != nil {
		t.Fatal(err)
	}

	// Сервис собран поверх PostgreSQL и кеша: данные пишутся в БД, список бюджетов кешируется.
	if _, err := svc.SetBudget(ctx, domain.Budget{Category: "Еда", Limit: 5000}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM budgets WHERE category = 'еда'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("бюджет не попал в таблицу budgets: n=%d, err=%v", n, err)
	}
	// Таблицы очищены, поэтому после одной записи версия данных равна 1.
	key := rediscache.Prefix(ctx, 1) + rediscache.BudgetsKey
	if _, err := svc.ListBudgets(ctx); err != nil || !mr.Exists(key) {
		t.Errorf("ListBudgets: err=%v, ключ %s не записан; ключи: %v", err, key, mr.Keys())
	}
	r1, _ := svc.GetReportSummary(ctx, someDay, someDay)
	r2, _ := svc.GetReportSummary(ctx, someDay, someDay)
	if r1.FromCache || !r2.FromCache {
		t.Errorf("отчёт: первый FromCache=%v, второй FromCache=%v; ожидалось false, true", r1.FromCache, r2.FromCache)
	}
	_ = testdb.Truncate(ctx, conn)

	if err := closeFn(); err != nil {
		t.Errorf("close: %v", err)
	}
	if _, err := svc.ListTransactions(ctx); err == nil {
		t.Error("после close пул БД должен быть закрыт")
	}
}

func TestNewWithoutRedis(t *testing.T) {
	dsn := requirePostgres(t)
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("REDIS_ADDR", "127.0.0.1:1")
	ctx := context.Background()

	svc, closeFn, err := New(ctx)
	if err != nil {
		t.Fatalf("недоступный Redis не должен мешать запуску: %v", err)
	}
	defer closeFn()
	r1, err1 := svc.GetReportSummary(ctx, someDay, someDay)
	r2, err2 := svc.GetReportSummary(ctx, someDay, someDay)
	if err1 != nil || err2 != nil || r1.FromCache || r2.FromCache {
		t.Errorf("без Redis отчёт всегда считается в БД: %v %v %v %v", r1.FromCache, r2.FromCache, err1, err2)
	}
}

func TestNewInMemory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b := NewInMemory(), NewInMemory()
	if _, err := a.AddTransaction(ctx, domain.Transaction{Amount: 1, Category: "еда"}); err != nil {
		t.Fatal(err)
	}
	if txs, _ := b.ListTransactions(ctx); len(txs) != 0 {
		t.Error("экземпляры сервиса в памяти не должны делить данные")
	}
}

var someDay = time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC)
