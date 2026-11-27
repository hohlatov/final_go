// Package api — HTTP-слой Gateway: DTO, обработчики, маршруты и middleware.
// Бизнес-логика находится в модуле ledger, сюда она импортируется как пакет.
package api

import "net/http"

// NewRouter собирает все маршруты и подключает к ним middleware.
//
//	GET  /ping              — проверка доступности
//	POST /api/transactions  — создать транзакцию
//	GET  /api/transactions  — список транзакций
//	POST /api/budgets       — создать или обновить бюджет
//	GET  /api/budgets       — список бюджетов
//	GET  /api/reports/summary?from=&to= — расходы по категориям за период (кеш Redis)
func NewRouter() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /ping", ping)
	mux.HandleFunc("/ping", methodNotAllowed(http.MethodGet))

	// Маршруты API под префиксом /api.
	mux.HandleFunc("POST /api/transactions", createTransaction)
	mux.HandleFunc("GET /api/transactions", listTransactions)
	mux.HandleFunc("/api/transactions", methodNotAllowed(http.MethodGet, http.MethodPost))

	mux.HandleFunc("POST /api/budgets", setBudget)
	mux.HandleFunc("GET /api/budgets", listBudgets)
	mux.HandleFunc("/api/budgets", methodNotAllowed(http.MethodGet, http.MethodPost))

	mux.HandleFunc("GET /api/reports/summary", reportSummary)
	mux.HandleFunc("/api/reports/summary", methodNotAllowed(http.MethodGet))

	// Всё остальное — 404 в JSON-формате.
	mux.HandleFunc("/", notFound)

	return Chain(mux, Logging, Recover, JSONContentType)
}
