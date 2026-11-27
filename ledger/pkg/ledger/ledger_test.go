package ledger

// Unit-тесты домена: валидация Transaction и Budget и бизнес-правило бюджета.
//
// Тесты Validate не трогают глобальное хранилище, поэтому помечены t.Parallel().
// Тесты, работающие с хранилищем, выполняются последовательно и начинаются с
// isolate(t), который вызывает Reset() до и после теста.

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

var someDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

// isolate очищает хранилище перед тестом и после него.
func isolate(t *testing.T) {
	t.Helper()
	Reset()
	t.Cleanup(Reset)
}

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

// TestBudgetRule — сценарий из задания: бюджет «еда» 5000, транзакция в пределах
// лимита проходит, превышающая — отклоняется и не попадает в список.
// Подтесты зависят друг от друга, поэтому идут последовательно.
func TestBudgetRule(t *testing.T) {
	isolate(t)

	if err := SetBudget(Budget{Category: "еда", Limit: 5000}); err != nil {
		t.Fatalf("SetBudget: %v", err)
	}

	t.Run("within_limit", func(t *testing.T) {
		if err := AddTransaction(Transaction{Amount: 4500, Category: "еда", Date: someDate}); err != nil {
			t.Fatalf("ожидался nil, получено %v", err)
		}
		if n := len(listTx(t)); n != 1 {
			t.Fatalf("в списке %d транзакций, ожидалась 1", n)
		}
	})

	t.Run("exceeded", func(t *testing.T) {
		before := len(listTx(t))

		err := AddTransaction(Transaction{Amount: 600, Category: "еда", Date: someDate})
		if !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("ожидалась ErrBudgetExceeded, получено %v", err)
		}
		if !strings.HasPrefix(err.Error(), "budget exceeded") {
			t.Errorf("сообщение должно начинаться с «budget exceeded»: %q", err)
		}
		if after := len(listTx(t)); after != before {
			t.Errorf("после отказа транзакций стало %d, было %d", after, before)
		}
	})

	t.Run("exactly_to_limit", func(t *testing.T) {
		if err := AddTransaction(Transaction{Amount: 500, Category: "еда", Date: someDate}); err != nil {
			t.Fatalf("транзакция ровно до лимита должна проходить: %v", err)
		}
		if got := spent(t, "еда"); got != 5000 {
			t.Errorf("потрачено %v, ожидалось 5000", got)
		}
	})

	t.Run("any_amount_after_limit_exceeded", func(t *testing.T) {
		if err := AddTransaction(Transaction{Amount: 0.01, Category: "еда", Date: someDate}); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("ожидалась ErrBudgetExceeded, получено %v", err)
		}
		if n := len(listTx(t)); n != 2 {
			t.Errorf("в списке %d транзакций, ожидалось 2", n)
		}
	})
}

func TestAddTransaction(t *testing.T) {
	isolate(t)

	if err := AddTransaction(Transaction{Amount: 100, Category: "Еда"}); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if err := AddTransaction(Transaction{Amount: 250.5, Category: "Транспорт"}); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	list := listTx(t)
	if len(list) != 2 {
		t.Fatalf("ожидалось 2 транзакции, получено %d", len(list))
	}
	// Обе с сегодняшней датой, поэтому порядок — по id DESC.
	for i, wantID := range []int{2, 1} {
		if list[i].ID != wantID {
			t.Errorf("транзакция %d: ожидался ID %d, получен %d", i, wantID, list[i].ID)
		}
		if !list[i].Date.Equal(toDate(time.Now())) {
			t.Errorf("транзакция %d: дата %v, ожидалась сегодняшняя", i, list[i].Date)
		}
	}
}

func TestAddTransactionRejectsInvalid(t *testing.T) {
	isolate(t)

	cases := []struct {
		name string
		tx   Transaction
		want error
	}{
		{"zero_amount", Transaction{Amount: 0, Category: "Еда"}, ErrInvalidAmount},
		{"negative_amount", Transaction{Amount: -50, Category: "Еда"}, ErrInvalidAmount},
		{"blank_category", Transaction{Amount: 10, Category: "  "}, ErrEmptyCategory},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := AddTransaction(c.tx); !errors.Is(err, c.want) {
				t.Errorf("ожидалась %v, получено %v", c.want, err)
			}
		})
	}
	if n := len(listTx(t)); n != 0 {
		t.Errorf("невалидные транзакции не должны сохраняться, в хранилище %d", n)
	}
}

func TestCreateTransactionReturnsSaved(t *testing.T) {
	isolate(t)

	_ = AddTransaction(Transaction{Amount: 1, Category: "Еда"})
	got, err := CreateTransaction(Transaction{Amount: 2, Category: "Еда", Description: "второй", Date: someDate})
	if err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	// Категория сохраняется в нормализованном виде.
	want := Transaction{ID: 2, Amount: 2, Category: "еда", Description: "второй", Date: someDate}
	if got != want {
		t.Errorf("получено %+v, ожидалось %+v", got, want)
	}
}

func TestListTransactionsReturnsCopy(t *testing.T) {
	isolate(t)
	_ = AddTransaction(Transaction{Amount: 1, Category: "Тест"})

	list := listTx(t)
	list[0].Amount = 999

	if got := listTx(t)[0].Amount; got != 1 {
		t.Errorf("изменение копии затронуло хранилище: Amount = %v", got)
	}
}

func TestReset(t *testing.T) {
	isolate(t)
	_ = SetBudget(Budget{Category: "еда", Limit: 100})
	_ = AddTransaction(Transaction{Amount: 1, Category: "еда"})

	Reset()

	if n := len(listTx(t)); n != 0 {
		t.Errorf("после Reset осталось транзакций: %d", n)
	}
	if n := len(listBudgets(t)); n != 0 {
		t.Errorf("после Reset осталось бюджетов: %d", n)
	}
	// ID снова начинаются с 1.
	if tx, _ := CreateTransaction(Transaction{Amount: 1, Category: "еда"}); tx.ID != 1 {
		t.Errorf("после Reset ID = %d, ожидался 1", tx.ID)
	}
}
