package api

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"ledger/pkg/ledger"
)

// Handler — HTTP-обработчики API. Бизнес-логику они не содержат: разбирают
// запрос в DTO, вызывают метод сервиса Ledger и превращают результат или
// ошибку в HTTP-ответ. Сервис передаётся через конструктор, поэтому
// обработчики не знают, где и как хранятся данные.
type Handler struct {
	svc ledger.Service
}

// NewHandler создаёт обработчики поверх сервиса Ledger.
func NewHandler(svc ledger.Service) *Handler {
	if svc == nil {
		panic("api.NewHandler: сервис не передан")
	}
	return &Handler{svc: svc}
}

// createTransaction — POST /api/transactions.
func (h *Handler) createTransaction(w http.ResponseWriter, r *http.Request) {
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

	created, err := h.svc.AddTransaction(r.Context(), tx)
	if err != nil {
		serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, NewTransactionResponse(created))
}

// listTransactions — GET /api/transactions.
func (h *Handler) listTransactions(w http.ResponseWriter, r *http.Request) {
	txs, err := h.svc.ListTransactions(r.Context())
	if err != nil {
		serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewTransactionResponses(txs))
}

// setBudget — POST /api/budgets: создаёт бюджет или обновляет лимит.
func (h *Handler) setBudget(w http.ResponseWriter, r *http.Request) {
	var req CreateBudgetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}

	// Сервис возвращает бюджет таким, каким он сохранён (с нормализованной категорией).
	saved, err := h.svc.SetBudget(r.Context(), req.ToDomain())
	if err != nil {
		serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, NewBudgetResponse(saved))
}

// listBudgets — GET /api/budgets.
func (h *Handler) listBudgets(w http.ResponseWriter, r *http.Request) {
	budgets, err := h.svc.ListBudgets(r.Context())
	if err != nil {
		serviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewBudgetResponses(budgets))
}

// reportSummary — GET /api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД.
// Параметры необязательны: по умолчанию с 1-го числа текущего месяца по сегодня.
// Заголовок X-Cache показывает, взят ли отчёт из кеша (HIT) или посчитан в БД (MISS).
func (h *Handler) reportSummary(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseReportPeriod(r.URL.Query(), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	report, err := h.svc.GetReportSummary(r.Context(), from, to)
	if err != nil {
		serviceError(w, r, err)
		return
	}
	if report.FromCache {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
	writeJSON(w, http.StatusOK, NewReportSummaryResponse(report))
}

// serviceError переводит ошибку сервиса в HTTP-ответ:
//   - таймаут или отмена запроса (ctx.Done) → 504 {"error":"превышено время обработки запроса (таймаут 2s)"};
//   - ошибка валидации или неверный период → 400 с текстом ошибки;
//   - превышение бюджета → 409 {"error":"budget exceeded"}, подробности — в лог;
//   - всё остальное (например, БД недоступна) → 500 без внутренних деталей.
func serviceError(w http.ResponseWriter, r *http.Request, err error) {
	var ve *ledger.ValidationError
	switch {
	case isCanceled(r, err):
		log.Printf("запрос %s %s прерван: %v", r.Method, r.URL.Path, err)
		writeTimeout(w, r)
	case errors.As(err, &ve), errors.Is(err, ledger.ErrInvalidPeriod):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ledger.ErrBudgetExceeded):
		log.Printf("транзакция отклонена: %v", err)
		writeError(w, http.StatusConflict, ledger.ErrBudgetExceeded.Error())
	default:
		internalError(w, err)
	}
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
