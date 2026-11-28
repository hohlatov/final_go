package memory

import (
	"context"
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
	s, _ := r.SummaryByCategory(ctx, day, day)
	if len(s) != 1 || s[0] != (domain.CategorySummary{Category: "еда", Total: 0.3, Count: 2}) {
		t.Errorf("SummaryByCategory: %+v", s)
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
