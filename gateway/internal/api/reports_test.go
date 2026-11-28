package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestReportSummaryAPI(t *testing.T) {
	seed := func(t *testing.T, s *testServer) {
		t.Helper()
		for _, body := range []string{
			`{"amount":450,"category":"еда","date":"2025-09-10"}`,
			`{"amount":550.5,"category":"Еда","date":"2025-09-20"}`,
			`{"amount":300,"category":"транспорт","date":"2025-09-15"}`,
			`{"amount":999,"category":"еда","date":"2025-10-01"}`,
		} {
			rec := s.do(t, http.MethodPost, "/api/transactions", body)
			expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		}
	}

	t.Run("ok", func(t *testing.T) {
		s := newTestServer(t)
		seed(t, s)
		rec := s.do(t, http.MethodGet, "/api/reports/summary?from=2025-09-01&to=2025-09-30", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())

		got := strings.TrimSpace(rec.Body.String())
		want := `{"from":"2025-09-01","to":"2025-09-30","total":1300.5,"categories":[` +
			`{"category":"еда","total":1000.5,"count":2},{"category":"транспорт","total":300,"count":1}]}`
		if got != want {
			t.Errorf("тело\n  %s\nожидалось\n  %s", got, want)
		}
		if xc := rec.Header().Get("X-Cache"); xc != "MISS" && xc != "HIT" {
			t.Errorf("X-Cache = %q", xc)
		}
	})

	t.Run("default_period_is_current_month", func(t *testing.T) {
		s := newTestServer(t)
		rec := s.do(t, http.MethodGet, "/api/reports/summary", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		got := decode[ReportSummaryResponse](t, rec.Body.Bytes())

		now := time.Now()
		if got.From != now.Format("2006-01")+"-01" || got.To != now.Format(dateLayout) {
			t.Errorf("период %s — %s", got.From, got.To)
		}
		if got.Categories == nil || len(got.Categories) != 0 || got.Total != 0 {
			t.Errorf("пустой отчёт: %+v (categories должен быть [])", got)
		}
	})

	badCases := []struct{ name, query, wantSubstr string }{
		{"bad_from", "from=01.09.2025", `параметр "from"`},
		{"bad_to", "to=2025-13-01", `параметр "to"`},
		{"from_after_to", "from=2025-09-30&to=2025-09-01", "начало периода не может быть позже конца"},
	}
	for _, c := range badCases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			expectError(t, s.do(t, http.MethodGet, "/api/reports/summary?"+c.query, ""), http.StatusBadRequest, c.wantSubstr)
		})
	}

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
