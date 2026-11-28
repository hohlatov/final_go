// Package api — HTTP-слой Gateway: DTO, обработчики, маршруты и middleware.
// Бизнес-логика находится в Ledger: обработчики работают с интерфейсом
// ledger.Service, который передаётся в NewHandler.
package api

import (
	"net/http"
	"time"
)

// NewRouter собирает все маршруты обработчиков h и подключает к ним middleware.
// requestTimeout — таймаут обработки каждого запроса (middleware Timeout);
// значение ≤ 0 заменяется на DefaultRequestTimeout.
//
//	GET  /ping              — проверка доступности
//	POST /api/transactions  — создать транзакцию
//	GET  /api/transactions  — список транзакций
//	POST /api/transactions/bulk?workers=N — пакетный импорт (пул воркеров в Ledger)
//	POST /api/budgets       — создать или обновить бюджет
//	GET  /api/budgets       — список бюджетов
//	GET  /api/reports/summary?from=&to= — расходы по категориям за период (считаются параллельно)
func NewRouter(h *Handler, requestTimeout time.Duration) http.Handler {
	if requestTimeout <= 0 {
		requestTimeout = DefaultRequestTimeout
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /ping", ping)
	mux.HandleFunc("/ping", methodNotAllowed(http.MethodGet))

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
