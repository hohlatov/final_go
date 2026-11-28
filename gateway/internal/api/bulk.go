package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"ledger/pkg/ledger"
)

// MaxBulkItems — сколько транзакций можно прислать в одном пакете.
const MaxBulkItems = 10000

// bulkCreateTransactions — POST /api/transactions/bulk?workers=N.
//
// Тело — JSON-массив транзакций в формате POST /api/transactions. Элементы
// импортирует сервис Ledger пулом из N воркеров. Отклонённые элементы не
// прерывают импорт: ответ 200 со сводкой {total, accepted, rejected, errors}.
// Если импорт прерван таймаутом или отменой запроса — 504 и JSON с ошибкой,
// в которой указан частичный результат.
func (h *Handler) bulkCreateTransactions(w http.ResponseWriter, r *http.Request) {
	workers, err := parseWorkers(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var reqs []CreateTransactionRequest
	if err := decodeJSONArray(w, r, &reqs); err != nil {
		writeError(w, err.status, err.msg)
		return
	}
	switch {
	case len(reqs) == 0:
		writeError(w, http.StatusBadRequest, "массив транзакций пуст")
		return
	case len(reqs) > MaxBulkItems:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("в одном запросе не больше %d транзакций, получено %d", MaxBulkItems, len(reqs)))
		return
	}

	// Элементы с неверной датой отклоняются ещё в HTTP-слое (как в одиночном POST),
	// остальные уходят в сервис. origin[i] — индекс i-го переданного элемента в запросе.
	txs := make([]ledger.Transaction, 0, len(reqs))
	origin := make([]int, 0, len(reqs))
	var preRejected []BulkImportError
	for i, req := range reqs {
		tx, err := req.ToDomain()
		if err != nil {
			preRejected = append(preRejected, BulkImportError{Index: i, Error: err.Error()})
			continue
		}
		txs = append(txs, tx)
		origin = append(origin, i)
	}

	summary, err := h.svc.ImportTransactions(r.Context(), txs, workers)
	resp := NewBulkImportResponse(len(reqs), summary, origin, preRejected)
	if err != nil {
		if isCanceled(r, err) {
			log.Printf("пакетный импорт прерван: %v", err)
			writeError(w, StatusTimeout, fmt.Sprintf(
				"%s; импорт прерван: принято %d, отклонено %d, не обработано %d из %d (принятые транзакции сохранены)",
				timeoutMessage(r), resp.Accepted, resp.Rejected, int64(resp.Total)-resp.Accepted-resp.Rejected, resp.Total))
			return
		}
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// parseWorkers читает ?workers=N: целое от 1 до MaxImportWorkers,
// по умолчанию ledger.DefaultImportWorkers.
func parseWorkers(q url.Values) (int, error) {
	v := strings.TrimSpace(q.Get("workers"))
	if v == "" {
		return ledger.DefaultImportWorkers, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > ledger.MaxImportWorkers {
		return 0, fmt.Errorf("параметр \"workers\": ожидается целое число от 1 до %d, получено %q", ledger.MaxImportWorkers, v)
	}
	return n, nil
}

// NewBulkImportResponse собирает ответ из сводки сервиса и отказов HTTP-слоя.
// Индексы сервиса относятся к переданному ему срезу и переводятся в индексы
// запроса через origin.
func NewBulkImportResponse(total int, s ledger.ImportSummary, origin []int, preRejected []BulkImportError) BulkImportResponse {
	resp := BulkImportResponse{
		Total:    total,
		Accepted: s.Accepted,
		Rejected: s.Rejected + int64(len(preRejected)),
		Errors:   make([]BulkImportError, 0, len(s.Errors)+len(preRejected)),
	}
	resp.Errors = append(resp.Errors, preRejected...)
	for _, e := range s.Errors {
		idx := e.Index
		if idx >= 0 && idx < len(origin) {
			idx = origin[idx]
		}
		resp.Errors = append(resp.Errors, BulkImportError{Index: idx, Error: importErrorMessage(e.Err)})
	}
	sort.Slice(resp.Errors, func(i, j int) bool { return resp.Errors[i].Index < resp.Errors[j].Index })
	return resp
}

// importErrorMessage — текст отказа для клиента, по тем же правилам, что и
// у одиночного POST: детали превышения бюджета и внутренние ошибки — только в лог.
func importErrorMessage(err error) string {
	var ve *ledger.ValidationError
	switch {
	case errors.As(err, &ve):
		return err.Error()
	case errors.Is(err, ledger.ErrBudgetExceeded):
		log.Printf("транзакция из пакета отклонена: %v", err)
		return ledger.ErrBudgetExceeded.Error()
	default:
		log.Printf("внутренняя ошибка при импорте элемента: %v", err)
		return "internal server error"
	}
}
