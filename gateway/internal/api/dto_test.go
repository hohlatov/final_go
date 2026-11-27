package api

// Unit-тесты преобразователей DTO ↔ домен. Они не трогают хранилище ledger,
// поэтому выполняются параллельно.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ledger/pkg/ledger"
)

func TestCreateTransactionRequestToDomain(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		req      CreateTransactionRequest
		wantDate time.Time // нулевая — ожидается «сегодня»
		wantErr  bool
	}{
		{"with_date", CreateTransactionRequest{Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"},
			time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC), false},
		{"date_with_spaces", CreateTransactionRequest{Amount: 1, Category: "еда", Date: " 2025-01-31 "},
			time.Date(2025, 1, 31, 0, 0, 0, 0, time.UTC), false},
		{"empty_date_is_today", CreateTransactionRequest{Amount: 1, Category: "еда"}, time.Time{}, false},
		{"wrong_format", CreateTransactionRequest{Amount: 1, Category: "еда", Date: "10.09.2025"}, time.Time{}, true},
		{"impossible_date", CreateTransactionRequest{Amount: 1, Category: "еда", Date: "2025-02-30"}, time.Time{}, true},
		{"datetime_not_allowed", CreateTransactionRequest{Amount: 1, Category: "еда", Date: "2025-09-10T10:00:00Z"}, time.Time{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tx, err := c.req.ToDomain()
			if c.wantErr {
				if err == nil || !strings.Contains(err.Error(), "ГГГГ-ММ-ДД") {
					t.Fatalf("ожидалась ошибка формата даты, получено %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if tx.Amount != c.req.Amount || tx.Category != c.req.Category || tx.Description != c.req.Description {
				t.Errorf("поля перенесены неверно: %+v", tx)
			}
			if c.wantDate.IsZero() {
				if tx.Date.Format(dateLayout) != time.Now().Format(dateLayout) {
					t.Errorf("ожидалась сегодняшняя дата, получено %v", tx.Date)
				}
			} else if !tx.Date.Equal(c.wantDate) {
				t.Errorf("дата %v, ожидалась %v", tx.Date, c.wantDate)
			}
		})
	}
}

func TestResponseMapping(t *testing.T) {
	t.Parallel()

	t.Run("transaction", func(t *testing.T) {
		t.Parallel()
		tx := ledger.Transaction{ID: 7, Amount: 450, Category: "еда", Description: "ланч",
			Date: time.Date(2025, 9, 10, 15, 4, 5, 0, time.UTC)}
		want := TransactionResponse{ID: 7, Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}
		if got := NewTransactionResponse(tx); got != want {
			t.Errorf("получено %+v, ожидалось %+v", got, want)
		}
	})

	t.Run("budget", func(t *testing.T) {
		t.Parallel()
		if got := NewBudgetResponse(ledger.Budget{Category: "еда", Limit: 5000}); got != (BudgetResponse{"еда", 5000}) {
			t.Errorf("получено %+v", got)
		}
		if got := (CreateBudgetRequest{Category: "еда", Limit: 5000}).ToDomain(); got != (ledger.Budget{Category: "еда", Limit: 5000}) {
			t.Errorf("получено %+v", got)
		}
	})

	// nil-срезы из домена должны сериализоваться в [], а не в null.
	t.Run("empty_lists_are_arrays", func(t *testing.T) {
		t.Parallel()
		for name, v := range map[string]any{
			"transactions": NewTransactionResponses(nil),
			"budgets":      NewBudgetResponses(nil),
		} {
			b, _ := json.Marshal(v)
			if string(b) != "[]" {
				t.Errorf("%s: получено %s, ожидалось []", name, b)
			}
		}
	})

	t.Run("json_field_names", func(t *testing.T) {
		t.Parallel()
		b, _ := json.Marshal(TransactionResponse{ID: 1, Amount: 2, Category: "c", Description: "d", Date: "2025-01-01"})
		want := `{"id":1,"amount":2,"category":"c","description":"d","date":"2025-01-01"}`
		if string(b) != want {
			t.Errorf("получено %s, ожидалось %s", b, want)
		}
	})
}
