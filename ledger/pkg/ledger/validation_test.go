package ledger

// Тесты интерфейса Validatable: полиморфизм CheckValid, формат ValidationError
// и то, что AddTransaction/SetBudget вызывают Validate до сохранения.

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

// Валидация срабатывает раньше проверки бюджета, и невалидные объекты не сохраняются.
func TestAddUsesValidate(t *testing.T) {
	isolate(t)

	t.Run("invalid_budget_not_saved", func(t *testing.T) {
		if err := SetBudget(Budget{Category: "", Limit: -1}); err == nil {
			t.Fatal("невалидный бюджет должен быть отклонён")
		}
		if len(ListBudgets()) != 0 {
			t.Error("невалидный бюджет не должен сохраняться")
		}
	})

	t.Run("validation_before_budget_check", func(t *testing.T) {
		mustSetBudget(t, Budget{Category: "еда", Limit: 100})
		err := AddTransaction(Transaction{Amount: -500, Category: "еда"})

		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("ожидалась ошибка валидации, получено %v", err)
		}
		if errors.Is(err, ErrBudgetExceeded) {
			t.Error("ошибка валидации не должна смешиваться с превышением бюджета")
		}
		if len(ListTransactions()) != 0 {
			t.Error("невалидная транзакция не должна сохраняться")
		}
	})
}
