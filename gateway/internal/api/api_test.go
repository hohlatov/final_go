package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Хранилище ledger глобальное и живёт весь прогон тестов, поэтому тест пустых
// списков идёт первым, а остальные используют собственные категории.

var router = NewRouter()

func do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if ct := rec.Header().Get("Content-Type"); ct != contentTypeJSON {
		t.Errorf("%s %s: Content-Type = %q, ожидался %q", method, path, ct, contentTypeJSON)
	}
	if !json.Valid(rec.Body.Bytes()) {
		t.Errorf("%s %s: тело ответа не JSON: %q", method, path, rec.Body.String())
	}
	return rec
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("статус %d, ожидался %d; тело: %s", rec.Code, want, rec.Body.String())
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("не удалось разобрать ответ %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestEmptyListsReturnEmptyArray(t *testing.T) {
	for _, path := range []string{"/api/transactions", "/api/budgets"} {
		rec := do(t, http.MethodGet, path, "")
		expectStatus(t, rec, http.StatusOK)
		if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
			t.Errorf("GET %s: ожидался [], получено %s", path, got)
		}
	}
}

func TestPing(t *testing.T) {
	rec := do(t, http.MethodGet, "/ping", "")
	expectStatus(t, rec, http.StatusOK)
	if got := decode[map[string]string](t, rec)["message"]; got != "pong" {
		t.Errorf("ожидался pong, получено %q", got)
	}
}

func TestCreateTransaction(t *testing.T) {
	rec := do(t, http.MethodPost, "/api/transactions",
		`{"amount":450,"category":"Тест-создание","description":"ланч","date":"2025-09-10"}`)
	expectStatus(t, rec, http.StatusCreated)

	got := decode[TransactionResponse](t, rec)
	if got.ID <= 0 || got.Amount != 450 || got.Category != "Тест-создание" ||
		got.Description != "ланч" || got.Date != "2025-09-10" {
		t.Errorf("неожиданный ответ: %+v", got)
	}

	// Транзакция видна в списке.
	list := decode[[]TransactionResponse](t, do(t, http.MethodGet, "/api/transactions", ""))
	found := false
	for _, tx := range list {
		if tx.ID == got.ID {
			found = tx == got
		}
	}
	if !found {
		t.Errorf("созданная транзакция %+v не найдена в списке %+v", got, list)
	}
}

func TestCreateTransactionDefaultDate(t *testing.T) {
	rec := do(t, http.MethodPost, "/api/transactions", `{"amount":1,"category":"Тест-дата"}`)
	expectStatus(t, rec, http.StatusCreated)
	if got, want := decode[TransactionResponse](t, rec).Date, time.Now().Format(dateLayout); got != want {
		t.Errorf("дата по умолчанию %q, ожидалась %q", got, want)
	}
}

func TestCreateTransactionBadRequest(t *testing.T) {
	cases := []struct{ name, body, wantSubstr string }{
		{"нулевая сумма", `{"amount":0,"category":"еда","date":"2025-09-10"}`, "сумма должна быть больше 0"},
		{"отрицательная сумма", `{"amount":-5,"category":"еда"}`, "сумма должна быть больше 0"},
		{"пустая категория", `{"amount":5,"category":" "}`, "категория не может быть пустой"},
		{"неверная дата", `{"amount":5,"category":"еда","date":"10.09.2025"}`, "ГГГГ-ММ-ДД"},
		{"пустое тело", ``, "тело запроса пустое"},
		{"битый JSON", `{"amount":5,`, "некорректный JSON"},
		{"неверный тип", `{"amount":"много","category":"еда"}`, `поле "amount" должно иметь тип number`},
		{"неизвестное поле", `{"amount":5,"category":"еда","amout":1}`, `неизвестное поле "amout"`},
		{"массив вместо объекта", `[1,2]`, "ожидается JSON-объект"},
		{"два объекта", `{"amount":5,"category":"еда"}{}`, "один JSON-объект"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, http.MethodPost, "/api/transactions", c.body)
			expectStatus(t, rec, http.StatusBadRequest)
			if msg := decode[ErrorResponse](t, rec).Error; !strings.Contains(msg, c.wantSubstr) {
				t.Errorf("ошибка %q не содержит %q", msg, c.wantSubstr)
			}
		})
	}
}

