// Package api — HTTP-слой Gateway: DTO, обработчики, маршруты и middleware.
// Бизнес-логика находится в отдельном процессе Ledger: обработчики вызывают
// его по gRPC через клиент ledgerv1.LedgerServiceClient, переданный в NewHandler.
package api

import (
	"net/http"
	"time"
)

// NewRouter собирает все маршруты обработчиков h и подключает к ним middleware.
// ready отвечает на GET /ready (nil — всегда готов); requestTimeout — таймаут
// обработки каждого запроса (middleware Timeout), значение ≤ 0 заменяется на
// DefaultRequestTimeout.
//
//	GET  /ping              — процесс жив (liveness)
//	GET  /ready             — готов принимать трафик: Ledger отвечает, остановка не началась (readiness)
//	POST /api/transactions  — создать транзакцию
//	GET  /api/transactions  — список транзакций
//	POST /api/transactions/bulk?workers=N — пакетный импорт (пул воркеров в Ledger)
//	POST /api/budgets       — создать или обновить бюджет
//	GET  /api/budgets       — список бюджетов
//	GET  /api/reports/summary?from=&to= — расходы по категориям за период (считаются параллельно в Ledger)
func NewRouter(h *Handler, ready *Readiness, requestTimeout time.Duration) http.Handler {
	if ready == nil {
		ready = NewReadiness(nil)
	}
	if requestTimeout <= 0 {
		requestTimeout = DefaultRequestTimeout
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /ping", ping)
	mux.HandleFunc("/ping", methodNotAllowed(http.MethodGet))
	mux.Handle("GET /ready", ready)
	mux.HandleFunc("/ready", methodNotAllowed(http.MethodGet))

	// Маршруты API под префиксом /api.
	mux.HandleFunc("POST /api/transactions", h.createTransaction)
	mux.HandleFunc("GET /api/transactions", h.listTransactions)
	mux.HandleFunc("/api/transactions", methodNotAllowed(http.MethodGet, http.MethodPost))

	mux.HandleFunc("POST /api/transactions/bulk", h.bulkCreateTransactions)
	mux.HandleFunc("/api/transactions/bulk", methodNotAllowed(http.MethodPost))

	mux.HandleFunc("POST /api/budgets", h.setBudget)
	mux.HandleFunc("GET /api/budgets", h.listBudgets)
	mux.HandleFunc("/api/budgets", methodNotAllowed(http.MethodGet, http.MethodPost))

	mux.HandleFunc("GET /api/reports/summary", h.reportSummary)
	mux.HandleFunc("/api/reports/summary", methodNotAllowed(http.MethodGet))

	// Всё остальное — 404 в JSON-формате.
	mux.HandleFunc("/", notFound)

	// Timeout — внутренний: Logging видит итоговый статус, в том числе 504.
	return Chain(mux, Logging, Recover, JSONContentType, Timeout(requestTimeout))
}
