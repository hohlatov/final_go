package api

import (
	"context"
	"log"
	"net/http"
	"runtime/debug"
	"time"
)

const contentTypeJSON = "application/json; charset=utf-8"

// Middleware — обёртка над обработчиком.
type Middleware func(next http.Handler) http.Handler

// Chain применяет middleware так, что первый в списке оказывается внешним:
// Chain(h, A, B) == A(B(h)).
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// Logging логирует метод, путь, статус ответа и длительность обработки каждого запроса.
// Успешные GET /ready не логируются: их каждые несколько секунд делает healthcheck Docker.
func Logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		info := &requestLog{}

		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), requestLogKey{}, info)))

		if r.URL.Path == "/ready" && rec.status == http.StatusOK {
			return
		}
		if info.user != "" {
			log.Printf("%s %s -> %d (%s) user=%s", r.Method, r.URL.Path, rec.status, time.Since(start), info.user)
			return
		}
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, rec.status, time.Since(start))
	})
}

// requestLog — сведения о запросе, которые внутренние middleware передают в
// Logging через контекст (например, логин из JWT).
type requestLog struct{ user string }

type requestLogKey struct{}

// JSONContentType выставляет единый Content-Type для всех ответов сервера.
func JSONContentType(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentTypeJSON)
		next.ServeHTTP(w, r)
	})
}

// Recover превращает панику в обработчике в ответ 500, чтобы сервер не падал.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler { // штатное прерывание, его нужно пробросить дальше
					panic(p)
				}
				log.Printf("panic: %v\n%s", p, debug.Stack())
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusRecorder запоминает статус ответа для логирования.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	return r.ResponseWriter.Write(b)
}

// Unwrap даёт http.ResponseController доступ к исходному ResponseWriter.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
