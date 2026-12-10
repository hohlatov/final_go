// Package api — HTTP-слой Gateway: DTO, обработчики, маршруты и middleware.
// Бизнес-логика находится в отдельных процессах: Ledger (транзакции, бюджеты,
// отчёты, CSV) и Auth (пользователи, JWT). Обработчики вызывают их по gRPC.
package api

import (
	"net/http"
	"strings"
	"time"
)

// RouterOption — необязательная настройка роутера.
type RouterOption func(*routerConfig)

type routerConfig struct {
	importTimeout time.Duration
}

// WithImportTimeout задаёт таймаут для импорта (POST /api/transactions/bulk и
// /api/transactions/import): большой файл обрабатывается дольше обычного запроса.
// По умолчанию — тот же requestTimeout.
func WithImportTimeout(d time.Duration) RouterOption {
	return func(c *routerConfig) { c.importTimeout = d }
}

// NewRouter собирает все маршруты обработчиков h и подключает к ним middleware.
// ready отвечает на GET /ready (nil — всегда готов); requestTimeout — таймаут
// обработки каждого запроса (middleware Timeout), значение ≤ 0 заменяется на
// DefaultRequestTimeout.
//
// Публичные маршруты:
//
//	GET  /ping                — процесс жив (liveness)
//	GET  /ready               — Ledger и Auth отвечают, остановка не началась (readiness)
//	GET  /docs                — Swagger UI
//	GET  /openapi.yaml        — спецификация OpenAPI 3
//	POST /api/auth/register   — регистрация
//	POST /api/auth/login      — вход, выдаёт JWT
//
// Защищённые (заголовок Authorization: Bearer <JWT>, иначе 401):
//
//	POST /api/transactions                     — создать транзакцию (409 при превышении бюджета)
//	GET  /api/transactions                     — список транзакций
//	POST /api/transactions/bulk?workers=N      — пакетный импорт JSON (пул воркеров в Ledger)
//	POST /api/transactions/import?workers=N    — импорт CSV-файла
//	GET  /api/transactions/export.csv?from=&to= — выгрузка транзакций в CSV
//	POST /api/budgets                          — создать или обновить бюджет (upsert)
//	GET  /api/budgets                          — список бюджетов
//	GET  /api/reports/summary?from=&to=        — отчёт: траты по категориям, % бюджета, итог
//	GET  /api/reports/summary/export.csv?from=&to= — тот же отчёт в CSV
func NewRouter(h *Handler, ready *Readiness, requestTimeout time.Duration, opts ...RouterOption) http.Handler {
	if ready == nil {
		ready = NewReadiness(nil)
	}
	if requestTimeout <= 0 {
		requestTimeout = DefaultRequestTimeout
	}
	cfg := routerConfig{importTimeout: requestTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.importTimeout <= 0 {
		cfg.importTimeout = requestTimeout
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /ping", ping)
	mux.HandleFunc("/ping", methodNotAllowed(http.MethodGet))
	mux.Handle("GET /ready", ready)
	mux.HandleFunc("/ready", methodNotAllowed(http.MethodGet))
	mux.HandleFunc("GET /docs", swaggerUI)
	mux.HandleFunc("GET /openapi.yaml", openAPISpec)

	// Получение токена — без авторизации.
	mux.HandleFunc("POST /api/auth/register", h.register)
	mux.HandleFunc("/api/auth/register", methodNotAllowed(http.MethodPost))
	mux.HandleFunc("POST /api/auth/login", h.login)
	mux.HandleFunc("/api/auth/login", methodNotAllowed(http.MethodPost))

	// Прикладные маршруты — только с действительным JWT.
	protect := RequireAuth(h.tokens)
	api := func(pattern string, fn http.HandlerFunc) { mux.Handle(pattern, protect(fn)) }

	api("POST /api/transactions", h.createTransaction)
	api("GET /api/transactions", h.listTransactions)
	mux.HandleFunc("/api/transactions", methodNotAllowed(http.MethodGet, http.MethodPost))

	api("POST /api/transactions/bulk", h.bulkCreateTransactions)
	mux.HandleFunc("/api/transactions/bulk", methodNotAllowed(http.MethodPost))

	api("POST /api/transactions/import", h.importTransactionsCSV)
	mux.HandleFunc("/api/transactions/import", methodNotAllowed(http.MethodPost))

	api("GET /api/transactions/export.csv", h.exportTransactionsCSV)
	mux.HandleFunc("/api/transactions/export.csv", methodNotAllowed(http.MethodGet))

	api("POST /api/budgets", h.setBudget)
	api("GET /api/budgets", h.listBudgets)
	mux.HandleFunc("/api/budgets", methodNotAllowed(http.MethodGet, http.MethodPost))

	api("GET /api/reports/summary", h.reportSummary)
	mux.HandleFunc("/api/reports/summary", methodNotAllowed(http.MethodGet))

	api("GET /api/reports/summary/export.csv", h.exportReportCSV)
	mux.HandleFunc("/api/reports/summary/export.csv", methodNotAllowed(http.MethodGet))

	// Всё остальное — 404 в JSON-формате.
	mux.HandleFunc("/", notFound)

	// Импорт получает свой, более длинный таймаут; остальные — requestTimeout.
	normal, long := Timeout(requestTimeout)(mux), Timeout(cfg.importTimeout)(mux)
	timed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isImportPath(r.URL.Path) {
			long.ServeHTTP(w, r)
			return
		}
		normal.ServeHTTP(w, r)
	})

	// Timeout — внутренний: Logging видит итоговый статус, в том числе 504.
	return Chain(timed, Logging, Recover, JSONContentType)
}

func isImportPath(p string) bool {
	return p == "/api/transactions/bulk" || p == "/api/transactions/import" ||
		strings.HasPrefix(p, "/api/transactions/import/")
}
