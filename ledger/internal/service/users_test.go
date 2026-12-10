package service

import (
	"context"
	"errors"
	"testing"

	"ledger/internal/domain"
)

// Данные пользователей изолированы: транзакции, бюджеты, проверка лимита,
// отчёт и кеш отчётов у каждого свои.
func TestUsersAreIsolated(t *testing.T) {
	ts, mr := setupWithCache(t)
	alice := domain.WithUser(context.Background(), 1)
	bob := domain.WithUser(context.Background(), 2)
	from, to := date("2025-09-01"), date("2025-09-30")

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := ts.svc.SetBudget(alice, domain.Budget{Category: "еда", Limit: 100})
	must(err)
	_, err = ts.svc.AddTransaction(alice, domain.Transaction{Amount: 90, Category: "еда", Date: date("2025-09-10")})
	must(err)

	// У Боба нет бюджета «еда»: лимит Алисы на него не действует.
	_, err = ts.svc.AddTransaction(bob, domain.Transaction{Amount: 500, Category: "еда", Date: date("2025-09-11")})
	must(err)
	// А у Алисы 90 + 20 > 100 — отказ, хотя Боб потратил больше.
	_, err = ts.svc.AddTransaction(alice, domain.Transaction{Amount: 20, Category: "еда", Date: date("2025-09-12")})
	if !errors.Is(err, domain.ErrBudgetExceeded) {
		t.Fatalf("ожидался ErrBudgetExceeded для Алисы, получено %v", err)
	}

	for _, c := range []struct {
		name         string
		ctx          context.Context
		txs, budgets int
		total, limit float64
	}{
		{"alice", alice, 1, 1, 90, 100},
		{"bob", bob, 1, 0, 500, 0},
		{"без пользователя", context.Background(), 0, 0, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			txs, _ := ts.svc.ListTransactions(c.ctx)
			budgets, _ := ts.svc.ListBudgets(c.ctx)
			r, err := ts.svc.GetReportSummary(c.ctx, from, to)
			must(err)
			if len(txs) != c.txs || len(budgets) != c.budgets || r.Total != c.total || r.BudgetLimit != c.limit {
				t.Errorf("транзакций %d, бюджетов %d, отчёт %+v", len(txs), len(budgets), r)
			}
		})
	}

	// Ключи кеша разведены по пользователям.
	for _, key := range []string{"user:1:report:summary:2025-09-01:2025-09-30", "user:2:report:summary:2025-09-01:2025-09-30",
		"report:summary:2025-09-01:2025-09-30", "user:1:budgets:all", "user:2:budgets:all", "budgets:all"} {
		if !mr.Exists(key) {
			t.Errorf("нет ключа %s; ключи: %v", key, mr.Keys())
		}
	}
	// Новая транзакция Боба сбрасывает только его отчёты.
	_, err = ts.svc.AddTransaction(bob, domain.Transaction{Amount: 1, Category: "такси", Date: date("2025-09-12")})
	must(err)
	if mr.Exists("user:2:report:summary:2025-09-01:2025-09-30") || !mr.Exists("user:1:report:summary:2025-09-01:2025-09-30") {
		t.Errorf("сброс кеша задел чужие отчёты: %v", mr.Keys())
	}
}
