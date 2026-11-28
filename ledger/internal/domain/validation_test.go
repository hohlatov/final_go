package domain

// Тесты интерфейса Validatable: полиморфизм CheckValid и формат ValidationError.

import (
	"errors"
	"testing"
)

func TestCheckValidPolymorphism(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		v       Validatable
		wantErr error // nil — объект валиден
	}{
		{"transaction_valid", Transaction{Amount: 1, Category: "еда", Date: someDate}, nil},
		{"transaction_invalid", Transaction{Amount: -1, Category: "еда", Date: someDate}, ErrInvalidAmount},
		{"transaction_pointer", &Transaction{Amount: 1, Category: "еда", Date: someDate}, nil},
		{"budget_valid", Budget{Category: "еда", Limit: 5000}, nil},
		{"budget_invalid", Budget{Category: "еда", Limit: 0}, ErrInvalidLimit},
		{"budget_pointer", &Budget{Category: "", Limit: 1}, ErrEmptyCategory},
		{"nil", nil, ErrNilValidatable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := CheckValid(c.v)
			if c.wantErr == nil && err != nil {
				t.Fatalf("ожидался nil, получено %v", err)
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("ожидалась %v, получено %v", c.wantErr, err)
			}
		})
	}
}

func TestValidationErrorMessage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    Validatable
		want string
	}{
		{"transaction", Transaction{Amount: -5},
			"некорректная транзакция: сумма должна быть больше 0 (получено -5); категория не может быть пустой; дата не указана"},
		{"budget", Budget{Limit: 0},
			"некорректная запись бюджета: категория не может быть пустой; лимит должен быть больше 0 (получено 0)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := c.v.Validate()
			if err == nil || err.Error() != c.want {
				t.Errorf("сообщение:\n  %v\nожидалось:\n  %s", err, c.want)
			}
		})
	}
}
