package grpcserver

import (
	"bytes"
	"context"
	"errors"
	"sort"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"ledger/internal/csvio"
	"ledger/internal/domain"
	ledgerv1 "ledger/ledger/v1"
)

// ImportTransactionsCSV — импорт CSV-файла (например, выгрузки из банка).
//
//  1. csvio разбирает файл: строки, которые нельзя прочитать (нет даты, сумма
//     не число), сразу попадают в ошибки с номером строки;
//  2. остальные строки уходят в тот же пул воркеров, что и JSON-импорт
//     (ДЗ 10): валидация домена, правило бюджета, запись в БД;
//  3. ошибки сервиса переводятся из индекса пакета обратно в номер строки.
//
// Файл, который не подходит целиком (пустой, нет обязательных колонок), —
// INVALID_ARGUMENT. Отклонённые строки не прерывают импорт.
func (s *Server) ImportTransactionsCSV(ctx context.Context, req *ledgerv1.ImportTransactionsCSVRequest) (*ledgerv1.ImportTransactionsResponse, error) {
	rows, rowErrs, err := csvio.ReadTransactions(bytes.NewReader(req.GetContent()))
	if err != nil {
		if errors.Is(err, csvio.ErrFormat) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, s.toStatus(ctx, err)
	}

	total := len(rows) + len(rowErrs)
	resp := &ledgerv1.ImportTransactionsResponse{
		Total:  int32(total),
		Errors: make([]*ledgerv1.ImportError, 0, len(rowErrs)),
	}
	// Index — порядковый номер строки данных в файле (с нуля), Line — номер строки файла.
	lineIndex := lineIndexes(rows, rowErrs)
	for _, re := range rowErrs {
		resp.Errors = append(resp.Errors, &ledgerv1.ImportError{
			Index: int32(lineIndex[re.Line]), Line: int32(re.Line), Error: re.Err,
		})
	}

	txs := make([]domain.Transaction, len(rows))
	for i, r := range rows {
		txs[i] = r.Tx
	}
	summary, err := s.svc.ImportTransactions(ctx, txs, int(req.GetWorkers()))
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}

	resp.Accepted = summary.Accepted
	resp.Rejected = summary.Rejected + int64(len(rowErrs))
	for _, e := range summary.Errors {
		line := 0
		if e.Index >= 0 && e.Index < len(rows) {
			line = rows[e.Index].Line
		}
		resp.Errors = append(resp.Errors, &ledgerv1.ImportError{
			Index: int32(lineIndex[line]), Line: int32(line), Error: s.importErrorMessage(e.Err),
		})
	}
	sort.Slice(resp.Errors, func(i, j int) bool { return resp.Errors[i].Line < resp.Errors[j].Line })
	s.log.Printf("ledger: импорт CSV: строк данных %d, принято %d, отклонено %d", total, resp.Accepted, resp.Rejected)
	return resp, nil
}

// lineIndexes сопоставляет номеру строки файла порядковый номер строки данных.
func lineIndexes(rows []csvio.Row, rowErrs []csvio.RowError) map[int]int {
	lines := make([]int, 0, len(rows)+len(rowErrs))
	for _, r := range rows {
		lines = append(lines, r.Line)
	}
	for _, e := range rowErrs {
		lines = append(lines, e.Line)
	}
	sort.Ints(lines)
	idx := make(map[int]int, len(lines))
	for i, l := range lines {
		idx[l] = i
	}
	return idx
}

// ExportTransactionsCSV выгружает транзакции за период в CSV
// (id,date,amount,category,description; новые первыми).
func (s *Server) ExportTransactionsCSV(ctx context.Context, req *ledgerv1.ExportTransactionsRequest) (*ledgerv1.CsvFile, error) {
	from, to, err := exportPeriodFromProto(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	txs, err := s.svc.ListTransactionsInPeriod(ctx, from, to)
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	var buf bytes.Buffer
	if err := csvio.WriteTransactions(&buf, txs); err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return &ledgerv1.CsvFile{Content: buf.Bytes(), Rows: int32(len(txs))}, nil
}
