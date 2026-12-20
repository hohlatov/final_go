package service

// Тесты отчёта и кеширования. Redis подменяется miniredis — Redis в памяти,
// поэтому тесты не требуют запущенного сервера и могут «перематывать» TTL.
// Сервис собирается с адаптерами из repository/rediscache, как в internal/app.

import (
	"context"
	"errors"
	"testing"
	"time"

	"ledger/internal/domain"
	"ledger/internal/repository/rediscache"
)

func seedReport(t *testing.T, ts *testService) {
	t.Helper()
	for _, tx := range []domain.Transaction{
		{Amount: 450, Category: "еда", Date: date("2025-09-10")},
		{Amount: 550.5, Category: "еда", Date: date("2025-09-20")},
		{Amount: 300, Category: "транспорт", Date: date("2025-09-15")},
		{Amount: 999, Category: "еда", Date: date("2025-08-31")},  // вне периода
		{Amount: 777, Category: "кино", Date: date("2025-10-01")}, // вне периода
	} {
		if err := ts.add(tx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGetReportSummary(t *testing.T) {
	ts := setup(t)
	seedReport(t, ts)

	got, err := ts.svc.GetReportSummary(ts.ctx, date("2025-09-01"), date("2025-09-30"))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.ReportSummary{
		From: "2025-09-01", To: "2025-09-30", Total: 1300.5,
		Categories: []domain.CategorySummary{
			{Category: "еда", Total: 1000.5, Count: 2},
			{Category: "транспорт", Total: 300, Count: 1},
		},
	}
	if got.From != want.From || got.To != want.To || got.Total != want.Total || got.FromCache ||
		len(got.Categories) != 2 || got.Categories[0] != want.Categories[0] || got.Categories[1] != want.Categories[1] {
		t.Errorf("получено %+v\nожидалось %+v", got, want)
	}

	t.Run("bounds_inclusive", func(t *testing.T) {
		r, err := ts.svc.GetReportSummary(ts.ctx, date("2025-09-10"), date("2025-09-10"))
		if err != nil || r.Total != 450 {
			t.Errorf("однодневный отчёт: %+v, %v", r, err)
		}
	})

	t.Run("empty_period", func(t *testing.T) {
		r, err := ts.svc.GetReportSummary(ts.ctx, date("2020-01-01"), date("2020-12-31"))
		if err != nil || r.Total != 0 || r.Categories == nil || len(r.Categories) != 0 {
			t.Errorf("пустой отчёт: %+v, %v (Categories должен быть пустым срезом, не nil)", r, err)
		}
	})

	t.Run("invalid_period", func(t *testing.T) {
		_, err := ts.svc.GetReportSummary(ts.ctx, date("2025-09-30"), date("2025-09-01"))
		if !errors.Is(err, domain.ErrInvalidPeriod) {
			t.Errorf("ожидалась domain.ErrInvalidPeriod, получено %v", err)
		}
	})
}

func TestReportCache(t *testing.T) {
	ts, mr := setupWithCache(t)
	seedReport(t, ts)
	ctx := context.Background()
	from, to := date("2025-09-01"), date("2025-09-30")
	const name = "report:summary:2025-09-01:2025-09-30"
	key := ts.key(t, ctx, name)

	first, err := ts.svc.GetReportSummary(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("miss_then_set", func(t *testing.T) {
		if first.FromCache {
			t.Error("первый запрос должен быть cache miss")
		}
		if !mr.Exists(key) {
			t.Fatalf("ключ %s не записан в Redis; ключи: %v", key, mr.Keys())
		}
		if ttl := mr.TTL(key); ttl <= 0 || ttl > rediscache.DefaultTTL {
			t.Errorf("TTL ключа %v, ожидалось (0, %v]", ttl, rediscache.DefaultTTL)
		}
	})

	t.Run("hit", func(t *testing.T) {
		second, err := ts.svc.GetReportSummary(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if !second.FromCache {
			t.Error("второй запрос должен быть cache hit")
		}
		second.FromCache = false
		if second.Total != first.Total || len(second.Categories) != len(first.Categories) {
			t.Errorf("из кеша %+v, из БД %+v", second, first)
		}
	})

	// Новая транзакция меняет версию данных: отчёт пересчитывается сразу, не дожидаясь TTL.
	t.Run("invalidated_by_new_transaction", func(t *testing.T) {
		_ = ts.add(domain.Transaction{Amount: 100, Category: "еда", Date: date("2025-09-25")})
		if next := ts.key(t, ctx, name); next == key || mr.Exists(next) {
			t.Fatalf("после AddTransaction ожидался новый ещё пустой ключ, получен %s", next)
		}
		r, _ := ts.svc.GetReportSummary(ctx, from, to)
		if r.FromCache || r.Total != first.Total+100 {
			t.Errorf("ожидался пересчёт с итогом %v, получено %+v", first.Total+100, r)
		}
		if again, _ := ts.svc.GetReportSummary(ctx, from, to); !again.FromCache {
			t.Error("следующий запрос снова должен быть cache hit")
		}
	})

	// SetBudget тоже меняет версию: в них процент выполнения бюджета.
	t.Run("invalidated_by_budget", func(t *testing.T) {
		ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 10000})
		if next := ts.key(t, ctx, name); mr.Exists(next) {
			t.Fatalf("после SetBudget под новой версией не должно быть отчёта: %s", next)
		}
		r, _ := ts.svc.GetReportSummary(ctx, from, to)
		if r.FromCache || r.BudgetLimit != 10000 {
			t.Errorf("ожидался пересчёт с лимитом 10000, получено %+v", r)
		}
	})

	t.Run("expires_after_ttl", func(t *testing.T) {
		mr.FastForward(rediscache.DefaultTTL + time.Second)
		r, _ := ts.svc.GetReportSummary(ctx, from, to)
		if r.FromCache || r.Total != first.Total+100 {
			t.Errorf("после TTL ожидался пересчёт с итогом %v, получено %+v", first.Total+100, r)
		}
	})

	t.Run("redis_down_falls_back_to_db", func(t *testing.T) {
		mr.Close()
		r, err := ts.svc.GetReportSummary(ctx, from, to)
		if err != nil || r.FromCache || r.Total != first.Total+100 {
			t.Errorf("без Redis отчёт должен считаться в БД: %+v, %v", r, err)
		}
	})
}

func TestBudgetsCache(t *testing.T) {
	ts, mr := setupWithCache(t)

	ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 5000})
	if got := ts.listBudgets(t); len(got) != 1 {
		t.Fatalf("бюджеты %+v", got)
	}
	before := ts.key(t, ts.ctx, rediscache.BudgetsKey)
	if !mr.Exists(before) {
		t.Fatalf("ListBudgets должна записать %s", before)
	}

	// SetBudget меняет версию данных, поэтому новый бюджет виден сразу.
	ts.mustSetBudget(t, domain.Budget{Category: "транспорт", Limit: 2000})
	if next := ts.key(t, ts.ctx, rediscache.BudgetsKey); next == before || mr.Exists(next) {
		t.Errorf("после SetBudget ожидался новый ещё пустой ключ, получен %s", next)
	}
	if got := ts.listBudgets(t); len(got) != 2 {
		t.Errorf("после SetBudget ожидалось 2 бюджета, получено %+v", got)
	}

	// Повреждённое значение в кеше не ломает чтение.
	mr.Set(ts.key(t, ts.ctx, rediscache.BudgetsKey), "{not json")
	if got := ts.listBudgets(t); len(got) != 2 {
		t.Errorf("при битом кеше ожидалось чтение из хранилища, получено %+v", got)
	}

}
