package api

// Тесты обработчиков с подменённым сервисом. Обработчики зависят только от
// интерфейса ledger.Service, поэтому вместо настоящего Ledger можно передать
// заглушку и проверить ветки, которые трудно воспроизвести: cache hit,
// недоступная БД, неизвестные ошибки сервиса.
//
// Роутер пишет в глобальный логгер, а TestLoggingMiddleware его подменяет,
// поэтому тесты через роутер не параллельные.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ledger/pkg/ledger"
)

// stubService реализует ledger.Service. Методы, которые тест не задал,
// паникуют через встроенный nil-интерфейс — это сразу видно в тесте.
type stubService struct {
	ledger.Service
	err    error                // возвращается всеми методами, если не nil
	report ledger.ReportSummary // ответ GetReportSummary
}

func (s stubService) SetBudget(context.Context, ledger.Budget) (ledger.Budget, error) {
	return ledger.Budget{}, s.err
}
func (s stubService) ListBudgets(context.Context) ([]ledger.Budget, error) { return nil, s.err }
func (s stubService) AddTransaction(context.Context, ledger.Transaction) (ledger.Transaction, error) {
	return ledger.Transaction{}, s.err
}
func (s stubService) ListTransactions(context.Context) ([]ledger.Transaction, error) {
	return nil, s.err
}
func (s stubService) GetReportSummary(context.Context, time.Time, time.Time) (ledger.ReportSummary, error) {
	return s.report, s.err
}

func TestReportCacheHeader(t *testing.T) {
	for _, c := range []struct {
		fromCache bool
		want      string
	}{{true, "HIT"}, {false, "MISS"}} {
		s := newTestServerWith(stubService{report: ledger.ReportSummary{
			From: "2025-09-01", To: "2025-09-30", Categories: []ledger.CategorySummary{}, FromCache: c.fromCache,
		}})
		rec := s.do(t, http.MethodGet, "/api/reports/summary?from=2025-09-01&to=2025-09-30", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		if got := rec.Header().Get("X-Cache"); got != c.want {
			t.Errorf("FromCache=%v: X-Cache = %q, ожидался %q", c.fromCache, got, c.want)
		}
		if strings.Contains(rec.Body.String(), "FromCache") || strings.Contains(rec.Body.String(), "from_cache") {
			t.Errorf("признак кеша не должен попадать в тело: %s", rec.Body.String())
		}
	}
}

// Ошибка хранилища — 500 с общим сообщением, без внутренних деталей.
func TestStorageErrorIs500(t *testing.T) {
	s := newTestServerWith(stubService{err: errors.New("pq: connection refused to 10.0.0.5")})

	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/budgets", ""},
		{http.MethodPost, "/api/budgets", `{"category":"еда","limit":1}`},
		{http.MethodGet, "/api/transactions", ""},
		{http.MethodPost, "/api/transactions", `{"amount":1,"category":"еда"}`},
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

// Коды ответа зависят от типа ошибки сервиса, а не от её текста.
func TestServiceErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"budget_exceeded_wrapped", fmt.Errorf("%w: категория «еда»", ledger.ErrBudgetExceeded), http.StatusConflict, `{"error":"budget exceeded"}`},
		{"validation", &ledger.ValidationError{Entity: "транзакция", Problems: []error{errors.New("сумма должна быть больше 0")}},
			http.StatusBadRequest, `{"error":"некорректная транзакция: сумма должна быть больше 0"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := newTestServerWith(stubService{err: c.err}).do(t, http.MethodPost, "/api/transactions", `{"amount":1,"category":"еда"}`)
			expectStatus(t, rec.Code, c.status, rec.Body.String())
			if got := strings.TrimSpace(rec.Body.String()); got != c.body {
				t.Errorf("тело %s, ожидалось %s", got, c.body)
			}
		})
	}

	t.Run("invalid_period", func(t *testing.T) {
		rec := newTestServerWith(stubService{err: ledger.ErrInvalidPeriod}).do(t, http.MethodGet, "/api/reports/summary", "")
		expectError(t, rec, http.StatusBadRequest, "начало периода")
	})
}

func TestNewHandlerRequiresService(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("NewHandler(nil) должен паниковать")
		}
	}()
	NewHandler(nil)
}
