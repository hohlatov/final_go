package domain

// Unit-тесты сущностей: Validate для Transaction и Budget, включая ограничения
// денежных значений. Хранилище не нужно, поэтому все тесты параллельные.

import (
	"errors"
	"math"
	"testing"
	"time"
)

var someDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

// assertValidation: при пустом want ожидается nil, иначе *ValidationError,
// содержащая ровно перечисленные проблемы.
func assertValidation(t *testing.T, err error, want []error) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Fatalf("ожидался nil, получено %v", err)
		}
		return
	}
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("ожидалась *ValidationError, получено %T: %v", err, err)
	}
	if len(ve.Problems) != len(want) {
		t.Errorf("ожидалось проблем: %d, получено %d: %v", len(want), len(ve.Problems), err)
	}
	for _, w := range want {
		if !errors.Is(err, w) {
			t.Errorf("ошибка %q не содержит %q", err, w)
		}
	}
}

func TestTransactionValidate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		tx   Transaction
		want []error // nil — транзакция валидна
	}{
		{"valid", Transaction{Amount: 450, Category: "еда", Description: "ланч", Date: someDate}, nil},
		{"valid_kopecks", Transaction{Amount: 0.01, Category: "еда", Date: someDate}, nil},
		{"valid_no_description", Transaction{Amount: 1, Category: "еда", Date: someDate}, nil},
		{"zero_amount", Transaction{Amount: 0, Category: "еда", Date: someDate}, []error{ErrInvalidAmount}},
		{"negative_amount", Transaction{Amount: -10, Category: "еда", Date: someDate}, []error{ErrInvalidAmount}},
		{"nan_amount", Transaction{Amount: math.NaN(), Category: "еда", Date: someDate}, []error{ErrInvalidAmount}},
		{"inf_amount", Transaction{Amount: math.Inf(1), Category: "еда", Date: someDate}, []error{ErrInvalidAmount}},
		{"empty_category", Transaction{Amount: 100, Category: "", Date: someDate}, []error{ErrEmptyCategory}},
		{"blank_category", Transaction{Amount: 100, Category: "   ", Date: someDate}, []error{ErrEmptyCategory}},
		{"missing_date", Transaction{Amount: 100, Category: "еда"}, []error{ErrMissingDate}},
		{"all_invalid", Transaction{}, []error{ErrInvalidAmount, ErrEmptyCategory, ErrMissingDate}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, c.tx.Validate(), c.want)
		})
	}
}

func TestBudgetValidate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		b    Budget
		want []error
	}{
		{"valid", Budget{Category: "еда", Limit: 5000}, nil},
		{"valid_fractional", Budget{Category: "еда", Limit: 0.5}, nil},
		{"zero_limit", Budget{Category: "еда", Limit: 0}, []error{ErrInvalidLimit}},
		{"negative_limit", Budget{Category: "еда", Limit: -1}, []error{ErrInvalidLimit}},
		{"nan_limit", Budget{Category: "еда", Limit: math.NaN()}, []error{ErrInvalidLimit}},
		{"empty_category", Budget{Category: "", Limit: 100}, []error{ErrEmptyCategory}},
		{"blank_category", Budget{Category: " ", Limit: 100}, []error{ErrEmptyCategory}},
		{"all_invalid", Budget{}, []error{ErrEmptyCategory, ErrInvalidLimit}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, c.b.Validate(), c.want)
		})
	}
}

func TestMoneyLimits(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    Validatable
		want error // nil — валидно
	}{
		{"max_amount", Transaction{Amount: MaxMoney, Category: "еда", Date: someDate}, nil},
		{"too_large_amount", Transaction{Amount: 1e12, Category: "еда", Date: someDate}, ErrTooLarge},
		{"too_precise_amount", Transaction{Amount: 0.001, Category: "еда", Date: someDate}, ErrTooPrecise},
		{"float_noise_is_ok", Transaction{Amount: 0.1 + 0.2, Category: "еда", Date: someDate}, nil},
		{"too_precise_limit", Budget{Category: "еда", Limit: 10.555}, ErrTooPrecise},
		{"too_large_limit", Budget{Category: "еда", Limit: 5e12}, ErrTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := c.v.Validate()
			if c.want == nil && err != nil {
				t.Fatalf("ожидался nil, получено %v", err)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("ожидалась %v, получено %v", c.want, err)
			}
		})
	}
}
