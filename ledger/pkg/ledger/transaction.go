package ledger

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Transaction — финансовая транзакция (в БД — строка таблицы expenses).
type Transaction struct {
	ID          int       // уникальный идентификатор (SERIAL в БД)
	Amount      float64   // сумма
	Category    string    // категория траты
	Description string    // описание
	Date        time.Time // дата транзакции (хранится с точностью до дня)
}

// Validate проверяет поля транзакции и возвращает все найденные проблемы
// одной ошибкой *ValidationError. Если всё корректно, возвращает nil.
func (t Transaction) Validate() error {
	var problems []error

	if !isPositive(t.Amount) {
		problems = append(problems, fmt.Errorf("%w (получено %v)", ErrInvalidAmount, t.Amount))
	} else {
		problems = append(problems, checkMoney("сумма", t.Amount)...)
	}
	if strings.TrimSpace(t.Category) == "" {
		problems = append(problems, ErrEmptyCategory)
	}
	if t.Date.IsZero() {
		problems = append(problems, ErrMissingDate)
	}

	return newValidationError("транзакция", problems)
}

// isPositive отбрасывает 0, отрицательные числа, NaN и бесконечность.
func isPositive(x float64) bool {
	return x > 0 && !math.IsInf(x, 0) // для NaN сравнение x > 0 ложно
}

// MaxMoney — максимальное значение, которое помещается в NUMERIC(14,2).
const MaxMoney = 999_999_999_999.99

// checkMoney проверяет, что положительное значение помещается в NUMERIC(14,2):
// не больше MaxMoney и не больше двух знаков после запятой. Иначе PostgreSQL
// молча округлил бы значение (0.001 → 0.00) или вернул ошибку переполнения.
func checkMoney(field string, x float64) []error {
	var problems []error
	if x > MaxMoney {
		problems = append(problems, fmt.Errorf("%s: %w (получено %v)", field, ErrTooLarge, x))
	}
	if !hasAtMostTwoDecimals(x) {
		problems = append(problems, fmt.Errorf("%s: %w (получено %v)", field, ErrTooPrecise, x))
	}
	return problems
}

// hasAtMostTwoDecimals: значение задано с точностью до копеек.
//
// Два способа проверки дополняют друг друга. Кратчайшая десятичная запись
// float64 подходит для больших чисел вроде MaxMoney: у них погрешность x*100
// больше любого разумного допуска. Сравнение с ближайшим числом копеек
// пропускает «шум» арифметики (0.1+0.2 = 0.30000000000000004).
func hasAtMostTwoDecimals(x float64) bool {
	s := strconv.FormatFloat(x, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i < 0 || len(s)-i-1 <= 2 {
		return true
	}
	cents := x * 100
	return math.Abs(cents-math.Round(cents)) < 1e-6
}
