package api

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	ledgerv1 "gateway/ledger/v1"
)

// doCSV — запрос с токеном и произвольным Content-Type.
func (s *testServer) doCSV(t *testing.T, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func TestExportTransactionsCSV(t *testing.T) {
	file := "id,date,amount,category,description\n1,2025-09-01,450.00,еда,ланч\n"
	s := newTestServerWith(&fakeLedger{csv: &ledgerv1.CsvFile{Content: []byte(file), Rows: 1}})

	rec := s.doCSV(t, http.MethodGet, "/api/transactions/export.csv?from=2025-09-01&to=2025-09-30", "", nil)
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="transactions_2025-09-01_2025-09-30.csv"` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if rec.Body.String() != file || rec.Header().Get("X-Rows") != "1" {
		t.Errorf("тело %q, X-Rows %q", rec.Body.String(), rec.Header().Get("X-Rows"))
	}
	expectRequest(t, s.ledger, &ledgerv1.ExportTransactionsRequest{From: "2025-09-01", To: "2025-09-30"})

	t.Run("без периода", func(t *testing.T) {
		rec := s.doCSV(t, http.MethodGet, "/api/transactions/export.csv", "", nil)
		if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="transactions.csv"`) {
			t.Errorf("Content-Disposition = %q", cd)
		}
	})
	t.Run("плохая дата → 400 JSON", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, "/api/transactions/export.csv?from=01.09.2025", "")
		expectStatus(t, rec.Code, http.StatusBadRequest, rec.Body.String())
	})
	t.Run("ошибка Ledger → 500 JSON", func(t *testing.T) {
		rec := newTestServerWith(&fakeLedger{err: status.Error(codes.Internal, "boom")}).
			do(t, http.MethodGet, "/api/transactions/export.csv", "")
		expectStatus(t, rec.Code, http.StatusInternalServerError, rec.Body.String())
	})
}

func TestExportReportCSV(t *testing.T) {
	report := &ledgerv1.ReportSummaryResponse{
		From: "2025-09-01", To: "2025-09-30", Total: 1300.5, BudgetLimit: 2000, BudgetUsedPercent: 50.03,
		Categories: []*ledgerv1.CategorySummary{
			{Category: "еда", Total: 1000.5, Count: 2, Limit: 2000, BudgetUsedPercent: 50.03},
			{Category: "транспорт", Total: 300, Count: 1},
		},
	}
	s := newTestServerWith(&fakeLedger{report: report})
	rec := s.doCSV(t, http.MethodGet, "/api/reports/summary/export.csv?from=2025-09-01&to=2025-09-30", "", nil)
	expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	want := "category,total,count,limit,budget_used_percent\n" +
		"еда,1000.50,2,2000.00,50.03\n" +
		"транспорт,300.00,1,,\n" +
		"TOTAL,1300.50,3,2000.00,50.03\n"
	if rec.Body.String() != want {
		t.Errorf("получено:\n%s\nожидалось:\n%s", rec.Body.String(), want)
	}
	if rec.Header().Get("X-Cache") != "MISS" {
		t.Errorf("X-Cache = %q", rec.Header().Get("X-Cache"))
	}
}

