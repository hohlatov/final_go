package api

import (
	"log"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	authv1 "gateway/auth/v1"
	ledgerv1 "gateway/ledger/v1"
)

// Handler — HTTP-обработчики API. Бизнес-логики в них нет: обработчик
// разбирает запрос в DTO, формирует gRPC-запрос к Ledger, вызывает его с
// контекстом запроса (в нём дедлайн от middleware Timeout) и превращает ответ
// или статус gRPC в HTTP-ответ.
type Handler struct {
	ledger ledgerv1.LedgerServiceClient
	auth   authv1.AuthServiceClient
	tokens TokenVerifier
}

// NewHandler создаёт обработчики поверх gRPC-клиентов Ledger и Auth.
// tokens проверяет JWT на защищённых маршрутах. Все аргументы обязательны.
func NewHandler(ledger ledgerv1.LedgerServiceClient, auth authv1.AuthServiceClient, tokens TokenVerifier) *Handler {
	if ledger == nil || auth == nil || tokens == nil {
		panic("api.NewHandler: клиенты Ledger, Auth и проверка токенов обязательны")
	}
	return &Handler{ledger: ledger, auth: auth, tokens: tokens}
}

// createTransaction — POST /api/transactions → LedgerService.AddTransaction.
func (h *Handler) createTransaction(w http.ResponseWriter, r *http.Request) {
	var req CreateTransactionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}

	created, err := h.ledger.AddTransaction(r.Context(), req.ToProto())
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, NewTransactionResponse(created))
}

// listTransactions — GET /api/transactions → LedgerService.ListTransactions.
func (h *Handler) listTransactions(w http.ResponseWriter, r *http.Request) {
	resp, err := h.ledger.ListTransactions(r.Context(), &emptypb.Empty{})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewTransactionResponses(resp.GetTransactions()))
}

// setBudget — POST /api/budgets → LedgerService.SetBudget: создаёт бюджет или обновляет лимит.
func (h *Handler) setBudget(w http.ResponseWriter, r *http.Request) {
	var req CreateBudgetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}

	// Ledger возвращает бюджет таким, каким он сохранён (с нормализованной категорией).
	saved, err := h.ledger.SetBudget(r.Context(), req.ToProto())
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, NewBudgetResponse(saved))
}

// listBudgets — GET /api/budgets → LedgerService.ListBudgets.
func (h *Handler) listBudgets(w http.ResponseWriter, r *http.Request) {
	resp, err := h.ledger.ListBudgets(r.Context(), &emptypb.Empty{})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewBudgetResponses(resp.GetBudgets()))
}

// reportSummary — GET /api/reports/summary?from=ГГГГ-ММ-ДД&to=ГГГГ-ММ-ДД → LedgerService.GetReportSummary.
// Параметры необязательны: по умолчанию с 1-го числа текущего месяца по сегодня.
// Заголовок X-Cache показывает, взят ли отчёт из кеша (HIT) или посчитан в БД (MISS).
func (h *Handler) reportSummary(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseReportPeriod(r.URL.Query(), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	report, err := h.ledger.GetReportSummary(r.Context(), &ledgerv1.ReportSummaryRequest{
		From: from.Format(dateLayout),
		To:   to.Format(dateLayout),
	})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	setCacheHeader(w, report)
	writeJSON(w, http.StatusOK, NewReportSummaryResponse(report))
}

// setCacheHeader — X-Cache: HIT, если Ledger взял отчёт из Redis, иначе MISS.
func setCacheHeader(w http.ResponseWriter, report *ledgerv1.ReportSummaryResponse) {
	if report.GetFromCache() {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
}

// grpcError переводит ошибку вызова Ledger в HTTP-ответ по коду статуса gRPC:
//   - DEADLINE_EXCEEDED, CANCELED (или истёк ctx запроса) → 504 {"error":"превышено время обработки запроса (таймаут 2s)"};
//   - INVALID_ARGUMENT → 400 с текстом ошибки от Ledger;
//   - FAILED_PRECONDITION, ABORTED («budget exceeded») → 409 {"error":"budget exceeded"}, подробности — в лог;
//   - ALREADY_EXISTS (логин занят, Auth) → 409 с текстом ошибки;
//   - UNAUTHENTICATED (неверный логин или пароль, Auth) → 401 с текстом ошибки;
//   - всё остальное (INTERNAL, UNAVAILABLE — Ledger недоступен и т. д.) → 500 без внутренних деталей.
func grpcError(w http.ResponseWriter, r *http.Request, err error) {
	st := status.Convert(err)
	switch {
	case isTimeout(r, st):
		log.Printf("запрос %s %s прерван: %v", r.Method, r.URL.Path, err)
		writeTimeout(w, r)
	case st.Code() == codes.InvalidArgument:
		writeError(w, http.StatusBadRequest, st.Message())
	case st.Code() == codes.FailedPrecondition, st.Code() == codes.Aborted:
		log.Printf("транзакция отклонена: %s", st.Message())
		writeError(w, http.StatusConflict, msgBudgetExceeded)
	case st.Code() == codes.AlreadyExists:
		writeError(w, http.StatusConflict, st.Message())
	case st.Code() == codes.Unauthenticated:
		writeError(w, http.StatusUnauthorized, st.Message())
	default:
		internalError(w, err)
	}
}

// msgBudgetExceeded — ответ 409, как в прежних версиях API.
const msgBudgetExceeded = "budget exceeded"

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
