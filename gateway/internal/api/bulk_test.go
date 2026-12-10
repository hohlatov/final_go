package api

// Тесты POST /api/transactions/bulk (ДЗ 10): весь пакет уходит в Ledger
// одним вызовом ImportTransactions. Роутер пишет в глобальный логгер,
// поэтому тесты не параллельные.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	ledgerv1 "gateway/ledger/v1"
)

func TestBulkImport(t *testing.T) {
	t.Run("request_and_response_mapping", func(t *testing.T) {
		f := &fakeLedger{imp: &ledgerv1.ImportTransactionsResponse{Total: 3, Accepted: 1, Rejected: 2, Errors: []*ledgerv1.ImportError{
			{Index: 1, Error: `поле "date": ожидается дата в формате ГГГГ-ММ-ДД, получено "10.09.2025"`},
			{Index: 2, Error: "budget exceeded"},
		}}}
		s := newTestServerWith(f)
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk?workers=2", `[
			{"amount":400,"category":"Еда","description":"продукты","date":"2025-09-10"},
			{"amount":300,"category":"транспорт","date":"10.09.2025"},
			{"amount":700,"category":"еда"}]`)
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())

		expectRequest(t, f, &ledgerv1.ImportTransactionsRequest{Workers: 2, Transactions: []*ledgerv1.CreateTransactionRequest{
			{Amount: 400, Category: "Еда", Description: "продукты", Date: "2025-09-10"},
			{Amount: 300, Category: "транспорт", Date: "10.09.2025"},
			{Amount: 700, Category: "еда"},
		}})
		expectBody(t, rec, `{"total":3,"accepted":1,"rejected":2,"errors":[`+
			`{"index":1,"error":"поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"10.09.2025\""},`+
			`{"index":2,"error":"budget exceeded"}]}`)
	})

	t.Run("all_accepted_errors_empty_array", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"еда"},{"amount":2,"category":"кино"}]`)
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `{"total":2,"accepted":2,"rejected":0,"errors":[]}`)
	})

	// Без ?workers Gateway передаёт 0, и Ledger берёт значение по умолчанию.
	t.Run("workers_passed_to_ledger", func(t *testing.T) {
		for _, c := range []struct {
			query string
			want  int32
		}{{"", 0}, {"?workers=7", 7}, {"?workers=16", 16}} {
			s := newTestServer(t)
			s.do(t, http.MethodPost, "/api/transactions/bulk"+c.query, `[{"amount":1,"category":"a"}]`)
			if got := s.ledger.lastRequest().(*ledgerv1.ImportTransactionsRequest).GetWorkers(); got != c.want {
				t.Errorf("%q: Ledger получил workers=%d, ожидалось %d", c.query, got, c.want)
			}
		}
	})

	badCases := []struct{ name, query, body, wantSubstr string }{
		{"workers_not_number", "?workers=много", `[{"amount":1,"category":"еда"}]`, `параметр "workers": ожидается целое число от 1 до 16`},
		{"workers_zero", "?workers=0", `[{"amount":1,"category":"еда"}]`, `параметр "workers"`},
		{"workers_too_many", "?workers=17", `[{"amount":1,"category":"еда"}]`, `получено "17"`},
		{"empty_array", "", `[]`, "массив транзакций пуст"},
		{"empty_body", "", ``, "тело запроса пустое, ожидается JSON-массив"},
		{"object_instead_of_array", "", `{"amount":1,"category":"еда"}`, "ожидается JSON-массив, получено object"},
		{"bad_json", "", `[{"amount":1,`, "некорректный JSON"},
		{"wrong_type_in_element", "", `[{"amount":1,"category":"еда"},{"amount":"много","category":"еда"}]`, `элемент 1: поле "amount" должно иметь тип number`},
		{"unknown_field", "", `[{"amount":1,"category":"еда","amout":2}]`, `неизвестное поле "amout"`},
		{"two_arrays", "", `[][]`, "один JSON-массив"},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodPost, "/api/transactions/bulk"+c.query, c.body), http.StatusBadRequest, c.wantSubstr)
			if s.ledger.callCount() != 0 {
				t.Error("некорректный запрос не должен доходить до Ledger")
			}
		})
	}

	t.Run("too_many_items", func(t *testing.T) {
		s := newTestServer(t)
		body := "[" + strings.TrimSuffix(strings.Repeat(`{"amount":1,"category":"x"},`, MaxBulkItems+1), ",") + "]"
		expectError(t, s.do(t, http.MethodPost, "/api/transactions/bulk", body), http.StatusBadRequest, "не больше 10000")
	})

	t.Run("method_not_allowed", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/transactions/bulk", "")
		expectError(t, rec, http.StatusMethodNotAllowed, "")
		if rec.Header().Get("Allow") != "POST" {
			t.Errorf("Allow = %q", rec.Header().Get("Allow"))
		}
	})

	// Таймаут во время импорта: 504; принятые до таймаута транзакции остаются в Ledger.
	t.Run("timeout_504", func(t *testing.T) {
		f := &fakeLedger{block: true}
		s := &testServer{ledger: f, router: NewRouter(testHandler(f), nil, 50*time.Millisecond)}
		start := time.Now()
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"a"}]`)
		expectError(t, rec, http.StatusGatewayTimeout,
			"превышено время обработки запроса (таймаут 50ms); импорт прерван, уже принятые транзакции сохранены")
		if time.Since(start) > time.Second {
			t.Errorf("ответ через %s", time.Since(start))
		}
	})
}
