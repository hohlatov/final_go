package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"ledger/internal/domain"
)

func TestApplyBudgets(t *testing.T) {
	tests := []struct {
		name    string
		report  domain.ReportSummary
		budgets []domain.Budget
		want    domain.ReportSummary
	}{
		{
			name:   "без бюджетов отчёт не меняется",
			report: domain.ReportSummary{Total: 100, Categories: []domain.CategorySummary{{Category: "еда", Total: 100, Count: 1}}},
			want:   domain.ReportSummary{Total: 100, Categories: []domain.CategorySummary{{Category: "еда", Total: 100, Count: 1}}},
		},
		{
			name:    "процент по категории и общий",
			report:  domain.ReportSummary{Total: 300, Categories: []domain.CategorySummary{{Category: "еда", Total: 250, Count: 2}, {Category: "такси", Total: 50, Count: 1}}},
			budgets: []domain.Budget{{Category: "еда", Limit: 1000}},
			want: domain.ReportSummary{Total: 300, BudgetLimit: 1000, BudgetSpent: 250, BudgetUsedPercent: 25,
				Categories: []domain.CategorySummary{
					{Category: "еда", Total: 250, Count: 2, Limit: 1000, BudgetUsedPercent: 25},
					{Category: "такси", Total: 50, Count: 1},
				}},
		},
		{
			name:    "бюджет без расходов добавляется с нулём, порядок по алфавиту",
			report:  domain.ReportSummary{Total: 10, Categories: []domain.CategorySummary{{Category: "такси", Total: 10, Count: 1}}},
			budgets: []domain.Budget{{Category: "аптека", Limit: 300}},
			want: domain.ReportSummary{Total: 10, BudgetLimit: 300,
				Categories: []domain.CategorySummary{
					{Category: "аптека", Limit: 300},
					{Category: "такси", Total: 10, Count: 1},
				}},
		},
		{
			name:    "перерасход — больше 100 %, округление до сотых",
			report:  domain.ReportSummary{Total: 1000, Categories: []domain.CategorySummary{{Category: "кафе", Total: 1000, Count: 4}}},
			budgets: []domain.Budget{{Category: "кафе", Limit: 300}},
			want: domain.ReportSummary{Total: 1000, BudgetLimit: 300, BudgetSpent: 1000, BudgetUsedPercent: 333.33,
				Categories: []domain.CategorySummary{{Category: "кафе", Total: 1000, Count: 4, Limit: 300, BudgetUsedPercent: 333.33}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := applyBudgets(tt.report, tt.budgets)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("\nполучено  %+v\nожидалось %+v", got, tt.want)
			}
		})
	}
}

func TestListTransactionsInPeriod(t *testing.T) {
	ts := setup(t)
	for _, d := range []string{"2025-08-31", "2025-09-01", "2025-09-15", "2025-09-30", "2025-10-01"} {
		if err := ts.add(domain.Transaction{Amount: 1, Category: "еда", Date: date(d)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	tests := []struct {
		name     string
		from, to string
		want     int
	}{
		{"весь период", "", "", 5},
		{"сентябрь включительно", "2025-09-01", "2025-09-30", 3},
		{"только начало", "2025-09-15", "", 3},
		{"только конец", "", "2025-08-31", 1},
		{"пустой период", "2026-01-01", "2026-01-31", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from, to := date0(tt.from), date0(tt.to)
			got, err := ts.svc.ListTransactionsInPeriod(ctx, from, to)
			if err != nil || len(got) != tt.want || got == nil {
				t.Errorf("получено %d транзакций (%v), ожидалось %d", len(got), err, tt.want)
			}
		})
	}
	if _, err := ts.svc.ListTransactionsInPeriod(ctx, date("2025-10-01"), date("2025-09-01")); !errors.Is(err, domain.ErrInvalidPeriod) {
		t.Errorf("ожидалась ErrInvalidPeriod, получено %v", err)
	}
}

func TestImportInvalidatesReportsOnce(t *testing.T) {
	ts, mr := setupWithCache(t)
	ctx := context.Background()
	from, to := date("2025-09-01"), date("2025-09-30")
	if _, err := ts.svc.GetReportSummary(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	if len(mr.Keys()) == 0 {
		t.Fatal("отчёт не попал в кеш")
	}
	txs := []domain.Transaction{
		{Amount: 10, Category: "еда", Date: date("2025-09-02")},
		{Amount: 20, Category: "еда", Date: date("2025-09-03")},
	}
	if _, err := ts.svc.ImportTransactions(ctx, txs, 2); err != nil {
		t.Fatal(err)
	}
	for _, k := range mr.Keys() {
		if len(k) > 15 && k[:15] == "report:summary:" {
			t.Errorf("после импорта остался ключ %s", k)
		}
	}
	r, _ := ts.svc.GetReportSummary(ctx, from, to)
	if r.FromCache || r.Total != 30 {
		t.Errorf("ожидался пересчёт с итогом 30, получено %+v", r)
	}
}

// date0 — date, но пустая строка даёт нулевую дату («без ограничения»).
func date0(s string) (d time.Time) {
	if s == "" {
		return d
	}
	return date(s)
}
