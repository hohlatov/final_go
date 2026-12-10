package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestReady(t *testing.T) {
	serve := func(rd *Readiness) *testServer {
		f := &fakeLedger{}
		return &testServer{ledger: f, router: NewRouter(testHandler(f), rd, DefaultRequestTimeout)}
	}

	t.Run("ready", func(t *testing.T) {
		rec := serve(NewReadiness(func(context.Context) error { return nil })).do(t, http.MethodGet, "/ready", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
		expectBody(t, rec, `{"status":"ready"}`)
	})

	t.Run("nil_readiness_is_ready", func(t *testing.T) {
		rec := serve(nil).do(t, http.MethodGet, "/ready", "")
		expectStatus(t, rec.Code, http.StatusOK, rec.Body.String())
	})

	t.Run("ledger_not_ready", func(t *testing.T) {
		rd := NewReadiness(func(context.Context) error {
			return errors.New("Ledger ledger:50051 не готов: статус NOT_SERVING")
		})
		expectError(t, serve(rd).do(t, http.MethodGet, "/ready", ""), http.StatusServiceUnavailable, "NOT_SERVING")
	})

	// Проверка зависимостей ограничена ReadyCheckTimeout.
	t.Run("check_has_deadline", func(t *testing.T) {
		var left time.Duration
		rd := NewReadiness(func(ctx context.Context) error {
			d, _ := ctx.Deadline()
			left = time.Until(d)
			return nil
		})
		serve(rd).do(t, http.MethodGet, "/ready", "")
		if left <= 0 || left > ReadyCheckTimeout {
			t.Errorf("до дедлайна проверки %s, ожидалось не больше %s", left, ReadyCheckTimeout)
		}
	})

	// После SetShuttingDown — 503, даже если зависимости в порядке; /ping при этом жив.
	t.Run("shutting_down", func(t *testing.T) {
		rd := NewReadiness(func(context.Context) error { return nil })
		s := serve(rd)
		rd.SetShuttingDown()
		expectError(t, s.do(t, http.MethodGet, "/ready", ""), http.StatusServiceUnavailable, "сервис останавливается")
		expectStatus(t, s.do(t, http.MethodGet, "/ping", "").Code, http.StatusOK, "")
	})
}
