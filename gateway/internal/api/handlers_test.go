package api

// Интеграционные тесты HTTP-слоя: настоящий роутер со всеми middleware
// поверх настоящего сервиса Ledger с хранилищем в памяти (ledger.NewInMemory).
//
// Сервис передаётся в обработчики через конструктор, поэтому каждый тест
// собирает свой сервер (newTestServer) и тесты не делят данные между собой.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"ledger/pkg/ledger"
)

// testServer — роутер API поверх своего экземпляра сервиса.
type testServer struct {
	svc    ledger.Service
	router http.Handler
}

// newTestServer собирает API поверх нового сервиса Ledger в памяти.
func newTestServer(t *testing.T) *testServer {
	t.Helper()
	return newTestServerWith(ledger.NewInMemory())
}

// newTestServerWith собирает API поверх переданного сервиса (например, заглушки).
func newTestServerWith(svc ledger.Service) *testServer {
	return &testServer{svc: svc, router: NewRouter(NewHandler(svc), DefaultRequestTimeout)}
}

// do выполняет запрос через httptest.NewRecorder и проверяет то, что должно
// быть верно для любого ответа: единый Content-Type и валидный JSON в теле.
func (s *testServer) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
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

func TestPing(t *testing.T) {
	s := newTestServer(t)
	rec := s.do(t, http.MethodGet, "/ping", "")
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	if got := decode[map[string]string](t, rec.Body.Bytes())["message"]; got != "pong" {
		t.Errorf("ожидался pong, получено %q", got)
	}
}

func TestBudgetsAPI(t *testing.T) {
	t.Run("list_empty", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/budgets", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
			t.Errorf("ожидался [], получено %s", got)
		}
	})

	t.Run("create_ok", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":5000}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		if got := decode[BudgetResponse](t, rec.Body.Bytes()); got != (BudgetResponse{Category: "еда", Limit: 5000}) {
			t.Errorf("неожиданный ответ: %+v", got)
		}
	})

	t.Run("create_then_list", func(t *testing.T) {
		s := newTestServer(t)
		s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":5000}`)
		s.do(t, http.MethodPost, "/api/budgets", `{"category":"транспорт","limit":2000}`)

		rec := s.do(t, http.MethodGet, "/api/budgets", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		got := decode[[]BudgetResponse](t, rec.Body.Bytes())
		want := []BudgetResponse{{Category: "транспорт", Limit: 2000}, {Category: "еда", Limit: 5000}}
		if len(got) != 2 || !containsAll(got, want) {
			t.Errorf("получено %+v, ожидалось %+v", got, want)
		}
	})

	t.Run("update_limit", func(t *testing.T) {
		s := newTestServer(t)
		s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":5000}`)
		rec := s.do(t, http.MethodPost, "/api/budgets", `{"category":" ЕДА ","limit":7000}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())

		got := decode[[]BudgetResponse](t, s.do(t, http.MethodGet, "/api/budgets", "").Body.Bytes())
		if len(got) != 1 || got[0].Limit != 7000 {
			t.Errorf("ожидался один бюджет с лимитом 7000, получено %+v", got)
		}
	})

	badCases := []struct{ name, body, wantSubstr string }{
		{"zero_limit", `{"category":"еда","limit":0}`, "лимит должен быть больше 0"},
		{"negative_limit", `{"category":"еда","limit":-1}`, "лимит должен быть больше 0"},
		{"empty_category", `{"category":"","limit":100}`, "категория не может быть пустой"},
		{"bad_json", `{"category":`, "некорректный JSON"},
		{"wrong_type", `{"category":"еда","limit":"много"}`, `поле "limit" должно иметь тип number`},
		{"unknown_field", `{"category":"еда","limt":100}`, `неизвестное поле "limt"`},
		{"empty_body", ``, "тело запроса пустое"},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodPost, "/api/budgets", c.body), http.StatusBadRequest, c.wantSubstr)

			if got := strings.TrimSpace(s.do(t, http.MethodGet, "/api/budgets", "").Body.String()); got != "[]" {
				t.Errorf("невалидный бюджет сохранился: %s", got)
			}
		})
	}
}

// TestTransactionFlow — основная цепочка из задания: бюджет → транзакция → список
// → превышение → битый JSON. Подтесты зависят друг от друга и идут по порядку.
func TestTransactionFlow(t *testing.T) {
	s := newTestServer(t)
	var created TransactionResponse

	t.Run("create_budget", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":5000}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
	})

	t.Run("ok", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/transactions",
			`{"amount":450,"category":"еда","description":"ланч","date":"2025-09-10"}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())

		created = decode[TransactionResponse](t, rec.Body.Bytes())
		want := TransactionResponse{ID: 1, Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"}
		if created != want {
			t.Errorf("получено %+v, ожидалось %+v", created, want)
		}
	})

	t.Run("list", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, "/api/transactions", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		got := decode[[]TransactionResponse](t, rec.Body.Bytes())
		if len(got) != 1 || got[0] != created {
			t.Errorf("получено %+v, ожидался массив с %+v", got, created)
		}
	})

	t.Run("exceeded", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/transactions",
			`{"amount":4600,"category":"еда","description":"банкет","date":"2025-09-11"}`)
		expectStatus(t, rec.Code, http.StatusConflict, rec.Body.String())
		if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"budget exceeded"}` {
			t.Errorf(`тело %s, ожидалось {"error":"budget exceeded"}`, got)
		}
		if n := len(decode[[]TransactionResponse](t, s.do(t, http.MethodGet, "/api/transactions", "").Body.Bytes())); n != 1 {
			t.Errorf("транзакция сверх бюджета сохранилась: в списке %d", n)
		}
	})

	t.Run("bad_json", func(t *testing.T) {
		expectError(t, s.do(t, http.MethodPost, "/api/transactions", `{"amount":450,`), http.StatusBadRequest, "некорректный JSON")
	})

	t.Run("exactly_to_limit", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/transactions", `{"amount":4550,"category":"Еда","date":"2025-09-12"}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		if id := decode[TransactionResponse](t, rec.Body.Bytes()).ID; id != 2 {
			t.Errorf("ID = %d, ожидался 2", id)
		}
	})
}

