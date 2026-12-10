package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	ledgerv1 "gateway/ledger/v1"
)

func TestReportSummaryAPI(t *testing.T) {
	report := &ledgerv1.ReportSummaryResponse{
		From: "2025-09-01", To: "2025-09-30", Total: 1300.5,
		Totals: map[string]float64{"еда": 1000.5, "транспорт": 300},
		Categories: []*ledgerv1.CategorySummary{
			{Category: "еда", Total: 1000.5, Count: 2},
			{Category: "транспорт", Total: 300, Count: 1},
		},
	}

	t.Run("ok", func(t *testing.T) {
		s := newTestServerWith(&fakeLedger{report: report})
		rec := s.do(t, http.MethodGet, "/api/reports/summary?from=2025-09-01&to=2025-09-30", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectRequest(t, s.ledger, &ledgerv1.ReportSummaryRequest{From: "2025-09-01", To: "2025-09-30"})
		// from, to, total и categories с count; totals наружу не отдаётся. Бюджетов нет —
		// у категорий нет limit и budget_used_percent, итоги по бюджету нулевые.
		expectBody(t, rec, `{"from":"2025-09-01","to":"2025-09-30","total":1300.5,"categories":[`+
			`{"category":"еда","total":1000.5,"count":2},{"category":"транспорт","total":300,"count":1}],`+
			`"budget_limit":0,"budget_spent":0,"budget_used_percent":0}`)
	})

	t.Run("budget_percent", func(t *testing.T) {
		withBudget := &ledgerv1.ReportSummaryResponse{
			From: "2025-09-01", To: "2025-09-30", Total: 1300.5,
			BudgetLimit: 2000, BudgetSpent: 1000.5, BudgetUsedPercent: 50.03,
			Categories: []*ledgerv1.CategorySummary{
				{Category: "еда", Total: 1000.5, Count: 2, Limit: 2000, BudgetUsedPercent: 50.03},
				{Category: "транспорт", Total: 300, Count: 1},
			},
		}
		rec := newTestServerWith(&fakeLedger{report: withBudget}).do(t, http.MethodGet, "/api/reports/summary", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `{"from":"2025-09-01","to":"2025-09-30","total":1300.5,"categories":[`+
			`{"category":"еда","total":1000.5,"count":2,"limit":2000,"budget_used_percent":50.03},`+
			`{"category":"транспорт","total":300,"count":1}],`+
			`"budget_limit":2000,"budget_spent":1000.5,"budget_used_percent":50.03}`)
	})

	t.Run("x_cache", func(t *testing.T) {
		for _, c := range []struct {
			fromCache bool
			want      string
		}{{true, "HIT"}, {false, "MISS"}} {
			r := &ledgerv1.ReportSummaryResponse{From: "2025-09-01", To: "2025-09-30", FromCache: c.fromCache}
			rec := newTestServerWith(&fakeLedger{report: r}).do(t, http.MethodGet, "/api/reports/summary", "")
			if got := rec.Header().Get("X-Cache"); got != c.want {
				t.Errorf("from_cache=%v: X-Cache = %q, ожидался %q", c.fromCache, got, c.want)
			}
			expectBody(t, rec, `{"from":"2025-09-01","to":"2025-09-30","total":0,"categories":[],`+
				`"budget_limit":0,"budget_spent":0,"budget_used_percent":0}`)
		}
	})

	t.Run("default_period_is_current_month", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/reports/summary", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		now := time.Now()
		expectRequest(t, s.ledger, &ledgerv1.ReportSummaryRequest{From: now.Format("2006-01") + "-01", To: now.Format(dateLayout)})
	})

	badCases := []struct{ name, query, wantSubstr string }{
		{"bad_from", "from=01.09.2025", `параметр "from"`},
		{"bad_to", "to=2025-13-01", `параметр "to"`},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodGet, "/api/reports/summary?"+c.query, ""), http.StatusBadRequest, c.wantSubstr)
			if s.ledger.callCount() != 0 {
				t.Error("некорректный запрос не должен доходить до Ledger")
			}
		})
	}

	// Начало позже конца проверяет Ledger: INVALID_ARGUMENT → 400.
	t.Run("from_after_to", func(t *testing.T) {
		f := &fakeLedger{err: status.Error(codes.InvalidArgument, "начало периода не может быть позже конца: 2025-09-30 — 2025-09-01")}
		rec := newTestServerWith(f).do(t, http.MethodGet, "/api/reports/summary?from=2025-09-30&to=2025-09-01", "")
		expectError(t, rec, http.StatusBadRequest, "начало периода не может быть позже конца")
	})

	t.Run("method_not_allowed", func(t *testing.T) {
		s := newTestServer(t)
		expectError(t, s.do(t, http.MethodPost, "/api/reports/summary", "{}"), http.StatusMethodNotAllowed, "")
	})
}

func TestParseReportPeriod(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 27, 15, 30, 0, 0, time.UTC)

	cases := []struct {
		name, query, from, to string
		wantErr               bool
	}{
		{"defaults", "", "2026-11-01", "2026-11-27", false},
		{"only_from", "from=2026-01-15", "2026-01-15", "2026-11-27", false},
		{"only_to", "to=2026-11-10", "2026-11-01", "2026-11-10", false},
		{"both", "from=2025-01-01&to=2025-12-31", "2025-01-01", "2025-12-31", false},
		{"spaces", "from=+2025-01-01+", "2025-01-01", "2026-11-27", false},
		{"bad", "from=yesterday", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			q, _ := url.ParseQuery(c.query)
			from, to, err := parseReportPeriod(q, now)
			if (err != nil) != c.wantErr {
				t.Fatalf("ошибка %v, ожидалась: %v", err, c.wantErr)
			}
			if !c.wantErr && (from.Format(dateLayout) != c.from || to.Format(dateLayout) != c.to) {
				t.Errorf("период %s — %s, ожидался %s — %s", from.Format(dateLayout), to.Format(dateLayout), c.from, c.to)
			}
		})
	}
}
