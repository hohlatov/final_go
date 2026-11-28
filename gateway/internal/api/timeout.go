package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// DefaultRequestTimeout — таймаут обработки одного запроса по умолчанию.
// Меняется переменной окружения REQUEST_TIMEOUT (см. RequestTimeoutFromEnv).
const DefaultRequestTimeout = 2 * time.Second

// StatusTimeout — код ответа, когда обработка не уложилась в таймаут
// или запрос был отменён: 504 Gateway Timeout.
const StatusTimeout = http.StatusGatewayTimeout

type timeoutKey struct{}

// Timeout создаёт для каждого запроса контекст с таймаутом d и передаёт его
// дальше через r.WithContext. Обработчики и сервис Ledger получают этот ctx
// (r.Context()), поэтому по истечении таймаута прерываются и запросы к БД.
//
// Ответ 504 пишет обработчик, получив от сервиса ошибку отмены (см. serviceError).
// Если обработчик завершился, ничего не записав, а время вышло, 504 пишет сам middleware.
func Timeout(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			ctx = context.WithValue(ctx, timeoutKey{}, d)

			tw := &writeTracker{ResponseWriter: w}
			next.ServeHTTP(tw, r.WithContext(ctx))

			if !tw.wrote && ctx.Err() != nil {
				writeTimeout(tw, r.WithContext(ctx))
			}
		})
	}
}

// RequestTimeoutFromEnv читает REQUEST_TIMEOUT в формате time.ParseDuration
// (например, 2s, 500ms, 50ms). Пустое значение — DefaultRequestTimeout.
func RequestTimeoutFromEnv() (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv("REQUEST_TIMEOUT"))
	if v == "" {
		return DefaultRequestTimeout, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("REQUEST_TIMEOUT должна быть положительной длительностью, например 2s или 500ms, получено %q", v)
	}
	return d, nil
}

// isCanceled — запрос завершён по таймауту или отменён клиентом.
func isCanceled(r *http.Request, err error) bool {
	return r.Context().Err() != nil ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// writeTimeout отвечает 504 с понятным сообщением об отмене.
func writeTimeout(w http.ResponseWriter, r *http.Request) {
	writeError(w, StatusTimeout, timeoutMessage(r))
}

// timeoutMessage объясняет, почему запрос прерван: таймаут или отмена клиентом.
func timeoutMessage(r *http.Request) string {
	if !errors.Is(r.Context().Err(), context.DeadlineExceeded) {
		return "запрос отменён до завершения обработки"
	}
	msg := "превышено время обработки запроса"
	if d, ok := r.Context().Value(timeoutKey{}).(time.Duration); ok {
		msg += " (таймаут " + d.String() + ")"
	}
	return msg
}

// writeTracker запоминает, начал ли обработчик ответ.
type writeTracker struct {
	http.ResponseWriter
	wrote bool
}

func (t *writeTracker) WriteHeader(code int) {
	t.wrote = true
	t.ResponseWriter.WriteHeader(code)
}

func (t *writeTracker) Write(b []byte) (int, error) {
	t.wrote = true
	return t.ResponseWriter.Write(b)
}

func (t *writeTracker) Unwrap() http.ResponseWriter { return t.ResponseWriter }
