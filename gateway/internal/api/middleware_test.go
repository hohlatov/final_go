package api

// Unit-тесты middleware. Они не используют ledger, поэтому параллельные.

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// logMu сериализует тесты, которые подменяют вывод глобального логгера.
var logMu sync.Mutex

// captureLog перенаправляет стандартный логгер в буфер на время fn.
func captureLog(fn func()) string {
	logMu.Lock()
	defer logMu.Unlock()

	var buf bytes.Buffer
	prev, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(prev)
		log.SetFlags(prevFlags)
	}()

	fn()
	return buf.String()
}

func TestLoggingMiddleware(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		path    string
		want    string // регулярное выражение для строки лога
	}{
		{"implicit_200", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) },
			http.MethodGet, "/api/budgets", `^GET /api/budgets -> 200 \(\d+(\.\d+)?(ns|µs|ms|s)\)\n$`},
		{"explicit_201", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
			http.MethodPost, "/api/transactions", `^POST /api/transactions -> 201 \(`},
		{"first_status_wins", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			w.WriteHeader(http.StatusOK) // игнорируется net/http, не должно попасть в лог
		}, http.MethodPost, "/x", `-> 409 \(`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out := captureLog(func() {
				Logging(c.handler).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(c.method, c.path, nil))
			})
			if !regexp.MustCompile(c.want).MatchString(out) {
				t.Errorf("строка лога %q не соответствует %q", out, c.want)
			}
		})
	}
}

func TestJSONContentTypeMiddleware(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	JSONContentType(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if ct := rec.Header().Get("Content-Type"); ct != contentTypeJSON {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("panic_to_500", func(t *testing.T) {
		t.Parallel()
		h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
			Recover, JSONContentType)
		rec := httptest.NewRecorder()

		out := captureLog(func() { h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil)) })

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("статус %d, ожидался 500", rec.Code)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"internal server error"}` {
			t.Errorf("тело %s", got)
		}
		if !strings.Contains(out, "panic: boom") {
			t.Errorf("паника не залогирована: %q", out)
		}
	})

	t.Run("abort_handler_is_repanicked", func(t *testing.T) {
		t.Parallel()
		defer func() {
			if p := recover(); p != http.ErrAbortHandler {
				t.Errorf("ожидалась паника http.ErrAbortHandler, получено %v", p)
			}
		}()
		Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })).
			ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	})
}

func TestChainOrder(t *testing.T) {
	t.Parallel()
	var order []string
	mw := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { order = append(order, "handler") }),
		mw("A"), mw("B"))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if got := strings.Join(order, ","); got != "A,B,handler" {
		t.Errorf("порядок %s, ожидался A,B,handler", got)
	}
}

func TestWriteJSONEncodeFailure(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	captureLog(func() { writeJSON(rec, http.StatusOK, map[string]any{"bad": make(chan int)}) })

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("статус %d, ожидался 500", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"internal server error"}` {
		t.Errorf("тело %s", got)
	}
}
