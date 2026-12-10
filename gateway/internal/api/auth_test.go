package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// rawRequest выполняет запрос без автоматического токена (в отличие от testServer.do).
func rawRequest(t *testing.T, h http.Handler, method, path, authHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Все прикладные маршруты закрыты: без токена — 401, Ledger не вызывается.
func TestProtectedRoutesRequireToken(t *testing.T) {
	protected := []struct{ method, path string }{
		{http.MethodPost, "/api/transactions"},
		{http.MethodGet, "/api/transactions"},
		{http.MethodPost, "/api/transactions/bulk"},
		{http.MethodPost, "/api/transactions/import"},
		{http.MethodGet, "/api/transactions/export.csv"},
		{http.MethodPost, "/api/budgets"},
		{http.MethodGet, "/api/budgets"},
		{http.MethodGet, "/api/reports/summary"},
		{http.MethodGet, "/api/reports/summary/export.csv"},
	}
	badTokens := []struct{ name, header, wantSubstr string }{
		{"нет заголовка", "", "требуется авторизация"},
		{"не Bearer", "Basic YWxpY2U6c2VjcmV0", "требуется авторизация"},
		{"мусор вместо токена", "Bearer not-a-jwt", "токен недействителен"},
		{"истёкший токен", "Bearer " + signTestToken(-time.Minute), "срок действия токена истёк"},
	}
	for _, r := range protected {
		for _, bt := range badTokens {
			t.Run(r.method+" "+r.path+"/"+bt.name, func(t *testing.T) {
				f := &fakeLedger{}
				rec := rawRequest(t, NewRouter(testHandler(f), nil, DefaultRequestTimeout), r.method, r.path, bt.header)
				expectStatus(t, rec.Code, http.StatusUnauthorized, rec.Body.String())
				assertJSONResponse(t, rec.Header(), rec.Body.Bytes())
				if !strings.Contains(rec.Body.String(), bt.wantSubstr) {
					t.Errorf("тело %s не содержит %q", rec.Body.String(), bt.wantSubstr)
				}
				if rec.Header().Get("WWW-Authenticate") == "" {
					t.Error("нет заголовка WWW-Authenticate")
				}
				if f.callCount() != 0 {
					t.Error("без токена запрос не должен доходить до Ledger")
				}
			})
		}
	}
}

func TestPublicRoutesWithoutToken(t *testing.T) {
	router := NewRouter(testHandler(&fakeLedger{}), nil, DefaultRequestTimeout)
	for _, path := range []string{"/ping", "/ready", "/docs", "/openapi.yaml"} {
		if rec := rawRequest(t, router, http.MethodGet, path, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s без токена: %d", path, rec.Code)
		}
	}
}

func TestValidTokenAndLogUser(t *testing.T) {
	router := NewRouter(testHandler(&fakeLedger{}), nil, DefaultRequestTimeout)
	var rec *httptest.ResponseRecorder
	logs := captureLog(func() { rec = rawRequest(t, router, http.MethodGet, "/api/budgets", "Bearer "+testToken) })
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	if !strings.Contains(logs, "GET /api/budgets -> 200") || !strings.Contains(logs, "user=alice") {
		t.Errorf("в логе запроса нет пользователя:\n%s", logs)
	}
}

func TestRegisterAndLogin(t *testing.T) {
	s := newTestServer(t)
	cases := []struct {
		name, path, body string
		status           int
		wantSubstr       string
	}{
		{"регистрация", "/api/auth/register", `{"login":"bob","password":"secret123"}`, http.StatusCreated, `"login":"bob"`},
		{"логин занят → 409", "/api/auth/register", `{"login":"alice","password":"secret123"}`, http.StatusConflict, "логин уже занят"},
		{"короткий пароль → 400", "/api/auth/register", `{"login":"bob","password":"1"}`, http.StatusBadRequest, "password"},
		{"неизвестное поле → 400", "/api/auth/register", `{"login":"bob","pass":"x"}`, http.StatusBadRequest, "неизвестное поле"},
		{"вход", "/api/auth/login", `{"login":"alice","password":"secret123"}`, http.StatusOK, `"token_type":"Bearer"`},
		{"неверный пароль → 401", "/api/auth/login", `{"login":"alice","password":"wrong"}`, http.StatusUnauthorized, "неверный логин или пароль"},
		{"пустое тело → 400", "/api/auth/login", ``, http.StatusBadRequest, "тело запроса пустое"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, c.path, c.body)
			expectStatus(t, rec.Code, c.status, rec.Body.String())
			if !strings.Contains(rec.Body.String(), c.wantSubstr) {
				t.Errorf("тело %s не содержит %q", rec.Body.String(), c.wantSubstr)
			}
		})
	}

	// Токен из ответа login открывает защищённые маршруты.
	rec := s.do(t, http.MethodPost, "/api/auth/login", `{"login":"alice","password":"secret123"}`)
	if !strings.Contains(rec.Body.String(), testToken) {
		t.Fatal("в ответе нет токена")
	}
	if got := rawRequest(t, s.router, http.MethodGet, "/api/transactions", "Bearer "+testToken); got.Code != http.StatusOK {
		t.Errorf("с токеном из login: %d", got.Code)
	}
}

// ID пользователя из JWT уходит в Ledger метаданными x-user-id.
func TestUserIDSentToLedger(t *testing.T) {
	f := &fakeLedger{}
	router := NewRouter(testHandler(f), nil, DefaultRequestTimeout)
	token := signTestToken(time.Hour) // sub = "1"
	rec := rawRequest(t, router, http.MethodGet, "/api/transactions", "Bearer "+token)
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := f.lastMD.Get(UserMetadataKey); len(got) != 1 || got[0] != "1" {
		t.Errorf("x-user-id = %v, ожидалось [1]", got)
	}
}
