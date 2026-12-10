package api

// Тесты HTTP-слоя: настоящий роутер со всеми middleware поверх подменного
// gRPC-клиента Ledger (fakeLedger). Каждый тест собирает свой сервер.
//
// Роутер пишет в глобальный логгер, а TestLoggingMiddleware его подменяет,
// поэтому тесты через роутер не параллельные.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	ledgerv1 "gateway/ledger/v1"
)

// testServer — роутер API поверх своего подменного клиента Ledger.
type testServer struct {
	ledger *fakeLedger
	router http.Handler
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	return newTestServerWith(&fakeLedger{})
}

func newTestServerWith(f *fakeLedger) *testServer {
	return &testServer{ledger: f, router: NewRouter(testHandler(f), nil, DefaultRequestTimeout)}
}

// do выполняет запрос через httptest.NewRecorder и проверяет то, что должно
// быть верно для любого ответа: единый Content-Type и валидный JSON в теле.
func (s *testServer) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken) // публичным маршрутам заголовок не мешает
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)

	assertJSONResponse(t, rec.Header(), rec.Body.Bytes())
	return rec
}

func assertJSONResponse(t *testing.T, h http.Header, body []byte) {
	t.Helper()
	if ct := h.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, ожидался application/json; charset=utf-8", ct)
	}
	if !json.Valid(body) {
		t.Errorf("тело ответа не JSON: %q", body)
	}
}

func expectStatus(t *testing.T, got, want int, body string) {
	t.Helper()
	if got != want {
		t.Fatalf("статус %d, ожидался %d; тело: %s", got, want, body)
	}
}

func expectBody(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("тело\n  %s\nожидалось\n  %s", got, want)
	}
}

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("не удалось разобрать ответ %q: %v", body, err)
	}
	return v
}

// expectError проверяет статус и ответ вида {"error":"..."} с нужным фрагментом.
func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, wantSubstr string) {
	t.Helper()
	expectStatus(t, rec.Code, status, rec.Body.String())

	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("ответ не JSON-объект: %q", rec.Body.String())
	}
	if len(raw) != 1 {
		t.Errorf("ошибка должна содержать только поле error, получено %v", raw)
	}
	msg, ok := raw["error"].(string)
	if !ok || msg == "" {
		t.Fatalf("нет непустого поля error: %v", raw)
	}
	if !strings.Contains(msg, wantSubstr) {
		t.Errorf("ошибка %q не содержит %q", msg, wantSubstr)
	}
}

// expectRequest проверяет, какой gRPC-запрос получил Ledger последним.
func expectRequest(t *testing.T, f *fakeLedger, want proto.Message) {
	t.Helper()
	if got := f.lastRequest(); !proto.Equal(got, want) {
		t.Errorf("Ledger получил %v, ожидался %v", got, want)
	}
}

func TestPing(t *testing.T) {
	s := newTestServer(t)
	rec := s.do(t, http.MethodGet, "/ping", "")
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	expectBody(t, rec, `{"message":"pong"}`)
	if s.ledger.callCount() != 0 {
		t.Error("/ping не должен ходить в Ledger")
	}
}

func TestBudgetsAPI(t *testing.T) {
	t.Run("list_empty", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/budgets", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `[]`)
	})

	t.Run("list", func(t *testing.T) {
		s := newTestServerWith(&fakeLedger{budgets: []*ledgerv1.Budget{{Category: "еда", Limit: 5000}, {Category: "транспорт", Limit: 2000.5}}})
		rec := s.do(t, http.MethodGet, "/api/budgets", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `[{"category":"еда","limit":5000},{"category":"транспорт","limit":2000.5}]`)
	})

	t.Run("create", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/budgets", `{"category":" ЕДА ","limit":5000}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		// Нормализацию категории делает Ledger, Gateway передаёт значение как есть.
		expectRequest(t, s.ledger, &ledgerv1.CreateBudgetRequest{Category: " ЕДА ", Limit: 5000})
		expectBody(t, rec, `{"category":" ЕДА ","limit":5000}`)
	})

	badCases := []struct{ name, body, wantSubstr string }{
		{"bad_json", `{"category":`, "некорректный JSON"},
		{"wrong_type", `{"category":"еда","limit":"много"}`, `поле "limit" должно иметь тип number`},
		{"unknown_field", `{"category":"еда","limt":100}`, `неизвестное поле "limt"`},
		{"empty_body", ``, "тело запроса пустое"},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodPost, "/api/budgets", c.body), http.StatusBadRequest, c.wantSubstr)
			if n := s.ledger.callCount(); n != 0 {
				t.Errorf("некорректный запрос не должен доходить до Ledger: вызовов %d", n)
			}
		})
	}
}

