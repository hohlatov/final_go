package api

// Тесты таймаута запроса (ДЗ 9): middleware Timeout, ответ 504 и настройка
// REQUEST_TIMEOUT.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ledger/pkg/ledger"
)

func TestRequestTimeoutFromEnv(t *testing.T) {
	cases := []struct {
		env     string
		want    time.Duration
		wantErr bool
	}{
		{"", DefaultRequestTimeout, false},
		{"500ms", 500 * time.Millisecond, false},
		{" 5s ", 5 * time.Second, false},
		{"2", 0, true}, // без единиц измерения
		{"0s", 0, true},
		{"-1s", 0, true},
		{"быстро", 0, true},
	}
	for _, c := range cases {
		t.Run(c.env, func(t *testing.T) {
			t.Setenv("REQUEST_TIMEOUT", c.env)
			got, err := RequestTimeoutFromEnv()
			if (err != nil) != c.wantErr || got != c.want {
				t.Errorf("REQUEST_TIMEOUT=%q: %v, %v; ожидалось %v, ошибка=%v", c.env, got, err, c.want, c.wantErr)
			}
		})
	}
}

func TestTimeoutMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("sets_deadline", func(t *testing.T) {
		t.Parallel()
		var left time.Duration
		h := Timeout(2 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deadline, ok := r.Context().Deadline()
			if !ok {
				t.Error("у контекста запроса нет дедлайна")
			}
			left = time.Until(deadline)
			writeJSON(w, http.StatusOK, map[string]string{})
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK || left <= time.Second || left > 2*time.Second {
			t.Errorf("статус %d, до дедлайна %s", rec.Code, left)
		}
	})

	// Обработчик дождался ctx.Done() и ничего не записал — 504 пишет middleware.
	t.Run("fallback_504", func(t *testing.T) {
		t.Parallel()
		h := Timeout(50 * time.Millisecond)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusGatewayTimeout || time.Since(start) > time.Second {
			t.Errorf("статус %d за %s, ожидался 504 примерно через 50ms", rec.Code, time.Since(start))
		}
		if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"превышено время обработки запроса (таймаут 50ms)"}` {
			t.Errorf("тело %s", got)
		}
	})

	// Ответ, записанный до таймаута, не меняется.
	t.Run("fast_handler_untouched", func(t *testing.T) {
		t.Parallel()
		h := Timeout(time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusCreated, map[string]string{"ok": "1"})
			time.Sleep(5 * time.Millisecond) // таймаут истёк уже после ответа
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"ok"`) {
			t.Errorf("ответ изменён: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("client_canceled", func(t *testing.T) {
		t.Parallel()
		h := Timeout(time.Minute)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
		if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "запрос отменён") {
			t.Errorf("отмена клиентом: %d %s", rec.Code, rec.Body.String())
		}
	})
}

// blockingService считает отчёт «вечно», пока не отменён ctx, — как долгий запрос к БД.
type blockingService struct {
	ledger.Service
	returned chan struct{}
}

func (b blockingService) GetReportSummary(ctx context.Context, _, _ time.Time) (ledger.ReportSummary, error) {
	defer close(b.returned)
	<-ctx.Done()
	return ledger.ReportSummary{}, ctx.Err()
}

// Через весь роутер: таймаут доходит до сервиса, сервис прерывается, клиент получает 504.
// Роутер пишет в глобальный логгер, поэтому эти тесты не параллельные.
func TestReportTimeoutThroughRouter(t *testing.T) {
	svc := blockingService{returned: make(chan struct{})}
	router := NewRouter(NewHandler(svc), 50*time.Millisecond)

	rec := httptest.NewRecorder()
	start := time.Now()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/reports/summary?from=2025-09-01&to=2025-09-30", nil))

	expectError(t, rec, http.StatusGatewayTimeout, "превышено время обработки запроса (таймаут 50ms)")
	if ct := rec.Header().Get("Content-Type"); ct != contentTypeJSON {
		t.Errorf("Content-Type = %q", ct)
	}
	if time.Since(start) > time.Second {
		t.Errorf("ответ через %s, ожидалось около 50ms", time.Since(start))
	}
	select {
	case <-svc.returned: // метод сервиса завершился — ничего не висит
	default:
		t.Error("метод сервиса всё ещё работает после ответа")
	}
}

// С настоящим сервисом в памяти: при истёкшем ctx хранилище не трогается.
func TestTimeoutWithInMemoryService(t *testing.T) {
	svc := ledger.NewInMemory()
	slow := newTestServerWith(svc)
	slow.router = NewRouter(NewHandler(svc), time.Nanosecond)

	expectError(t, slow.do(t, http.MethodPost, "/api/budgets", `{"category":"еда","limit":5000}`), http.StatusGatewayTimeout, "таймаут 1ns")
	expectError(t, slow.do(t, http.MethodGet, "/api/transactions", ""), http.StatusGatewayTimeout, "превышено время")
	expectError(t, slow.do(t, http.MethodGet, "/api/reports/summary", ""), http.StatusGatewayTimeout, "превышено время")

	// С нормальным таймаутом тот же сервис работает, а бюджет из запроса с таймаутом не сохранился.
	normal := newTestServerWith(svc)
	if got := strings.TrimSpace(normal.do(t, http.MethodGet, "/api/budgets", "").Body.String()); got != "[]" {
		t.Errorf("бюджеты %s, ожидался []", got)
	}
	// Ошибки клиента проверяются раньше таймаута: битые даты — 400.
	expectError(t, slow.do(t, http.MethodGet, "/api/reports/summary?from=вчера", ""), http.StatusBadRequest, `параметр "from"`)
}
