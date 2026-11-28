package service

// Unit-тесты сервиса: бизнес-правило бюджета и добавление транзакций.
// Каждый тест собирает свой сервис через setup (см. main_test.go).

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"ledger/internal/domain"
	"ledger/internal/repository/memory"
)

// TestBudgetRule — сценарий из задания: бюджет «еда» 5000, транзакция в пределах
// лимита проходит, превышающая — отклоняется и не попадает в список.
// Подтесты зависят друг от друга, поэтому идут последовательно.
func TestBudgetRule(t *testing.T) {
	ts := setup(t)

	if err := ts.setBudget(domain.Budget{Category: "еда", Limit: 5000}); err != nil {
		t.Fatalf("SetBudget: %v", err)
	}

	t.Run("within_limit", func(t *testing.T) {
		if err := ts.add(domain.Transaction{Amount: 4500, Category: "еда", Date: someDate}); err != nil {
			t.Fatalf("ожидался nil, получено %v", err)
		}
		if n := len(ts.listTx(t)); n != 1 {
			t.Fatalf("в списке %d транзакций, ожидалась 1", n)
		}
	})

	t.Run("exceeded", func(t *testing.T) {
		before := len(ts.listTx(t))

		err := ts.add(domain.Transaction{Amount: 600, Category: "еда", Date: someDate})
		if !errors.Is(err, domain.ErrBudgetExceeded) {
			t.Fatalf("ожидалась domain.ErrBudgetExceeded, получено %v", err)
		}
		if !strings.HasPrefix(err.Error(), "budget exceeded") {
			t.Errorf("сообщение должно начинаться с «budget exceeded»: %q", err)
		}
		if after := len(ts.listTx(t)); after != before {
			t.Errorf("после отказа транзакций стало %d, было %d", after, before)
		}
	})

	t.Run("exactly_to_limit", func(t *testing.T) {
		if err := ts.add(domain.Transaction{Amount: 500, Category: "еда", Date: someDate}); err != nil {
			t.Fatalf("транзакция ровно до лимита должна проходить: %v", err)
		}
		if got := ts.spent(t, "еда"); got != 5000 {
			t.Errorf("потрачено %v, ожидалось 5000", got)
		}
	})

	t.Run("any_amount_after_limit_exceeded", func(t *testing.T) {
		if err := ts.add(domain.Transaction{Amount: 0.01, Category: "еда", Date: someDate}); !errors.Is(err, domain.ErrBudgetExceeded) {
			t.Fatalf("ожидалась domain.ErrBudgetExceeded, получено %v", err)
		}
		if n := len(ts.listTx(t)); n != 2 {
			t.Errorf("в списке %d транзакций, ожидалось 2", n)
		}
	})
}

func TestAddTransaction(t *testing.T) {
	ts := setup(t)

	if err := ts.add(domain.Transaction{Amount: 100, Category: "Еда"}); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if err := ts.add(domain.Transaction{Amount: 250.5, Category: "Транспорт"}); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	list := ts.listTx(t)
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
	ts := setup(t)

	cases := []struct {
		name string
		tx   domain.Transaction
		want error
	}{
		{"zero_amount", domain.Transaction{Amount: 0, Category: "Еда"}, domain.ErrInvalidAmount},
		{"negative_amount", domain.Transaction{Amount: -50, Category: "Еда"}, domain.ErrInvalidAmount},
		{"blank_category", domain.Transaction{Amount: 10, Category: "  "}, domain.ErrEmptyCategory},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := ts.add(c.tx); !errors.Is(err, c.want) {
				t.Errorf("ожидалась %v, получено %v", c.want, err)
			}
		})
	}
	if n := len(ts.listTx(t)); n != 0 {
		t.Errorf("невалидные транзакции не должны сохраняться, в хранилище %d", n)
	}
}

func TestCreateTransactionReturnsSaved(t *testing.T) {
	ts := setup(t)

	_ = ts.add(domain.Transaction{Amount: 1, Category: "Еда"})
	got, err := ts.svc.AddTransaction(ts.ctx, domain.Transaction{Amount: 2, Category: "Еда", Description: "второй", Date: someDate})
	if err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	// Категория сохраняется в нормализованном виде.
	want := domain.Transaction{ID: 2, Amount: 2, Category: "еда", Description: "второй", Date: someDate}
	if got != want {
		t.Errorf("получено %+v, ожидалось %+v", got, want)
	}
}

func TestListTransactionsReturnsCopy(t *testing.T) {
	ts := setup(t)
	_ = ts.add(domain.Transaction{Amount: 1, Category: "Тест"})

	list := ts.listTx(t)
	list[0].Amount = 999

	if got := ts.listTx(t)[0].Amount; got != 1 {
		t.Errorf("изменение копии затронуло хранилище: Amount = %v", got)
	}
}

