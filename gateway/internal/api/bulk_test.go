package api

// Тесты POST /api/transactions/bulk (ДЗ 10). Сервис — настоящий Ledger в памяти
// или заглушка. Роутер пишет в глобальный логгер, поэтому тесты не параллельные.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"ledger/pkg/ledger"
)

const bulkMixed = `[
	{"amount":400,"category":"Еда","description":"продукты","date":"2025-09-10"},
	{"amount":-5,"category":"кино","date":"2025-09-10"},
	{"amount":300,"category":"транспорт","date":"10.09.2025"},
	{"amount":700,"category":"еда","date":"2025-09-11"},
	{"amount":500,"category":"еда","date":"2025-09-12"},
	{"amount":1,"category":""}
]`

func TestBulkImport(t *testing.T) {
	t.Run("mixed_one_worker", func(t *testing.T) {
		s := newTestServer(t)
		s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":1000}`)

		// Один воркер — элементы обрабатываются по порядку, результат детерминирован.
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk?workers=1", bulkMixed)
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())

		want := `{"total":6,"accepted":2,"rejected":4,"errors":[` +
			`{"index":1,"error":"некорректная транзакция: сумма должна быть больше 0 (получено -5)"},` +
			`{"index":2,"error":"поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"10.09.2025\""},` +
			`{"index":3,"error":"budget exceeded"},` +
			`{"index":5,"error":"некорректная транзакция: категория не может быть пустой"}]}`
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("ответ\n  %s\nожидался\n  %s", got, want)
		}
		txs := decode[[]TransactionResponse](t, s.do(t, http.MethodGet, "/api/transactions", "").Body.Bytes())
		if len(txs) != 2 || txs[0].Amount != 500 || txs[1].Amount != 400 {
			t.Errorf("сохранены %+v, ожидались 400 и 500", txs)
		}
	})

	// Параллельные воркеры: какие элементы отклонит бюджет, зависит от порядка,
	// но итог всегда один — в лимит 1000 помещаются ровно 20 транзакций по 50.
	t.Run("budget_with_workers", func(t *testing.T) {
		s := newTestServer(t)
		s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":1000}`)
		items := make([]string, 50)
		for i := range items {
			items[i] = `{"amount":50,"category":"еда","date":"2025-09-10"}`
		}
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk?workers=8", "["+strings.Join(items, ",")+"]")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		got := decode[BulkImportResponse](t, rec.Body.Bytes())
		if got.Total != 50 || got.Accepted != 20 || got.Rejected != 30 || len(got.Errors) != 30 {
			t.Fatalf("сводка %+v", got)
		}
		for i, e := range got.Errors {
			if e.Error != "budget exceeded" || (i > 0 && got.Errors[i-1].Index >= e.Index) {
				t.Errorf("ошибка %+v (индексы должны идти по возрастанию)", e)
			}
		}
	})

	t.Run("all_accepted_errors_empty_array", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"еда"},{"amount":2,"category":"кино"}]`)
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		if got := strings.TrimSpace(rec.Body.String()); got != `{"total":2,"accepted":2,"rejected":0,"errors":[]}` {
			t.Errorf("ответ %s", got)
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
			if txs, _ := s.svc.ListTransactions(context.Background()); len(txs) != 0 {
				t.Errorf("при ошибке запроса ничего не должно сохраняться: %+v", txs)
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
}

// importStub отвечает на ImportTransactions заданной сводкой и ошибкой
// и запоминает, что получил.
type importStub struct {
	ledger.Service
	summary ledger.ImportSummary
	err     error
	block   bool // ждать ctx.Done(), как долгий импорт

	gotWorkers int
	gotLen     int
}

func (s *importStub) ImportTransactions(ctx context.Context, txs []ledger.Transaction, workers int) (ledger.ImportSummary, error) {
	s.gotWorkers, s.gotLen = workers, len(txs)
	if s.block {
		<-ctx.Done()
		return s.summary, fmt.Errorf("импорт прерван: %w", ctx.Err())
	}
	return s.summary, s.err
}

func TestBulkImportWithStub(t *testing.T) {
	t.Run("workers_passed_to_service", func(t *testing.T) {
		stub := &importStub{summary: ledger.ImportSummary{Total: 2, Accepted: 2, Errors: []ledger.ImportError{}}}
		for _, c := range []struct {
			query string
			want  int
		}{{"", ledger.DefaultImportWorkers}, {"?workers=7", 7}} {
			rec := newTestServerWith(stub).do(t, http.MethodPost, "/api/transactions/bulk"+c.query, `[{"amount":1,"category":"a"},{"amount":1,"category":"b"}]`)
			expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
			if stub.gotWorkers != c.want || stub.gotLen != 2 {
				t.Errorf("%q: сервис получил workers=%d, элементов %d", c.query, stub.gotWorkers, stub.gotLen)
			}
		}
	})

	// Индексы ошибок сервиса относятся к переданному ему срезу — без элементов
	// с неверной датой. Gateway переводит их обратно в индексы запроса.
	t.Run("indexes_mapped_back", func(t *testing.T) {
		stub := &importStub{summary: ledger.ImportSummary{Total: 2, Accepted: 1, Rejected: 1,
			Errors: []ledger.ImportError{{Index: 1, Err: fmt.Errorf("%w: подробности", ledger.ErrBudgetExceeded)}}}}
		rec := newTestServerWith(stub).do(t, http.MethodPost, "/api/transactions/bulk",
			`[{"amount":1,"category":"a","date":"плохая"},{"amount":1,"category":"a"},{"amount":1,"category":"a"}]`)
		got := decode[BulkImportResponse](t, rec.Body.Bytes())
		if stub.gotLen != 2 || got.Total != 3 || got.Accepted != 1 || got.Rejected != 2 ||
			len(got.Errors) != 2 || got.Errors[0].Index != 0 || got.Errors[1] != (BulkImportError{Index: 2, Error: "budget exceeded"}) {
			t.Errorf("сводка %+v (сервису передано %d)", got, stub.gotLen)
		}
	})

	t.Run("item_storage_error_hidden", func(t *testing.T) {
		stub := &importStub{summary: ledger.ImportSummary{Total: 1, Rejected: 1,
			Errors: []ledger.ImportError{{Index: 0, Err: fmt.Errorf("pq: connection refused to 10.0.0.5")}}}}
		rec := newTestServerWith(stub).do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"a"}]`)
		if got := strings.TrimSpace(rec.Body.String()); got != `{"total":1,"accepted":0,"rejected":1,"errors":[{"index":0,"error":"internal server error"}]}` {
			t.Errorf("ответ %s", got)
		}
	})

	t.Run("service_error_500", func(t *testing.T) {
		stub := &importStub{err: fmt.Errorf("пул БД закрыт")}
		expectError(t, newTestServerWith(stub).do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"a"}]`),
			http.StatusInternalServerError, "internal server error")
	})

	// Таймаут во время импорта: 504 и сообщение с частичным результатом.
	t.Run("timeout_504_partial", func(t *testing.T) {
		stub := &importStub{block: true, summary: ledger.ImportSummary{Total: 10, Accepted: 3, Rejected: 1}}
		svcRouter := NewRouter(NewHandler(stub), 50*time.Millisecond)
		items := strings.TrimSuffix(strings.Repeat(`{"amount":1,"category":"a"},`, 10), ",")
		srv := &testServer{svc: stub, router: svcRouter}

		start := time.Now()
		rec := srv.do(t, http.MethodPost, "/api/transactions/bulk?"+url.Values{"workers": {"2"}}.Encode(), "["+items+"]")
		expectError(t, rec, http.StatusGatewayTimeout,
			"превышено время обработки запроса (таймаут 50ms); импорт прерван: принято 3, отклонено 1, не обработано 6 из 10 (принятые транзакции сохранены)")
		if time.Since(start) > time.Second {
			t.Errorf("ответ через %s", time.Since(start))
		}
	})
}

// С настоящим сервисом в памяти и истёкшим таймаутом импорт не начинается.
func TestBulkImportTimeoutInMemory(t *testing.T) {
	svc := ledger.NewInMemory()
	s := &testServer{svc: svc, router: NewRouter(NewHandler(svc), time.Nanosecond)}
	rec := s.do(t, http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"a"},{"amount":2,"category":"b"}]`)
	expectError(t, rec, http.StatusGatewayTimeout, "принято 0, отклонено 0, не обработано 2 из 2")
	if txs, _ := svc.ListTransactions(context.Background()); len(txs) != 0 {
		t.Errorf("сохранено %d транзакций", len(txs))
	}
}
