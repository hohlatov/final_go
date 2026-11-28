package rediscache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"ledger/internal/cache"
	"ledger/internal/domain"
	"ledger/internal/repository/memory"
)

func newCache(t *testing.T) (*cache.Cache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return cache.New(rdb), mr
}

var (
	from = time.Date(2025, 9, 1, 15, 0, 0, 0, time.UTC)
	to   = time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC)
)

func TestReportKey(t *testing.T) {
	t.Parallel()
	if got := ReportKey(from, to); got != "report:summary:2025-09-01:2025-09-30" {
		t.Errorf("ключ %q", got)
	}
}

func TestReportCache(t *testing.T) {
	t.Parallel()
	c, mr := newCache(t)
	rc := NewReportCache(c, DefaultTTL)
	ctx := context.Background()

	if _, ok, err := rc.GetReport(ctx, from, to); ok || err != nil {
		t.Fatalf("пустой кеш: ok=%v err=%v", ok, err)
	}
	report := domain.ReportSummary{From: "2025-09-01", To: "2025-09-30", Total: 10,
		Categories: []domain.CategorySummary{{Category: "еда", Total: 10, Count: 1}}, FromCache: true}
	if err := rc.SetReport(ctx, from, to, report); err != nil {
		t.Fatal(err)
	}
	key := ReportKey(from, to)
	if ttl := mr.TTL(key); ttl <= 0 || ttl > DefaultTTL {
		t.Errorf("TTL %v", ttl)
	}
	got, ok, err := rc.GetReport(ctx, from, to)
	if !ok || err != nil || got.Total != 10 || len(got.Categories) != 1 || got.FromCache {
		t.Errorf("из кеша %+v ok=%v err=%v (FromCache не сохраняется)", got, ok, err)
	}

	mr.Set(key, "{broken")
	if _, ok, err := rc.GetReport(ctx, from, to); ok || err == nil {
		t.Errorf("повреждённое значение: ok=%v err=%v", ok, err)
	}
}

func TestBudgetRepositoryDecorator(t *testing.T) {
	t.Parallel()
	c, mr := newCache(t)
	inner := memory.NewBudgetRepository()
	repo := NewBudgetRepository(inner, c, DefaultTTL)
	ctx := context.Background()

	_ = repo.Upsert(ctx, domain.Budget{Category: "еда", Limit: 5000})
	if list, _ := repo.List(ctx); len(list) != 1 || !mr.Exists(BudgetsKey) {
		t.Fatalf("List должен записать %s: %+v", BudgetsKey, list)
	}

	// Пока ключ жив, List берёт данные из кеша, а не из inner.
	_ = inner.Upsert(ctx, domain.Budget{Category: "мимо кеша", Limit: 1})
	if list, _ := repo.List(ctx); len(list) != 1 {
		t.Errorf("ожидался кешированный список, получено %+v", list)
	}

	// Upsert через декоратор сбрасывает кеш.
	_ = repo.Upsert(ctx, domain.Budget{Category: "транспорт", Limit: 2000})
	if mr.Exists(BudgetsKey) {
		t.Error("Upsert должен удалить budgets:all")
	}
	if list, _ := repo.List(ctx); len(list) != 3 {
		t.Errorf("после сброса ожидалось 3 бюджета, получено %+v", list)
	}
	if b, ok, _ := repo.GetByCategory(ctx, "еда"); !ok || b.Limit != 5000 {
		t.Errorf("GetByCategory идёт в inner: %+v %v", b, ok)
	}

	// Без Redis декоратор работает как inner.
	mr.Close()
	if list, err := repo.List(ctx); err != nil || len(list) != 3 {
		t.Errorf("без Redis: %+v, %v", list, err)
	}
	if err := repo.Upsert(ctx, domain.Budget{Category: "кино", Limit: 1}); err != nil {
		t.Errorf("без Redis Upsert должен работать: %v", err)
	}
}
