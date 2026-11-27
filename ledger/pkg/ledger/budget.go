package ledger

import (
	"fmt"
	"strings"
)

// Budget — лимит расходов на категорию (в БД — строка таблицы budgets).
type Budget struct {
	Category string  `json:"category"` // категория, на которую выделен бюджет
	Limit    float64 `json:"limit"`    // лимит бюджета (limit_amount в БД)
}

// Validate проверяет поля бюджета и возвращает все найденные проблемы
// одной ошибкой *ValidationError. Если всё корректно, возвращает nil.
func (b Budget) Validate() error {
	var problems []error

	if strings.TrimSpace(b.Category) == "" {
		problems = append(problems, ErrEmptyCategory)
	}
	if !isPositive(b.Limit) {
		problems = append(problems, fmt.Errorf("%w (получено %v)", ErrInvalidLimit, b.Limit))
	} else {
		problems = append(problems, checkMoney("лимит", b.Limit)...)
	}

	return newValidationError("запись бюджета", problems)
}
