package api

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/grpc/status"

	ledgerv1 "gateway/ledger/v1"
)

const (
	// MaxBulkItems — сколько транзакций можно прислать в одном пакете.
	MaxBulkItems = 10000
	// MaxImportWorkers — верхняя граница ?workers (Ledger тоже ограничивает пул 16 воркерами).
	MaxImportWorkers = 16
)

// bulkCreateTransactions — POST /api/transactions/bulk?workers=N → LedgerService.ImportTransactions.
//
// Тело — JSON-массив транзакций в формате POST /api/transactions. Весь пакет
// уходит в Ledger одним gRPC-вызовом; там его обрабатывает пул из N воркеров.
// Отклонённые элементы не прерывают импорт: ответ 200 со сводкой
// {total, accepted, rejected, errors}. Если импорт прерван таймаутом или
// отменой запроса — 504 (уже принятые транзакции остаются сохранёнными).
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

	in := &ledgerv1.ImportTransactionsRequest{
		Workers:      int32(workers),
		Transactions: make([]*ledgerv1.CreateTransactionRequest, 0, len(reqs)),
	}
	for _, req := range reqs {
		in.Transactions = append(in.Transactions, req.ToProto())
	}

	resp, err := h.ledger.ImportTransactions(r.Context(), in)
	if err != nil {
		if isTimeout(r, status.Convert(err)) {
			log.Printf("пакетный импорт прерван: %v", err)
			writeError(w, StatusTimeout, timeoutMessage(r)+
				"; импорт прерван, уже принятые транзакции сохранены (проверьте GET /api/transactions)")
			return
		}
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewBulkImportResponse(resp))
}

// parseWorkers читает ?workers=N: целое от 1 до MaxImportWorkers.
// Без параметра возвращает 0 — тогда Ledger берёт значение по умолчанию (4).
func parseWorkers(q url.Values) (int, error) {
	v := strings.TrimSpace(q.Get("workers"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > MaxImportWorkers {
		return 0, fmt.Errorf("параметр \"workers\": ожидается целое число от 1 до %d, получено %q", MaxImportWorkers, v)
	}
	return n, nil
}