// Валидация срабатывает раньше проверки бюджета, и невалидные объекты не сохраняются.
func TestAddUsesValidate(t *testing.T) {
	ts := setup(t)

	t.Run("invalid_budget_not_saved", func(t *testing.T) {
		if err := ts.setBudget(domain.Budget{Category: "", Limit: -1}); err == nil {
			t.Fatal("невалидный бюджет должен быть отклонён")
		}
		if len(ts.listBudgets(t)) != 0 {
			t.Error("невалидный бюджет не должен сохраняться")
		}
	})

	t.Run("validation_before_budget_check", func(t *testing.T) {
		ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 100})
		err := ts.add(domain.Transaction{Amount: -500, Category: "еда"})

		var ve *domain.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("ожидалась ошибка валидации, получено %v", err)
		}
		if errors.Is(err, domain.ErrBudgetExceeded) {
			t.Error("ошибка валидации не должна смешиваться с превышением бюджета")
		}
		if len(ts.listTx(t)) != 0 {
			t.Error("невалидная транзакция не должна сохраняться")
		}
	})
}

func TestSetBudgetReturnsSaved(t *testing.T) {
	ts := setup(t)
	got, err := ts.svc.SetBudget(ts.ctx, domain.Budget{Category: "  Еда ", Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if got != (domain.Budget{Category: "еда", Limit: 5000}) {
		t.Errorf("SetBudget вернул %+v, ожидался бюджет с нормализованной категорией", got)
	}
}

// TestConcurrentBudgetRule: проверка лимита и вставка идут внутри TxManager.WithinTx,
// поэтому параллельные запросы не превышают лимит вместе. В памяти это мьютекс,
// в PostgreSQL — SELECT … FOR UPDATE.
func TestConcurrentBudgetRule(t *testing.T) {
	ts := setup(t)
	ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 1000})

	var wg sync.WaitGroup
	var mu sync.Mutex
	results := map[string]int{}
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := ts.add(domain.Transaction{Amount: 50, Category: "еда", Date: someDate})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				results["ok"]++
			case errors.Is(err, domain.ErrBudgetExceeded):
				results["exceeded"]++
			default:
				results[err.Error()]++
			}
		}()
	}
	wg.Wait()

	if results["ok"] != 20 || results["exceeded"] != 30 || len(results) != 2 {
		t.Errorf("результаты %v, ожидалось ok=20 exceeded=30", results)
	}
	if got := ts.spent(t, "еда"); got != 1000 {
		t.Errorf("потрачено %v, ожидалось ровно 1000", got)
	}
}

// --- сервис с подменёнными зависимостями ---
//
// Сервис зависит только от доменных интерфейсов, поэтому в него можно
// передать любую реализацию — например, такую, которая возвращает ошибки.

var errStorage = errors.New("хранилище недоступно")

type failingBudgets struct{ domain.BudgetRepository }

func (failingBudgets) Upsert(context.Context, domain.Budget) error { return errStorage }
func (failingBudgets) GetByCategory(context.Context, string) (domain.Budget, bool, error) {
	return domain.Budget{}, false, errStorage
}
func (failingBudgets) List(context.Context) ([]domain.Budget, error) { return nil, errStorage }

type failingExpenses struct{ domain.ExpenseRepository }

func (failingExpenses) List(context.Context) ([]domain.Transaction, error) { return nil, errStorage }
func (failingExpenses) SummaryByCategory(context.Context, time.Time, time.Time) ([]domain.CategorySummary, error) {
	return nil, errStorage
}

// recordingTx запоминает, выполнялась ли операция внутри транзакции.
type recordingTx struct{ calls int }

func (r *recordingTx) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	r.calls++
	return fn(ctx)
}

func TestStorageErrorsArePropagated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc := New(failingBudgets{}, failingExpenses{}, &recordingTx{}, nil)

	_, err1 := svc.SetBudget(ctx, domain.Budget{Category: "еда", Limit: 1})
	_, err2 := svc.ListBudgets(ctx)
	_, err3 := svc.AddTransaction(ctx, domain.Transaction{Amount: 1, Category: "еда"})
	_, err4 := svc.ListTransactions(ctx)
	_, err5 := svc.GetReportSummary(ctx, someDate, someDate)
	for i, err := range []error{err1, err2, err3, err4, err5} {
		if !errors.Is(err, errStorage) {
			t.Errorf("вызов %d: ожидалась ошибка хранилища, получено %v", i+1, err)
		}
	}
}

func TestAddTransactionRunsInTx(t *testing.T) {
	t.Parallel()
	rec := &recordingTx{}
	svc := New(memory.NewBudgetRepository(), memory.NewExpenseRepository(), rec, nil)

	if _, err := svc.AddTransaction(context.Background(), domain.Transaction{Amount: 1, Category: "еда"}); err != nil {
		t.Fatal(err)
	}
	// Невалидная транзакция отклоняется ещё до транзакции хранилища.
	_, _ = svc.AddTransaction(context.Background(), domain.Transaction{Amount: -1, Category: "еда"})
	if rec.calls != 1 {
		t.Errorf("WithinTx вызван %d раз, ожидался 1", rec.calls)
	}
}

func TestNewRequiresDependencies(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("New без репозиториев должна паниковать")
		}
	}()
	New(nil, nil, nil, nil)
}
