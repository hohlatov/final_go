package api

// fakeLedger — подменный gRPC-клиент Ledger (реализует ledgerv1.LedgerServiceClient).
//
// Gateway больше не содержит бизнес-логики, поэтому его тесты проверяют
// перевод HTTP ↔ gRPC: какой запрос ушёл в Ledger, как ответ превратился в JSON
// и как код статуса gRPC превратился в HTTP-статус. Поведение самого Ledger
// (валидация, бюджет, отчёт, импорт) проверяют тесты ledger/internal/grpcserver.

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	ledgerv1 "gateway/ledger/v1"
)

type fakeLedger struct {
	err   error // если не nil, его возвращают все методы
	block bool  // ждать ctx.Done() и вернуть статус, как настоящий клиент gRPC

	txs     []*ledgerv1.Transaction
	budgets []*ledgerv1.Budget
	report  *ledgerv1.ReportSummaryResponse
	imp     *ledgerv1.ImportTransactionsResponse
	csv     *ledgerv1.CsvFile

	mu     sync.Mutex
	calls  []string      // имена вызванных методов
	last   proto.Message // последний запрос
	lastMD metadata.MD   // исходящие метаданные последнего вызова
}

var _ ledgerv1.LedgerServiceClient = (*fakeLedger)(nil)

// call записывает вызов и решает, вернуть ли ошибку.
func (f *fakeLedger) call(ctx context.Context, method string, req proto.Message) error {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	f.last = req
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	f.mu.Unlock()

	if f.block {
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	}
	return f.err
}

func (f *fakeLedger) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeLedger) lastRequest() proto.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// AddTransaction возвращает транзакцию из запроса с ID 1 (пустая дата — сегодня).
func (f *fakeLedger) AddTransaction(ctx context.Context, in *ledgerv1.CreateTransactionRequest, _ ...grpc.CallOption) (*ledgerv1.Transaction, error) {
	if err := f.call(ctx, "AddTransaction", in); err != nil {
		return nil, err
	}
	date := in.GetDate()
	if date == "" {
		date = time.Now().Format(dateLayout)
	}
	return &ledgerv1.Transaction{Id: 1, Amount: in.GetAmount(), Category: in.GetCategory(), Description: in.GetDescription(), Date: date}, nil
}

func (f *fakeLedger) ListTransactions(ctx context.Context, in *emptypb.Empty, _ ...grpc.CallOption) (*ledgerv1.ListTransactionsResponse, error) {
	if err := f.call(ctx, "ListTransactions", in); err != nil {
		return nil, err
	}
	return &ledgerv1.ListTransactionsResponse{Transactions: f.txs}, nil
}

// SetBudget возвращает бюджет из запроса.
func (f *fakeLedger) SetBudget(ctx context.Context, in *ledgerv1.CreateBudgetRequest, _ ...grpc.CallOption) (*ledgerv1.Budget, error) {
	if err := f.call(ctx, "SetBudget", in); err != nil {
		return nil, err
	}
	return &ledgerv1.Budget{Category: in.GetCategory(), Limit: in.GetLimit()}, nil
}

func (f *fakeLedger) ListBudgets(ctx context.Context, in *emptypb.Empty, _ ...grpc.CallOption) (*ledgerv1.ListBudgetsResponse, error) {
	if err := f.call(ctx, "ListBudgets", in); err != nil {
		return nil, err
	}
	return &ledgerv1.ListBudgetsResponse{Budgets: f.budgets}, nil
}

// GetReportSummary возвращает f.report или пустой отчёт за запрошенный период.
func (f *fakeLedger) GetReportSummary(ctx context.Context, in *ledgerv1.ReportSummaryRequest, _ ...grpc.CallOption) (*ledgerv1.ReportSummaryResponse, error) {
	if err := f.call(ctx, "GetReportSummary", in); err != nil {
		return nil, err
	}
	if f.report != nil {
		return f.report, nil
	}
	return &ledgerv1.ReportSummaryResponse{From: in.GetFrom(), To: in.GetTo()}, nil
}

// ImportTransactions возвращает f.imp или сводку «всё принято».
func (f *fakeLedger) ImportTransactions(ctx context.Context, in *ledgerv1.ImportTransactionsRequest, _ ...grpc.CallOption) (*ledgerv1.ImportTransactionsResponse, error) {
	if err := f.call(ctx, "ImportTransactions", in); err != nil {
		return nil, err
	}
	if f.imp != nil {
		return f.imp, nil
	}
	n := len(in.GetTransactions())
	return &ledgerv1.ImportTransactionsResponse{Total: int32(n), Accepted: int64(n)}, nil
}

// ImportTransactionsCSV возвращает f.imp или сводку «принята одна строка».
func (f *fakeLedger) ImportTransactionsCSV(ctx context.Context, in *ledgerv1.ImportTransactionsCSVRequest, _ ...grpc.CallOption) (*ledgerv1.ImportTransactionsResponse, error) {
	if err := f.call(ctx, "ImportTransactionsCSV", in); err != nil {
		return nil, err
	}
	if f.imp != nil {
		return f.imp, nil
	}
	return &ledgerv1.ImportTransactionsResponse{Total: 1, Accepted: 1}, nil
}

// ExportTransactionsCSV возвращает f.csv или файл из одного заголовка.
func (f *fakeLedger) ExportTransactionsCSV(ctx context.Context, in *ledgerv1.ExportTransactionsRequest, _ ...grpc.CallOption) (*ledgerv1.CsvFile, error) {
	if err := f.call(ctx, "ExportTransactionsCSV", in); err != nil {
		return nil, err
	}
	if f.csv != nil {
		return f.csv, nil
	}
	return &ledgerv1.CsvFile{Content: []byte("id,date,amount,category,description\n")}, nil
}
