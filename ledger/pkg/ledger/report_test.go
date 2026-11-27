package ledger

// Тесты отчёта и кеширования. Redis подменяется miniredis — Redis в памяти,
// поэтому тесты не требуют запущенного сервера и могут «перематывать» TTL.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"ledger/internal/cache"
)

// withCache подключает к текущему хранилищу кеш на miniredis.
func withCache(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	t.Cleanup(useStore(getStore(), cache.New(rdb)))
	return mr
}

func seedReport(t *testing.T) {
	t.Helper()
	for _, tx := range []Transaction{
		{Amount: 450, Category: "еда", Date: date("2025-09-10")},
		{Amount: 550.5, Category: "еда", Date: date("2025-09-20")},
		{Amount: 300, Category: "транспорт", Date: date("2025-09-15")},
		{Amount: 999, Category: "еда", Date: date("2025-08-31")},  // вне периода
		{Amount: 777, Category: "кино", Date: date("2025-10-01")}, // вне периода
	} {
		if err := AddTransaction(tx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGetReportSummary(t *testing.T) {
	isolate(t)
	seedReport(t)

	got, err := GetReportSummary(context.Background(), date("2025-09-01"), date("2025-09-30"))
	if err != nil {
		t.Fatal(err)
	}
	want := ReportSummary{
		From: "2025-09-01", To: "2025-09-30", Total: 1300.5,
		Categories: []CategorySummary{
			{Category: "еда", Total: 1000.5, Count: 2},
			{Category: "транспорт", Total: 300, Count: 1},
		},
	}
	if got.From != want.From || got.To != want.To || got.Total != want.Total || got.FromCache ||
		len(got.Categories) != 2 || got.Categories[0] != want.Categories[0] || got.Categories[1] != want.Categories[1] {
		t.Errorf("получено %+v\nожидалось %+v", got, want)
	}

	t.Run("bounds_inclusive", func(t *testing.T) {
		r, err := GetReportSummary(context.Background(), date("2025-09-10"), date("2025-09-10"))
		if err != nil || r.Total != 450 {
			t.Errorf("однодневный отчёт: %+v, %v", r, err)
		}
	})

	t.Run("empty_period", func(t *testing.T) {
		r, err := GetReportSummary(context.Background(), date("2020-01-01"), date("2020-12-31"))
		if err != nil || r.Total != 0 || r.Categories == nil || len(r.Categories) != 0 {
			t.Errorf("пустой отчёт: %+v, %v (Categories должен быть пустым срезом, не nil)", r, err)
		}
	})

	t.Run("invalid_period", func(t *testing.T) {
		_, err := GetReportSummary(context.Background(), date("2025-09-30"), date("2025-09-01"))
		if !errors.Is(err, ErrInvalidPeriod) {
			t.Errorf("ожидалась ErrInvalidPeriod, получено %v", err)
		}
	})
}

func TestReportCache(t *testing.T) {
	isolate(t)
	mr := withCache(t)
	seedReport(t)
	ctx := context.Background()
	from, to := date("2025-09-01"), date("2025-09-30")
	key := "report:summary:2025-09-01:2025-09-30"

	first, err := GetReportSummary(ctx, from, to)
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
		if ttl := mr.TTL(key); ttl <= 0 || ttl > ReportCacheTTL {
			t.Errorf("TTL ключа %v, ожидалось (0, %v]", ttl, ReportCacheTTL)
		}
	})

	t.Run("hit", func(t *testing.T) {
		second, err := GetReportSummary(ctx, from, to)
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

	// Пока ключ жив, отчёт не пересчитывается: новая транзакция в нём не видна.
	t.Run("stale_within_ttl", func(t *testing.T) {
		_ = AddTransaction(Transaction{Amount: 100, Category: "еда", Date: date("2025-09-25")})
		r, _ := GetReportSummary(ctx, from, to)
		if !r.FromCache || r.Total != first.Total {
			t.Errorf("в пределах TTL ожидался кешированный отчёт %v, получено %+v", first.Total, r)
		}
	})

	t.Run("expires_after_ttl", func(t *testing.T) {
		mr.FastForward(ReportCacheTTL + time.Second)
		r, _ := GetReportSummary(ctx, from, to)
		if r.FromCache || r.Total != first.Total+100 {
			t.Errorf("после TTL ожидался пересчёт с итогом %v, получено %+v", first.Total+100, r)
		}
	})

	t.Run("redis_down_falls_back_to_db", func(t *testing.T) {
		mr.Close()
		r, err := GetReportSummary(ctx, from, to)
		if err != nil || r.FromCache || r.Total != first.Total+100 {
			t.Errorf("без Redis отчёт должен считаться в БД: %+v, %v", r, err)
		}
	})
}

func TestBudgetsCache(t *testing.T) {
	isolate(t)
	mr := withCache(t)

	mustSetBudget(t, Budget{Category: "еда", Limit: 5000})
	if got := listBudgets(t); len(got) != 1 {
		t.Fatalf("бюджеты %+v", got)
	}
	if !mr.Exists(budgetsCacheKey) {
		t.Fatal("ListBudgets должна записать budgets:all")
	}

	// SetBudget сбрасывает кеш, поэтому новый бюджет виден сразу.
	mustSetBudget(t, Budget{Category: "транспорт", Limit: 2000})
	if mr.Exists(budgetsCacheKey) {
		t.Error("SetBudget должна удалить budgets:all")
	}
	if got := listBudgets(t); len(got) != 2 {
		t.Errorf("после SetBudget ожидалось 2 бюджета, получено %+v", got)
	}

	// Повреждённое значение в кеше не ломает чтение.
	mr.Set(budgetsCacheKey, "{not json")
	if got := listBudgets(t); len(got) != 2 {
		t.Errorf("при битом кеше ожидалось чтение из хранилища, получено %+v", got)
	}

	// Reset очищает и кеш.
	_, _ = GetReportSummary(context.Background(), date("2025-01-01"), date("2025-01-31"))
	Reset()
	if keys := mr.Keys(); len(keys) != 0 {
		t.Errorf("после Reset в Redis остались ключи %v", keys)
	}
}

func TestReportCacheKey(t *testing.T) {
	t.Parallel()
	got := ReportCacheKey(time.Date(2025, 9, 1, 15, 0, 0, 0, time.UTC), date("2025-09-30"))
	if got != "report:summary:2025-09-01:2025-09-30" {
		t.Errorf("ключ %q", got)
	}
}
