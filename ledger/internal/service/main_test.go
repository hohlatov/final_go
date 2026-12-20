package service

// Общая настройка тестов сервиса.
//
// Сервис получает репозитории через конструктор, поэтому каждый тест собирает
// свой экземпляр (setup). По умолчанию это репозитории в памяти, и БД не нужна.
// Если задана TEST_DATABASE_URL, те же тесты идут через repository/pg:
//
//	TEST_DATABASE_URL="postgres://localhost:5432/cashapp_test?sslmode=disable" go test ./...
//
// Сам пакет service про реализации хранения не знает: их подставляют только тесты.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"ledger/internal/cache"
	"ledger/internal/domain"
	"ledger/internal/repository/memory"
	"ledger/internal/repository/pg"
	"ledger/internal/repository/rediscache"
	"ledger/internal/testdb"
)

// testDB — пул тестовой базы, nil если TEST_DATABASE_URL не задана.
var testDB *sql.DB

func TestMain(m *testing.M) {
	conn, err := testdb.Open(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testDB = conn
	if testDB != nil {
		fmt.Fprintln(os.Stderr, "service tests: PostgreSQL")
	}
	code := m.Run()
	if testDB != nil {
		_ = testDB.Close()
	}
	os.Exit(code)
}

var someDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

// testService — сервис под тестом и его окружение.
type testService struct {
	svc      Service
	ctx      context.Context
	versions domain.DataVersions // задано в setupWithCache
}

// repos возвращает свежие репозитории: в памяти или поверх очищенной тестовой базы.
func repos(t *testing.T) (domain.BudgetRepository, domain.ExpenseRepository, domain.TxManager, domain.DataVersions) {
	t.Helper()
	if testDB == nil {
		v := memory.NewVersions()
		return memory.NewBudgetRepository(v), memory.NewExpenseRepository(v), memory.NewTxManager(), v
	}
	truncate := func() {
		if err := testdb.Truncate(context.Background(), testDB); err != nil {
			t.Fatalf("очистка тестовой базы: %v", err)
		}
	}
	truncate()
	t.Cleanup(truncate)
	return pg.NewBudgetRepository(testDB), pg.NewExpenseRepository(testDB), pg.NewTxManager(testDB), pg.NewVersions(testDB)
}

// setup собирает сервис без кеша.
func setup(t *testing.T) *testService {
	t.Helper()
	b, e, tx, _ := repos(t)
	return &testService{svc: New(b, e, tx, nil), ctx: context.Background()}
}

// setupWithCache собирает сервис с кешем Redis так же, как internal/app,
// только вместо настоящего Redis — miniredis (Redis в памяти, умеет «перематывать» TTL).
func setupWithCache(t *testing.T) (*testService, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	c := cache.New(rdb)

	b, e, tx, v := repos(t)
	svc := New(rediscache.NewBudgetRepository(b, c, v, rediscache.DefaultTTL), e, tx,
		rediscache.NewReportCache(c, v, rediscache.DefaultTTL))
	return &testService{svc: svc, ctx: context.Background(), versions: v}, mr
}

// key — ключ кеша для текущей версии данных пользователя из ctx.
func (s *testService) key(t *testing.T, ctx context.Context, name string) string {
	t.Helper()
	v, err := s.versions.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return rediscache.Prefix(ctx, v) + name
}

func (s *testService) add(tx domain.Transaction) error {
	_, err := s.svc.AddTransaction(s.ctx, tx)
	return err
}

func (s *testService) setBudget(b domain.Budget) error {
	_, err := s.svc.SetBudget(s.ctx, b)
	return err
}

func (s *testService) mustSetBudget(t *testing.T, b domain.Budget) {
	t.Helper()
	if err := s.setBudget(b); err != nil {
		t.Fatalf("SetBudget(%+v): %v", b, err)
	}
}

func (s *testService) listTx(t *testing.T) []domain.Transaction {
	t.Helper()
	txs, err := s.svc.ListTransactions(s.ctx)
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	return txs
}

func (s *testService) listBudgets(t *testing.T) []domain.Budget {
	t.Helper()
	bs, err := s.svc.ListBudgets(s.ctx)
	if err != nil {
		t.Fatalf("ListBudgets: %v", err)
	}
	return bs
}

func (s *testService) spent(t *testing.T, category string) float64 {
	t.Helper()
	v, err := s.svc.SpentByCategory(s.ctx, category)
	if err != nil {
		t.Fatalf("SpentByCategory: %v", err)
	}
	return v
}

func (s *testService) getBudget(t *testing.T, category string) (domain.Budget, bool) {
	t.Helper()
	b, ok, err := s.svc.GetBudget(s.ctx, category)
	if err != nil {
		t.Fatalf("GetBudget: %v", err)
	}
	return b, ok
}

func date(s string) time.Time {
	d, err := time.Parse(domain.DateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}
