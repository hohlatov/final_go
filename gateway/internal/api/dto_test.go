package api

// Unit-тесты преобразователей DTO ↔ protobuf. Они не трогают роутер,
// поэтому выполняются параллельно.

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/proto"

	ledgerv1 "gateway/ledger/v1"
)

func TestRequestsToProto(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  proto.Message
		want proto.Message
	}{
		{"transaction",
			CreateTransactionRequest{Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}.ToProto(),
			&ledgerv1.CreateTransactionRequest{Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}},
		// Формат даты проверяет Ledger; Gateway только обрезает пробелы.
		{"transaction_date_trimmed",
			CreateTransactionRequest{Amount: 1, Category: "еда", Date: " 10.09.2025 "}.ToProto(),
			&ledgerv1.CreateTransactionRequest{Amount: 1, Category: "еда", Date: "10.09.2025"}},
		{"transaction_no_date",
			CreateTransactionRequest{Amount: 1, Category: "еда"}.ToProto(),
			&ledgerv1.CreateTransactionRequest{Amount: 1, Category: "еда"}},
		{"budget",
			CreateBudgetRequest{Category: "еда", Limit: 5000}.ToProto(),
			&ledgerv1.CreateBudgetRequest{Category: "еда", Limit: 5000}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if !proto.Equal(c.got, c.want) {
				t.Errorf("получено %v, ожидалось %v", c.got, c.want)
			}
		})
	}
}

func TestResponseMapping(t *testing.T) {
	t.Parallel()

	t.Run("transaction", func(t *testing.T) {
		t.Parallel()
		tx := &ledgerv1.Transaction{Id: 7, Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}
		want := TransactionResponse{ID: 7, Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}
		if got := NewTransactionResponse(tx); got != want {
			t.Errorf("получено %+v, ожидалось %+v", got, want)
		}
	})

	t.Run("budget", func(t *testing.T) {
		t.Parallel()
		if got := NewBudgetResponse(&ledgerv1.Budget{Category: "еда", Limit: 5000}); got != (BudgetResponse{"еда", 5000}) {
			t.Errorf("получено %+v", got)
		}
	})

	t.Run("bulk", func(t *testing.T) {
		t.Parallel()
		got := NewBulkImportResponse(&ledgerv1.ImportTransactionsResponse{Total: 2, Accepted: 1, Rejected: 1,
			Errors: []*ledgerv1.ImportError{{Index: 1, Error: "budget exceeded"}}})
		b, _ := json.Marshal(got)
		if want := `{"total":2,"accepted":1,"rejected":1,"errors":[{"index":1,"error":"budget exceeded"}]}`; string(b) != want {
			t.Errorf("получено %s, ожидалось %s", b, want)
		}
	})

	// Пустые и nil-списки из Ledger должны сериализоваться в [], а не в null.
	t.Run("empty_lists_are_arrays", func(t *testing.T) {
		t.Parallel()
		for name, v := range map[string]any{
			"transactions": NewTransactionResponses(nil),
			"budgets":      NewBudgetResponses(nil),
			"report":       NewReportSummaryResponse(&ledgerv1.ReportSummaryResponse{}).Categories,
			"bulk_errors":  NewBulkImportResponse(&ledgerv1.ImportTransactionsResponse{}).Errors,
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
