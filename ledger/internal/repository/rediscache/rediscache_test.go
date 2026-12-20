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
	versions := memory.NewVersions()
	rc := NewReportCache(c, versions, DefaultTTL)
	ctx := domain.WithUser(context.Background(), 7)

	_, version, ok, err := rc.GetReport(ctx, from, to)
	if ok || err != nil {
		t.Fatalf("пустой кеш: ok=%v err=%v", ok, err)
	}
	report := domain.ReportSummary{From: "2025-09-01", To: "2025-09-30", Total: 10,
		Categories: []domain.CategorySummary{{Category: "еда", Total: 10, Count: 1}}, FromCache: true}
	if err := rc.SetReport(ctx, version, from, to, report); err != nil {
		t.Fatal(err)
	}
	key := "user:7:v0:" + ReportKey(from, to)
	if ttl := mr.TTL(key); ttl <= 0 || ttl > DefaultTTL {
		t.Errorf("ключ %s, TTL %v", key, ttl)
	}
	got, _, ok, err := rc.GetReport(ctx, from, to)
	if !ok || err != nil || got.Total != 10 || len(got.Categories) != 1 || got.FromCache {
		t.Errorf("из кеша %+v ok=%v err=%v (FromCache не сохраняется)", got, ok, err)
	}

	mr.Set(key, "{broken")
	if _, _, ok, err := rc.GetReport(ctx, from, to); ok || err == nil {
		t.Errorf("повреждённое значение: ok=%v err=%v", ok, err)
	}
}

// Отчёт, посчитанный до записи и сохранённый после неё, никто не прочитает:
// запись увеличила версию данных.
func TestStaleReportIsNotServed(t *testing.T) {
	t.Parallel()
	c, _ := newCache(t)
	versions := memory.NewVersions()
	expenses := memory.NewExpenseRepository(versions)
	rc := NewReportCache(c, versions, DefaultTTL)
	ctx := domain.WithUser(context.Background(), 7)

	_, before, _, _ := rc.GetReport(ctx, from, to) // промах, начинается расчёт
	if _, err := expenses.Add(ctx, domain.Transaction{Amount: 1, Category: "еда", Date: from}); err != nil {
		t.Fatal(err)
	}
	if err := rc.SetReport(ctx, before, from, to, domain.ReportSummary{Total: 0}); err != nil {
		t.Fatal(err)
	}
	if _, after, ok, err := rc.GetReport(ctx, from, to); ok || err != nil || after == before {
		t.Errorf("устаревший отчёт отдан из кеша: ok=%v err=%v, версии %d и %d", ok, err, before, after)
	}

	// Версии пользователей независимы.
	other := domain.WithUser(context.Background(), 8)
	if _, v, _, _ := rc.GetReport(other, from, to); v != 0 {
		t.Errorf("версия другого пользователя %d, ожидалась 0", v)
	}
}

func TestBudgetRepositoryDecorator(t *testing.T) {
	t.Parallel()
	c, mr := newCache(t)
	versions := memory.NewVersions()
	inner := memory.NewBudgetRepository(versions)
	silent := memory.NewBudgetRepository() // меняет данные без версии
	repo := NewBudgetRepository(inner, c, versions, DefaultTTL)
	ctx := context.Background()

	_ = repo.Upsert(ctx, domain.Budget{Category: "еда", Limit: 5000})
	if list, _ := repo.List(ctx); len(list) != 1 || !mr.Exists("v1:"+BudgetsKey) {
		t.Fatalf("List должен записать v1:%s: %+v, ключи %v", BudgetsKey, list, mr.Keys())
	}

	// Пока версия не изменилась, List берёт данные из кеша, а не из next.
	repo.next = silent
	if list, _ := repo.List(ctx); len(list) != 1 {
		t.Errorf("ожидался кешированный список, получено %+v", list)
	}
	repo.next = inner

	// Запись увеличивает версию: прежний ключ остаётся, но не читается.
	_ = repo.Upsert(ctx, domain.Budget{Category: "транспорт", Limit: 2000})
	if list, _ := repo.List(ctx); len(list) != 2 || !mr.Exists("v2:"+BudgetsKey) {
		t.Errorf("после записи ожидалось 2 бюджета под v2, получено %+v", list)
	}
	if b, ok, _ := repo.GetByCategory(ctx, "еда"); !ok || b.Limit != 5000 {
		t.Errorf("GetByCategory идёт в next: %+v %v", b, ok)
	}

	// Без Redis декоратор работает как next.
	mr.Close()
	if list, err := repo.List(ctx); err != nil || len(list) != 2 {
		t.Errorf("без Redis: %+v, %v", list, err)
	}
	if err := repo.Upsert(ctx, domain.Budget{Category: "кино", Limit: 1}); err != nil {
		t.Errorf("без Redis Upsert должен работать: %v", err)
	}
}