func TestTransactionsAPI(t *testing.T) {
	t.Run("list_empty", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/transactions", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
			t.Errorf("ожидался [], получено %s", got)
		}
	})

	t.Run("no_budget_no_limit", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/transactions", `{"amount":1000000,"category":"подарки","date":"2025-09-10"}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
	})

	t.Run("default_date", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodPost, "/api/transactions", `{"amount":1,"category":"еда"}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		if got, want := decode[TransactionResponse](t, rec.Body.Bytes()).Date, time.Now().Format(dateLayout); got != want {
			t.Errorf("дата по умолчанию %q, ожидалась %q", got, want)
		}
	})

	badCases := []struct{ name, body, wantSubstr string }{
		{"zero_amount", `{"amount":0,"category":"еда","date":"2025-09-10"}`, "сумма должна быть больше 0"},
		{"negative_amount", `{"amount":-5,"category":"еда","date":"2025-09-10"}`, "сумма должна быть больше 0"},
		{"empty_category", `{"amount":5,"category":" ","date":"2025-09-10"}`, "категория не может быть пустой"},
		{"several_problems", `{"amount":-1,"category":""}`, "сумма должна быть больше 0 (получено -1); категория не может быть пустой"},
		{"bad_date", `{"amount":5,"category":"еда","date":"10.09.2025"}`, "ГГГГ-ММ-ДД"},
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

			if txs, err := s.svc.ListTransactions(context.Background()); err != nil || len(txs) != 0 {
				t.Errorf("невалидная транзакция сохранилась: %+v, %v", txs, err)
			}
		})
	}

	t.Run("body_too_large", func(t *testing.T) {
		s := newTestServer(t)
		body := `{"amount":1,"category":"` + strings.Repeat("x", maxBodyBytes) + `"}`
		expectError(t, s.do(t, http.MethodPost, "/api/transactions", body), http.StatusRequestEntityTooLarge, "больше")
	})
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

// TestServerEndToEnd поднимает настоящий HTTP-сервер (httptest.NewServer)
// и проходит цепочку через сеть, как это сделал бы curl.
func TestServerEndToEnd(t *testing.T) {
	s := newTestServer(t)
	srv := httptest.NewServer(s.router)
	t.Cleanup(srv.Close)

	post := func(path, body string) (*http.Response, []byte) {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		assertJSONResponse(t, resp.Header, b)
		return resp, b
	}

	resp, body := post("/api/budgets", `{"category":"еда","limit":500}`)
	expectStatus(t, resp.StatusCode, http.StatusCreated, string(body))

	resp, body = post("/api/transactions", `{"amount":450,"category":"еда","date":"2025-09-10"}`)
	expectStatus(t, resp.StatusCode, http.StatusCreated, string(body))

	resp, body = post("/api/transactions", `{"amount":100,"category":"еда","date":"2025-09-10"}`)
	expectStatus(t, resp.StatusCode, http.StatusConflict, string(body))

	getResp, err := http.Get(srv.URL + "/api/transactions")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer getResp.Body.Close()
	b, _ := io.ReadAll(getResp.Body)
	assertJSONResponse(t, getResp.Header, b)
	if got := decode[[]TransactionResponse](t, b); len(got) != 1 || got[0].Amount != 450 {
		t.Errorf("ожидалась одна транзакция на 450, получено %+v", got)
	}
}

func containsAll[T comparable](got, want []T) bool {
	for _, w := range want {
		if !slices.Contains(got, w) {
			return false
		}
	}
	return true
}
