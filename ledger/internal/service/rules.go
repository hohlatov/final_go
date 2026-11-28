package service

import (
	"fmt"
	"math"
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
