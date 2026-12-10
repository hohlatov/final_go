package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"ledger/internal/domain"
)

var day = time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC)

func TestBudgetRepository(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := NewBudgetRepository()
	_ = r.Upsert(ctx, domain.Budget{Category: "транспорт", Limit: 1})
	_ = r.Upsert(ctx, domain.Budget{Category: "еда", Limit: 1})
	_ = r.Upsert(ctx, domain.Budget{Category: "еда", Limit: 2})

	if b, ok, _ := r.GetByCategory(ctx, "еда"); !ok || b.Limit != 2 {
		t.Errorf("Upsert должен обновить лимит: %+v", b)
	}
	if _, ok, _ := r.GetByCategory(ctx, "нет"); ok {
		t.Error("несуществующий бюджет")
	}
	if list, _ := r.List(ctx); len(list) != 2 || list[0].Category != "еда" {
		t.Errorf("List по категории: %+v", list)
	}
}

func TestExpenseRepository(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := NewExpenseRepository()
	for _, tx := range []domain.Transaction{
		{Amount: 0.1, Category: "еда", Date: day},
		{Amount: 0.2, Category: "еда", Date: day},
		{Amount: 5, Category: "кино", Date: day.AddDate(0, 0, 1)},
	} {
		if _, err := r.Add(ctx, tx); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := r.List(ctx)
	if len(list) != 3 || list[0].ID != 3 || list[1].ID != 2 || list[2].ID != 1 {
		t.Errorf("порядок date DESC, id DESC: %+v", list)
	}
	list[0].Amount = 999
	if again, _ := r.List(ctx); again[0].Amount != 5 {
		t.Error("List должен возвращать копию")
	}
	if sum, _ := r.SumByCategory(ctx, "еда"); sum != 0.3 {
		t.Errorf("сумма %v, ожидалось 0.3 (округление до копеек)", sum)
	}
	if cats, _ := r.CategoriesInPeriod(ctx, day, day.AddDate(0, 0, 1)); len(cats) != 2 || cats[0] != "еда" || cats[1] != "кино" {
		t.Errorf("CategoriesInPeriod: %v", cats)
	}
	if cats, _ := r.CategoriesInPeriod(ctx, day, day); len(cats) != 1 {
		t.Errorf("CategoriesInPeriod за один день: %v", cats)
	}
	s, _ := r.SumByCategoryInPeriod(ctx, "еда", day, day)
	if s != (domain.CategorySummary{Category: "еда", Total: 0.3, Count: 2}) {
		t.Errorf("SumByCategoryInPeriod: %+v", s)
	}
	if s, _ := r.SumByCategoryInPeriod(ctx, "кино", day, day); s.Count != 0 || s.Total != 0 {
		t.Errorf("кино вне периода: %+v", s)
	}
}

// Отменённый контекст останавливает и хранилище в памяти, как запросы к БД.
func TestCanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b, e := NewBudgetRepository(), NewExpenseRepository()

	_, err1 := e.Add(ctx, domain.Transaction{Amount: 1, Category: "еда", Date: day})
	_, err2 := e.List(ctx)
	_, err3 := e.SumByCategory(ctx, "еда")
	_, err4 := e.CategoriesInPeriod(ctx, day, day)
	_, err5 := e.SumByCategoryInPeriod(ctx, "еда", day, day)
	err6 := b.Upsert(ctx, domain.Budget{Category: "еда", Limit: 1})
	_, _, err7 := b.GetByCategory(ctx, "еда")
	_, err8 := b.List(ctx)
	for i, err := range []error{err1, err2, err3, err4, err5, err6, err7, err8} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("вызов %d: ожидалась context.Canceled, получено %v", i+1, err)
		}
	}
}

func TestTxManager(t *testing.T) {
	t.Parallel()
	called := false
	err := NewTxManager().WithinTx(context.Background(), func(context.Context) error { called = true; return nil })
	if err != nil || !called {
		t.Errorf("WithinTx: called=%v err=%v", called, err)
	}
}

func TestUserScoping(t *testing.T) {
	alice := domain.WithUser(context.Background(), 1)
	bob := domain.WithUser(context.Background(), 2)
	budgets, expenses := NewBudgetRepository(), NewExpenseRepository()

	_ = budgets.Upsert(alice, domain.Budget{Category: "еда", Limit: 100})
	_ = budgets.Upsert(bob, domain.Budget{Category: "еда", Limit: 999})
	if b, ok, _ := budgets.GetByCategory(alice, "еда"); !ok || b.Limit != 100 {
		t.Errorf("бюджет Алисы: %+v %v", b, ok)
	}
	if list, _ := budgets.List(bob); len(list) != 1 || list[0].Limit != 999 {
		t.Errorf("бюджеты Боба: %+v", list)
	}

	d := time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)
	_, _ = expenses.Add(alice, domain.Transaction{Amount: 10, Category: "еда", Date: d})
	tx, _ := expenses.Add(bob, domain.Transaction{Amount: 7, Category: "еда", Date: d})
	if tx.ID != 2 {
		t.Errorf("ID общий для всех пользователей, как SERIAL: получено %d", tx.ID)
	}
	if sum, _ := expenses.SumByCategory(alice, "еда"); sum != 10 {
		t.Errorf("сумма Алисы %v", sum)
	}
	if s, _ := expenses.SumByCategoryInPeriod(bob, "еда", d, d); s.Total != 7 || s.Count != 1 {
		t.Errorf("отчёт Боба %+v", s)
	}
	if list, _ := expenses.List(context.Background()); len(list) != 0 {
		t.Errorf("у пользователя 0 нет транзакций, получено %d", len(list))
	}
}
