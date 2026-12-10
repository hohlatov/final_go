package service

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"ledger/internal/domain"
)

// checkBudget — бизнес-правило: потраченное вместе с новой суммой
// не должно превышать лимит.
func checkBudget(b domain.Budget, spent, amount float64) error {
	if exceedsLimit(spent+amount, b.Limit) {
		return fmt.Errorf("%w: категория %q, лимит %.2f, уже потрачено %.2f, транзакция %.2f (доступно %.2f)",
			domain.ErrBudgetExceeded, b.Category, b.Limit, spent, amount, b.Limit-spent)
	}
	return nil
}

// exceedsLimit сравнивает суммы с точностью до копеек. Так погрешность float64
// не помешает уложиться ровно в лимит (например, 0.1 + 0.2 при лимите 0.3).
func exceedsLimit(total, limit float64) bool {
	return math.Round(total*100) > math.Round(limit*100)
}

func normalizeBudget(b domain.Budget) domain.Budget {
	b.Category = normalizeCategory(b.Category)
	b.Limit = roundCents(b.Limit)
	return b
}

func normalizeTransaction(tx domain.Transaction) domain.Transaction {
	tx.Category = normalizeCategory(tx.Category)
	tx.Date = toDate(tx.Date)
	tx.Amount = roundCents(tx.Amount)
	return tx
}

// normalizeCategory приводит категорию к виду, в котором она хранится:
// без пробелов по краям и в нижнем регистре. Поэтому «Еда», «еда» и « ЕДА »
// — одна категория.
func normalizeCategory(category string) string {
	return strings.ToLower(strings.TrimSpace(category))
}

// toDate отбрасывает время суток: дата транзакции хранится с точностью до дня.
func toDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// roundCents округляет до копеек, как NUMERIC(14,2).
func roundCents(x float64) float64 { return math.Round(x*100) / 100 }

// applyBudgets добавляет в отчёт процент выполнения бюджета.
//
// Для каждой категории с бюджетом заполняются Limit и BudgetUsedPercent;
// категория с бюджетом, но без расходов за период, тоже попадает в отчёт
// (Total == 0, 0 %). Итоги: BudgetLimit — сумма лимитов, BudgetSpent —
// расходы за период в категориях с бюджетом, BudgetUsedPercent — их отношение.
// Категории остаются отсортированными по алфавиту.
func applyBudgets(r domain.ReportSummary, budgets []domain.Budget) domain.ReportSummary {
	idx := make(map[string]int, len(r.Categories))
	for i, c := range r.Categories {
		idx[c.Category] = i
	}
	for _, b := range budgets {
		i, ok := idx[b.Category]
		if !ok {
			r.Categories = append(r.Categories, domain.CategorySummary{Category: b.Category})
			i = len(r.Categories) - 1
			idx[b.Category] = i
		}
		c := &r.Categories[i]
		c.Limit = b.Limit
		c.BudgetUsedPercent = percent(c.Total, b.Limit)
		r.BudgetLimit += b.Limit
		r.BudgetSpent += c.Total
	}
	sort.Slice(r.Categories, func(i, j int) bool { return r.Categories[i].Category < r.Categories[j].Category })
	r.BudgetLimit = roundCents(r.BudgetLimit)
	r.BudgetSpent = roundCents(r.BudgetSpent)
	r.BudgetUsedPercent = percent(r.BudgetSpent, r.BudgetLimit)
	return r
}

// percent — part / whole * 100 с точностью до сотых; 0, если whole ≤ 0.
func percent(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return math.Round(part/whole*100*100) / 100
}

// inPeriod — дата d попадает в [from, to]; нулевая граница не ограничивает.
func inPeriod(d, from, to time.Time) bool {
	d = toDate(d)
	if !from.IsZero() && d.Before(toDate(from)) {
		return false
	}
	if !to.IsZero() && d.After(toDate(to)) {
		return false
	}
	return true
}