func TestBudgetExceededConflict(t *testing.T) {
	expectStatus(t, do(t, http.MethodPost, "/api/budgets", `{"category":"Тест-бюджет","limit":500}`), http.StatusCreated)
	expectStatus(t, do(t, http.MethodPost, "/api/transactions", `{"amount":450,"category":"тест-бюджет"}`), http.StatusCreated)

	before := len(decode[[]TransactionResponse](t, do(t, http.MethodGet, "/api/transactions", "")))

	rec := do(t, http.MethodPost, "/api/transactions", `{"amount":100,"category":"Тест-бюджет"}`)
	expectStatus(t, rec, http.StatusConflict)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"budget exceeded"}` {
		t.Errorf("тело %s, ожидалось {\"error\":\"budget exceeded\"}", got)
	}

	after := len(decode[[]TransactionResponse](t, do(t, http.MethodGet, "/api/transactions", "")))
	if after != before {
		t.Errorf("отклонённая транзакция сохранилась: было %d, стало %d", before, after)
	}

	// Ровно до лимита — можно.
	expectStatus(t, do(t, http.MethodPost, "/api/transactions", `{"amount":50,"category":"Тест-бюджет"}`), http.StatusCreated)
}

func TestSetAndListBudgets(t *testing.T) {
	rec := do(t, http.MethodPost, "/api/budgets", `{"category":"  Тест-список  ","limit":5000}`)
	expectStatus(t, rec, http.StatusCreated)
	if got := decode[BudgetResponse](t, rec); got != (BudgetResponse{Category: "Тест-список", Limit: 5000}) {
		t.Errorf("неожиданный ответ: %+v", got)
	}

	// Повторный POST обновляет лимит, а не создаёт дубль.
	expectStatus(t, do(t, http.MethodPost, "/api/budgets", `{"category":"тест-список","limit":7000}`), http.StatusCreated)

	list := decode[[]BudgetResponse](t, do(t, http.MethodGet, "/api/budgets", ""))
	count := 0
	for _, b := range list {
		if strings.EqualFold(b.Category, "тест-список") {
			count++
			if b.Limit != 7000 {
				t.Errorf("лимит %v, ожидался 7000", b.Limit)
			}
		}
	}
	if count != 1 {
		t.Errorf("бюджет должен быть ровно один, найдено %d", count)
	}
}

func TestSetBudgetBadRequest(t *testing.T) {
	cases := []struct{ name, body, wantSubstr string }{
		{"нулевой лимит", `{"category":"еда","limit":0}`, "лимит должен быть больше 0"},
		{"отрицательный лимит", `{"category":"еда","limit":-1}`, "лимит должен быть больше 0"},
		{"пустая категория", `{"category":"","limit":100}`, "категория не может быть пустой"},
		{"битый JSON", `{"category":`, "некорректный JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, http.MethodPost, "/api/budgets", c.body)
			expectStatus(t, rec, http.StatusBadRequest)
			if msg := decode[ErrorResponse](t, rec).Error; !strings.Contains(msg, c.wantSubstr) {
				t.Errorf("ошибка %q не содержит %q", msg, c.wantSubstr)
			}
		})
	}
}

func TestRoutingErrors(t *testing.T) {
	rec := do(t, http.MethodDelete, "/api/transactions", "")
	expectStatus(t, rec, http.StatusMethodNotAllowed)
	if allow := rec.Header().Get("Allow"); allow != "GET, POST" {
		t.Errorf("Allow = %q", allow)
	}

	expectStatus(t, do(t, http.MethodPut, "/api/budgets", ""), http.StatusMethodNotAllowed)
	expectStatus(t, do(t, http.MethodGet, "/api/unknown", ""), http.StatusNotFound)
	expectStatus(t, do(t, http.MethodGet, "/api/transactions/1", ""), http.StatusNotFound)
}

func TestBodyTooLarge(t *testing.T) {
	body := `{"amount":1,"category":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	expectStatus(t, do(t, http.MethodPost, "/api/transactions", body), http.StatusRequestEntityTooLarge)
}

func TestRecoverMiddleware(t *testing.T) {
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
		Logging, Recover, JSONContentType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	expectStatus(t, rec, http.StatusInternalServerError)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"internal server error"}` {
		t.Errorf("тело %s", got)
	}
}