func TestTransactionsAPI(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/transactions",
			`{"amount":450,"category":"еда","description":"ланч","date":" 2025-09-10 "}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		expectRequest(t, s.ledger, &ledgerv1.CreateTransactionRequest{Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"})
		expectBody(t, rec, `{"id":1,"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}`)
	})

	t.Run("list_empty", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/transactions", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `[]`)
	})

	t.Run("list_keeps_order", func(t *testing.T) {
		s := newTestServerWith(&fakeLedger{txs: []*ledgerv1.Transaction{
			{Id: 2, Amount: 100, Category: "кино", Date: "2025-09-12"},
			{Id: 1, Amount: 450.5, Category: "еда", Description: "ланч", Date: "2025-09-10"},
		}})
		rec := s.do(t, http.MethodGet, "/api/transactions", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `[{"id":2,"amount":100,"category":"кино","description":"","date":"2025-09-12"},`+
			`{"id":1,"amount":450.5,"category":"еда","description":"ланч","date":"2025-09-10"}]`)
	})

	badCases := []struct{ name, body, wantSubstr string }{
		{"empty_body", ``, "тело запроса пустое"},
		{"bad_json", `{"amount":5,`, "некорректный JSON"},
		{"syntax_error", `{"amount":5,}`, "некорректный JSON на позиции"},
		{"wrong_type", `{"amount":"много","category":"еда"}`, `поле "amount" должно иметь тип number`},
		{"unknown_field", `{"amount":5,"category":"еда","amout":1}`, `неизвестное поле "amout"`},
		{"array_instead_of_object", `[1,2]`, "ожидается JSON-объект"},
		{"two_objects", `{"amount":5,"category":"еда"}{}`, "один JSON-объект"},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodPost, "/api/transactions", c.body), http.StatusBadRequest, c.wantSubstr)
			if n := s.ledger.callCount(); n != 0 {
				t.Errorf("некорректный запрос не должен доходить до Ledger: вызовов %d", n)
			}
		})
	}

	t.Run("body_too_large", func(t *testing.T) {
		s := newTestServer(t)
		body := `{"amount":1,"category":"` + strings.Repeat("x", maxBodyBytes) + `"}`
		expectError(t, s.do(t, http.MethodPost, "/api/transactions", body), http.StatusRequestEntityTooLarge, "больше")
	})
}

// Коды статуса gRPC → HTTP-статусы (пункт 4 задания).
func TestGRPCErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"invalid_argument", status.Error(codes.InvalidArgument, "некорректная транзакция: сумма должна быть больше 0 (получено -1)"),
			http.StatusBadRequest, `{"error":"некорректная транзакция: сумма должна быть больше 0 (получено -1)"}`},
		{"failed_precondition", status.Error(codes.FailedPrecondition, "budget exceeded: категория \"еда\", лимит 5000.00"),
			http.StatusConflict, `{"error":"budget exceeded"}`},
		{"aborted", status.Error(codes.Aborted, "budget exceeded"), http.StatusConflict, `{"error":"budget exceeded"}`},
		{"deadline_exceeded", status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
			http.StatusGatewayTimeout, `{"error":"превышено время обработки запроса (таймаут 2s)"}`},
		{"canceled", status.Error(codes.Canceled, "context canceled"),
			http.StatusGatewayTimeout, `{"error":"превышено время обработки запроса (таймаут 2s)"}`},
		{"internal", status.Error(codes.Internal, "pq: connection refused to 10.0.0.5"),
			http.StatusInternalServerError, `{"error":"internal server error"}`},
		{"unavailable", status.Error(codes.Unavailable, "connection refused"),
			http.StatusInternalServerError, `{"error":"internal server error"}`},
		{"not_status_error", errors.New("что-то странное"), http.StatusInternalServerError, `{"error":"internal server error"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := newTestServerWith(&fakeLedger{err: c.err}).do(t, http.MethodPost, "/api/transactions", `{"amount":1,"category":"еда"}`)
			expectStatus(t, rec.Code, c.status, rec.Body.String())
			expectBody(t, rec, c.body)
		})
	}
}

// Ошибка Ledger на любом эндпоинте — 500 с общим сообщением, без внутренних деталей.
func TestInternalErrorOnEveryEndpoint(t *testing.T) {
	s := newTestServerWith(&fakeLedger{err: status.Error(codes.Internal, "pq: connection refused to 10.0.0.5")})

	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/budgets", ""},
		{http.MethodPost, "/api/budgets", `{"category":"еда","limit":1}`},
		{http.MethodGet, "/api/transactions", ""},
		{http.MethodPost, "/api/transactions", `{"amount":1,"category":"еда"}`},
		{http.MethodPost, "/api/transactions/bulk", `[{"amount":1,"category":"еда"}]`},
		{http.MethodGet, "/api/reports/summary", ""},
	} {
		t.Run(req.method+" "+req.path, func(t *testing.T) {
			rec := s.do(t, req.method, req.path, req.body)
			expectError(t, rec, http.StatusInternalServerError, "internal server error")
			if strings.Contains(rec.Body.String(), "10.0.0.5") {
				t.Errorf("внутренние детали попали в ответ: %s", rec.Body.String())
			}
		})
	}
}

func TestRoutingErrors(t *testing.T) {
	cases := []struct {
		name, method, path string
		status             int
		allow              string
	}{
		{"delete_transactions", http.MethodDelete, "/api/transactions", http.StatusMethodNotAllowed, "GET, POST"},
		{"put_budgets", http.MethodPut, "/api/budgets", http.StatusMethodNotAllowed, "GET, POST"},
		{"post_ping", http.MethodPost, "/ping", http.StatusMethodNotAllowed, "GET"},
		{"post_ready", http.MethodPost, "/ready", http.StatusMethodNotAllowed, "GET"},
		{"unknown_route", http.MethodGet, "/api/unknown", http.StatusNotFound, ""},
		{"transaction_by_id", http.MethodGet, "/api/transactions/1", http.StatusNotFound, ""},
	}
	s := newTestServer(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := s.do(t, c.method, c.path, "")
			expectError(t, rec, c.status, "")
			if got := rec.Header().Get("Allow"); got != c.allow {
				t.Errorf("Allow = %q, ожидался %q", got, c.allow)
			}
		})
	}
}

func TestNewHandlerRequiresClient(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("NewHandler(nil) должен паниковать")
		}
	}()
	NewHandler(nil, nil, nil)
}
