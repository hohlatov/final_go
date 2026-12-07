package api

import (
	"context"
	"log"
	"net/http"
	"sync/atomic"
	"time"
)

// ReadyCheckTimeout — сколько ждать ответа зависимостей в GET /ready.
const ReadyCheckTimeout = time.Second

// Readiness отвечает на GET /ready — готов ли Gateway принимать трафик.
//
// В отличие от /ping (жив ли процесс), /ready учитывает зависимости и остановку:
//   - 503, если началась корректная остановка (SetShuttingDown): балансировщик
//     или оркестратор перестают слать новые запросы, пока активные дорабатывают;
//   - 503, если проверка зависимостей (Ledger по gRPC health) не прошла;
//   - иначе 200 {"status":"ready"}.
type Readiness struct {
	check    func(ctx context.Context) error // nil — зависимостей нет
	stopping atomic.Bool
}

// NewReadiness создаёт проверку готовности. check вызывается на каждый /ready
// с таймаутом ReadyCheckTimeout.
func NewReadiness(check func(ctx context.Context) error) *Readiness {
	return &Readiness{check: check}
}

// SetShuttingDown переводит /ready в 503: сервис останавливается.
func (rd *Readiness) SetShuttingDown() { rd.stopping.Store(true) }

func (rd *Readiness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rd.stopping.Load() {
		writeError(w, http.StatusServiceUnavailable, "сервис останавливается")
		return
	}
	if rd.check != nil {
		ctx, cancel := context.WithTimeout(r.Context(), ReadyCheckTimeout)
		defer cancel()
		if err := rd.check(ctx); err != nil {
			log.Printf("не готов: %v", err)
			writeError(w, http.StatusServiceUnavailable, "не готов: "+err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
