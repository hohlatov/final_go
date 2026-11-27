package api

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"ledger/pkg/ledger"
)

// createTransaction — POST /api/transactions.
func createTransaction(w http.ResponseWriter, r *http.Request) {
	var req CreateTransactionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}

	tx, err := req.ToDomain()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := tx.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	created, err := ledger.CreateTransaction(tx)
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, NewTransactionResponse(created))
	case errors.Is(err, ledger.ErrBudgetExceeded):
		log.Printf("транзакция отклонена: %v", err) // подробности — в лог сервера
		writeError(w, http.StatusConflict, ledger.ErrBudgetExceeded.Error())
	default:
		internalError(w, err)
	}
}

// listTransactions — GET /api/transactions.
func listTransactions(w http.ResponseWriter, _ *http.Request) {
	txs, err := ledger.ListTransactions()
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, NewTransactionResponses(txs))
}

// setBudget — POST /api/budgets: создаёт бюджет или обновляет лимит.
func setBudget(w http.ResponseWriter, r *http.Request) {
	var req CreateBudgetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}

	b := req.ToDomain()
	if err := b.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := ledger.SetBudget(b); err != nil {
		internalError(w, err)
		return
	}

	// Возвращаем бюджет таким, каким он сохранён (с нормализованной категорией).
	saved, ok, err := ledger.GetBudget(b.Category)
	if err != nil {
		internalError(w, err)
		return
	}
	if !ok {
		saved = b
	}
	writeJSON(w, http.StatusCreated, NewBudgetResponse(saved))
}

// listBudgets — GET /api/budgets.
func listBudgets(w http.ResponseWriter, _ *http.Request) {
	budgets, err := ledger.ListBudgets()
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, NewBudgetResponses(budgets))
}

// reportSummary — GET /api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД.
// Параметры необязательны: по умолчанию с 1-го числа текущего месяца по сегодня.
// Заголовок X-Cache показывает, взят ли отчёт из Redis (HIT) или посчитан в БД (MISS).
func reportSummary(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseReportPeriod(r.URL.Query(), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	report, err := ledger.GetReportSummary(r.Context(), from, to)
	switch {
	case errors.Is(err, ledger.ErrInvalidPeriod):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		internalError(w, err)
		return
	}

	if report.FromCache {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
	writeJSON(w, http.StatusOK, NewReportSummaryResponse(report))
}

// ping — GET /ping: проверка, что сервер жив.
func ping(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"message": "pong"})
}

// notFound отвечает 404 в едином JSON-формате (вместо текстового ответа net/http).
func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "маршрут "+r.URL.Path+" не найден")
}

// methodNotAllowed отвечает 405 с заголовком Allow в едином JSON-формате.
func methodNotAllowed(allowed ...string) http.HandlerFunc {
	allow := strings.Join(allowed, ", ")
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "метод "+r.Method+" не поддерживается, допустимо: "+allow)
	}
}

// internalError логирует настоящую причину и отдаёт клиенту общее сообщение,
// чтобы не раскрывать внутренние детали.
func internalError(w http.ResponseWriter, err error) {
	log.Printf("внутренняя ошибка: %v", err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