func TestImportTransactionsCSV(t *testing.T) {
	file := []byte("date,amount,category\n2025-09-01,10,еда\n2025-09-02,abc,еда\n")
	summary := &ledgerv1.ImportTransactionsResponse{Total: 2, Accepted: 1, Rejected: 1,
		Errors: []*ledgerv1.ImportError{{Index: 1, Line: 3, Error: `сумма "abc" не является числом`}}}

	t.Run("тело text/csv", func(t *testing.T) {
		s := newTestServerWith(&fakeLedger{imp: summary})
		rec := s.doCSV(t, http.MethodPost, "/api/transactions/import?workers=2", "text/csv", file)
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `{"total":2,"accepted":1,"rejected":1,"errors":[{"line":3,"index":1,"error":"сумма \"abc\" не является числом"}]}`)
		expectRequest(t, s.ledger, &ledgerv1.ImportTransactionsCSVRequest{Content: file, Workers: 2})
	})

	t.Run("форма multipart, поле file", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "bank.csv")
		_, _ = fw.Write(file)
		_ = mw.Close()

		s := newTestServerWith(&fakeLedger{imp: summary})
		rec := s.doCSV(t, http.MethodPost, "/api/transactions/import", mw.FormDataContentType(), body.Bytes())
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectRequest(t, s.ledger, &ledgerv1.ImportTransactionsCSVRequest{Content: file})
	})

	bad := []struct {
		name, contentType string
		body              []byte
		status            int
		wantSubstr        string
	}{
		{"пустое тело", "text/csv", nil, http.StatusBadRequest, "файл пустой"},
		{"форма без file", "multipart/form-data; boundary=x", []byte("--x--\r\n"), http.StatusBadRequest, `поле \"file\"`},
		{"слишком большой", "text/csv", bytes.Repeat([]byte("a"), MaxCSVBytes+1), http.StatusRequestEntityTooLarge, "файл больше"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			rec := s.doCSV(t, http.MethodPost, "/api/transactions/import", c.contentType, c.body)
			expectStatus(t, rec.Code, c.status, rec.Body.String())
			if !strings.Contains(rec.Body.String(), c.wantSubstr) {
				t.Errorf("тело %s не содержит %q", rec.Body.String(), c.wantSubstr)
			}
			if s.ledger.callCount() != 0 {
				t.Error("некорректный запрос не должен доходить до Ledger")
			}
		})
	}

	t.Run("файл без колонок → 400 от Ledger", func(t *testing.T) {
		s := newTestServerWith(&fakeLedger{err: status.Error(codes.InvalidArgument, "некорректный CSV-файл: в заголовке нет обязательных колонок")})
		rec := s.doCSV(t, http.MethodPost, "/api/transactions/import", "text/csv", []byte("a,b\n1,2\n"))
		expectStatus(t, rec.Code, http.StatusBadRequest, rec.Body.String())
	})
}

func TestDocs(t *testing.T) {
	router := NewRouter(testHandler(&fakeLedger{}), nil, DefaultRequestTimeout)
	rec := rawRequest(t, router, http.MethodGet, "/openapi.yaml", "")
	if !strings.HasPrefix(rec.Body.String(), "openapi: 3.0.3") || !strings.Contains(rec.Header().Get("Content-Type"), "yaml") {
		t.Errorf("спецификация: %q %q", rec.Header().Get("Content-Type"), rec.Body.String()[:40])
	}
	// Все маршруты API описаны в спецификации.
	for _, p := range []string{"/api/auth/register:", "/api/auth/login:", "/api/transactions:", "/api/transactions/bulk:",
		"/api/transactions/import:", "/api/transactions/export.csv:", "/api/budgets:", "/api/reports/summary:",
		"/api/reports/summary/export.csv:"} {
		if !strings.Contains(rec.Body.String(), "\n  "+p) {
			t.Errorf("в openapi.yaml нет пути %s", p)
		}
	}
	rec = rawRequest(t, router, http.MethodGet, "/docs", "")
	if !strings.Contains(rec.Body.String(), "SwaggerUIBundle") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Error("GET /docs должен отдавать Swagger UI")
	}
}

// Импорт получает свой таймаут (IMPORT_TIMEOUT), остальные маршруты — REQUEST_TIMEOUT.
func TestImportTimeout(t *testing.T) {
	f := &fakeLedger{block: true}
	s := &testServer{ledger: f, router: NewRouter(testHandler(f), nil, 20*time.Millisecond, WithImportTimeout(60*time.Millisecond))}

	start := time.Now()
	rec := s.doCSV(t, http.MethodPost, "/api/transactions/import", "text/csv", []byte("date,amount,category\n2025-09-01,1,a\n"))
	expectStatus(t, rec.Code, StatusTimeout, rec.Body.String())
	if !strings.Contains(rec.Body.String(), "таймаут 60ms") || time.Since(start) < 60*time.Millisecond {
		t.Errorf("импорт должен прерываться по IMPORT_TIMEOUT (60ms): %s за %s", rec.Body.String(), time.Since(start))
	}

	rec = s.doCSV(t, http.MethodGet, "/api/budgets", "", nil)
	expectStatus(t, rec.Code, StatusTimeout, rec.Body.String())
	if !strings.Contains(rec.Body.String(), "таймаут 20ms") {
		t.Errorf("обычный маршрут — по REQUEST_TIMEOUT (20ms): %s", rec.Body.String())
	}
}
