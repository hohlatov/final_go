package pg_test

// Интеграционные тесты репозиториев PostgreSQL. Нужна TEST_DATABASE_URL,
// иначе тесты пропускаются. Бизнес-правила здесь не проверяются — это делают
// тесты сервиса; здесь — SQL, ограничения схемы и транзакции.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"ledger/internal/domain"
	"ledger/internal/repository/pg"
	"ledger/internal/testdb"
)

var testDB *sql.DB

func TestMain(m *testing.M) {
	conn, err := testdb.Open(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testDB = conn
	code := m.Run()
	if testDB != nil {
		_ = testDB.Close()
	}
	os.Exit(code)
}

func setup(t *testing.T) context.Context {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL не задана — тест PostgreSQL пропущен")
	}
	ctx := context.Background()
	truncate := func() {
		if err := testdb.Truncate(ctx, testDB); err != nil {
			t.Fatal(err)
		}
	}
	truncate()
	t.Cleanup(truncate)
	return ctx
}

var day = time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC)

func TestBudgetRepository(t *testing.T) {
	ctx := setup(t)
	repo := pg.NewBudgetRepository(testDB)

	if _, ok, err := repo.GetByCategory(ctx, "еда"); ok || err != nil {
		t.Fatalf("бюджета ещё нет: ok=%v err=%v", ok, err)
	}
	for _, b := range []domain.Budget{{Category: "транспорт", Limit: 3000}, {Category: "еда", Limit: 5000}, {Category: "еда", Limit: 7000.5}} {
		if err := repo.Upsert(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if b, ok, err := repo.GetByCategory(ctx, "еда"); !ok || err != nil || b.Limit != 7000.5 {
		t.Errorf("UPSERT должен обновить лимит: %+v ok=%v err=%v", b, ok, err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].Category != "еда" || list[1].Category != "транспорт" {
		t.Errorf("List (ORDER BY category): %+v, %v", list, err)
	}
}

func TestExpenseRepository(t *testing.T) {
	ctx := setup(t)
	repo := pg.NewExpenseRepository(testDB)

	in := []domain.Transaction{
		{Amount: 450, Category: "еда", Description: "ланч", Date: day},
		{Amount: 300, Category: "транспорт", Date: day.AddDate(0, 0, 1)},
		{Amount: 0.01, Category: "еда", Date: day},
	}
	for i, tx := range in {
		saved, err := repo.Add(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		if saved.ID != i+1 {
			t.Errorf("id %d, ожидался %d", saved.ID, i+1)
		}
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("List: %+v, %v", list, err)
	}
	// ORDER BY date DESC, id DESC; пустое описание (NULL) читается как "".
	if list[0].ID != 2 || list[1].ID != 3 || list[2].ID != 1 || list[1].Description != "" || list[2].Description != "ланч" {
		t.Errorf("порядок или описания: %+v", list)
	}
	if !list[2].Date.Equal(day) || list[2].Date.Location() != time.UTC {
		t.Errorf("дата %v, ожидалась %v UTC", list[2].Date, day)
	}

	if sum, err := repo.SumByCategory(ctx, "еда"); err != nil || sum != 450.01 {
		t.Errorf("SumByCategory: %v, %v", sum, err)
	}
	if sum, err := repo.SumByCategory(ctx, "нет"); err != nil || sum != 0 {
		t.Errorf("сумма по пустой категории: %v, %v", sum, err)
	}

	cats, err := repo.CategoriesInPeriod(ctx, day, day.AddDate(0, 0, 1))
	if err != nil || len(cats) != 2 || cats[0] != "еда" || cats[1] != "транспорт" {
		t.Errorf("CategoriesInPeriod (DISTINCT, по алфавиту): %v, %v", cats, err)
	}
	if empty, err := repo.CategoriesInPeriod(ctx, day.AddDate(1, 0, 0), day.AddDate(1, 0, 0)); err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("пустой период должен давать пустой срез: %#v, %v", empty, err)
	}
	s, err := repo.SumByCategoryInPeriod(ctx, "еда", day, day)
	if err != nil || s != (domain.CategorySummary{Category: "еда", Total: 450.01, Count: 2}) {
		t.Errorf("SumByCategoryInPeriod: %+v, %v", s, err)
	}
	if s, err := repo.SumByCategoryInPeriod(ctx, "транспорт", day, day); err != nil || s.Total != 0 || s.Count != 0 {
		t.Errorf("категория вне периода: %+v, %v", s, err)
	}
}

// Отмена контекста прерывает SQL: запросы выполняются через *Context-методы.
func TestContextCancelsQueries(t *testing.T) {
	ctx := setup(t)
	repo := pg.NewExpenseRepository(testDB)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repo.SumByCategoryInPeriod(canceled, "еда", day, day); !errors.Is(err, context.Canceled) {
		t.Errorf("отменённый ctx: ожидалась context.Canceled, получено %v", err)
	}
	if _, err := repo.CategoriesInPeriod(canceled, day, day); !errors.Is(err, context.Canceled) {
		t.Errorf("отменённый ctx: ожидалась context.Canceled, получено %v", err)
	}

	// Долгий запрос обрывается по таймауту ctx, а не ждёт 5 секунд.
	short, cancel2 := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel2()
	start := time.Now()
	err := pg.NewTxManager(testDB).WithinTx(short, func(ctx context.Context) error {
		_, err := testDB.ExecContext(ctx, `SELECT pg_sleep(5)`)
		return err
	})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("pg_sleep(5) должен прерваться по таймауту: err=%v, прошло %s", err, time.Since(start))
	}
}

// Данные переживают «перезапуск»: новые репозитории поверх того же пула их видят.
func TestPersistence(t *testing.T) {
	ctx := setup(t)
	saved, err := pg.NewExpenseRepository(testDB).Add(ctx, domain.Transaction{Amount: 450, Category: "еда", Description: "ланч", Date: day})
	if err != nil {
		t.Fatal(err)
	}
	txs, err := pg.NewExpenseRepository(testDB).List(ctx)
	if err != nil || len(txs) != 1 || txs[0] != saved {
		t.Fatalf("после пересоздания репозитория: %+v, %v; ожидалось [%+v]", txs, err, saved)
	}
}

// CHECK- и UNIQUE-ограничения из миграций защищают таблицы сами.
func TestConstraints(t *testing.T) {
	ctx := setup(t)

	if _, err := testDB.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 0)`); err == nil {
		t.Error("CHECK (limit_amount > 0) не сработал")
	}
	if _, err := testDB.ExecContext(ctx, `INSERT INTO expenses (amount, category, date) VALUES (0, 'еда', '2025-01-01')`); err == nil {
		t.Error("CHECK (amount <> 0) не сработал")
	}
	_, _ = testDB.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 1)`)
	if _, err := testDB.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 2)`); err == nil {
		t.Error("UNIQUE(category) не сработал")
	}
}

func TestTxManager(t *testing.T) {
	ctx := setup(t)
	m := pg.NewTxManager(testDB)
	expenses := pg.NewExpenseRepository(testDB)
	add := func(ctx context.Context) error {
		_, err := expenses.Add(ctx, domain.Transaction{Amount: 1, Category: "еда", Date: day})
		return err
	}

	t.Run("commit", func(t *testing.T) {
		if err := m.WithinTx(ctx, add); err != nil {
			t.Fatal(err)
		}
		if n, _ := expenses.SumByCategory(ctx, "еда"); n != 1 {
			t.Errorf("после COMMIT сумма %v, ожидалась 1", n)
		}
	})

	t.Run("rollback_on_error", func(t *testing.T) {
		boom := errors.New("boom")
		err := m.WithinTx(ctx, func(ctx context.Context) error {
			if err := add(ctx); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("ожидалась ошибка fn, получено %v", err)
		}
		if n, _ := expenses.SumByCategory(ctx, "еда"); n != 1 {
			t.Errorf("после ROLLBACK сумма %v, ожидалась 1", n)
		}
	})

	t.Run("nested_uses_same_tx", func(t *testing.T) {
		err := m.WithinTx(ctx, func(ctx context.Context) error {
			return m.WithinTx(ctx, add)
		})
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := expenses.SumByCategory(ctx, "еда"); n != 2 {
			t.Errorf("сумма %v, ожидалась 2", n)
		}
	})
}

// Внутри WithinTx GetByCategory блокирует строку бюджета (FOR UPDATE):
// вторая транзакция ждёт, пока первая не завершится.
func TestGetByCategoryLocksInTx(t *testing.T) {
	ctx := setup(t)
	budgets := pg.NewBudgetRepository(testDB)
	m := pg.NewTxManager(testDB)
	if err := budgets.Upsert(ctx, domain.Budget{Category: "еда", Limit: 100}); err != nil {
		t.Fatal(err)
	}

	locked, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.WithinTx(ctx, func(ctx context.Context) error {
			if _, _, err := budgets.GetByCategory(ctx, "еда"); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	waitCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	err := m.WithinTx(waitCtx, func(ctx context.Context) error {
		_, _, err := budgets.GetByCategory(ctx, "еда")
		return err
	})
	if err == nil {
		t.Error("вторая транзакция не должна получить заблокированный бюджет")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Вне транзакции чтение не блокируется.
	if _, ok, err := budgets.GetByCategory(ctx, "еда"); !ok || err != nil {
		t.Errorf("чтение без транзакции: ok=%v err=%v", ok, err)
	}
}

func TestCheckSchema(t *testing.T) {
	ctx := setup(t)
	if err := pg.CheckSchema(ctx, testDB); err != nil {
		t.Errorf("схема тестовой базы: %v", err)
	}
}

// Версия данных растёт вместе с записью и откатывается вместе с ней.
func TestDataVersions(t *testing.T) {
	ctx := setup(t)
	versions := pg.NewVersions(testDB)
	expenses, budgets := pg.NewExpenseRepository(testDB), pg.NewBudgetRepository(testDB)
	version := func() int64 {
		v, err := versions.Version(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	add := func(ctx context.Context) error {
		_, err := expenses.Add(ctx, domain.Transaction{Amount: 1, Category: "еда", Date: day})
		return err
	}

	if v := version(); v != 0 {
		t.Fatalf("до записей версия %d", v)
	}
	if err := budgets.Upsert(ctx, domain.Budget{Category: "еда", Limit: 10}); err != nil {
		t.Fatal(err)
	}
	if err := budgets.Upsert(ctx, domain.Budget{Category: "еда", Limit: 20}); err != nil {
		t.Fatal(err)
	}
	if err := add(ctx); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != 3 {
		t.Errorf("после трёх записей версия %d", v)
	}

	boom := errors.New("boom")
	err := pg.NewTxManager(testDB).WithinTx(ctx, func(ctx context.Context) error {
		if err := add(ctx); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || version() != 3 {
		t.Errorf("после отката: err=%v, версия %d, ожидалась 3", err, version())
	}
}
