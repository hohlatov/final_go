// Package grpcserver — транспортный слой Ledger: gRPC-сервер LedgerService (ДЗ 12).
//
// Сервер не содержит бизнес-логики. Каждый метод:
//
//  1. переводит сообщение protobuf в доменную сущность (даты ГГГГ-ММ-ДД → time.Time);
//  2. вызывает метод service.Service (валидация, правило бюджета, БД, отчёт, импорт);
//  3. переводит результат в protobuf, а доменную ошибку — в статус gRPC (см. errors.go).
//
// Файлы пакета:
//   - server.go  — реализация ledgerv1.LedgerServiceServer;
//   - convert.go — преобразования protobuf ↔ домен;
//   - errors.go  — доменные ошибки → коды gRPC;
//   - run.go     — конфигурация из env, запуск, health-сервис, корректная остановка.
package grpcserver

import (
	"context"
	"log"
	"sort"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"ledger/internal/domain"
	"ledger/internal/service"
	ledgerv1 "ledger/ledger/v1"
)

// Server реализует ledgerv1.LedgerServiceServer поверх сервиса Ledger.
type Server struct {
	ledgerv1.UnimplementedLedgerServiceServer

	svc service.Service
	log *log.Logger
	now func() time.Time // «сегодня» для периода отчёта по умолчанию
}

// Проверка на этапе компиляции: Server удовлетворяет сгенерированному интерфейсу.
var _ ledgerv1.LedgerServiceServer = (*Server)(nil)

// New создаёт сервер поверх сервиса бизнес-логики.
func New(svc service.Service) *Server {
	if svc == nil {
		panic("grpcserver.New: сервис не передан")
	}
	return &Server{svc: svc, log: log.Default(), now: time.Now}
}

// AddTransaction: валидация → правило бюджета → вставка в БД → сохранённая транзакция.
func (s *Server) AddTransaction(ctx context.Context, req *ledgerv1.CreateTransactionRequest) (*ledgerv1.Transaction, error) {
	tx, err := transactionFromProto(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	saved, err := s.svc.AddTransaction(ctx, tx)
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return transactionToProto(saved), nil
}

// ListTransactions возвращает все транзакции из БД, новые первыми.
func (s *Server) ListTransactions(ctx context.Context, _ *emptypb.Empty) (*ledgerv1.ListTransactionsResponse, error) {
	txs, err := s.svc.ListTransactions(ctx)
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	resp := &ledgerv1.ListTransactionsResponse{Transactions: make([]*ledgerv1.Transaction, 0, len(txs))}
	for _, tx := range txs {
		resp.Transactions = append(resp.Transactions, transactionToProto(tx))
	}
	return resp, nil
}

// SetBudget создаёт бюджет или обновляет лимит и возвращает сохранённый бюджет.
func (s *Server) SetBudget(ctx context.Context, req *ledgerv1.CreateBudgetRequest) (*ledgerv1.Budget, error) {
	saved, err := s.svc.SetBudget(ctx, budgetFromProto(req))
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return budgetToProto(saved), nil
}

// ListBudgets возвращает все бюджеты по алфавиту категорий.
func (s *Server) ListBudgets(ctx context.Context, _ *emptypb.Empty) (*ledgerv1.ListBudgetsResponse, error) {
	budgets, err := s.svc.ListBudgets(ctx)
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	resp := &ledgerv1.ListBudgetsResponse{Budgets: make([]*ledgerv1.Budget, 0, len(budgets))}
	for _, b := range budgets {
		resp.Budgets = append(resp.Budgets, budgetToProto(b))
	}
	return resp, nil
}

// GetReportSummary — конкурентный расчёт сумм по категориям (ДЗ 9) с кешем Redis.
func (s *Server) GetReportSummary(ctx context.Context, req *ledgerv1.ReportSummaryRequest) (*ledgerv1.ReportSummaryResponse, error) {
	from, to, err := reportPeriodFromProto(req, s.now())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	report, err := s.svc.GetReportSummary(ctx, from, to)
	if err != nil {
		return nil, s.toStatus(ctx, err)
	}
	return reportToProto(report), nil
}

// ImportTransactions — пакетный импорт пулом воркеров (ДЗ 10).
//
// Элементы с неверной датой отклоняются сразу, остальные уходят в сервис.
// Индексы ошибок сервиса относятся к переданному ему срезу, поэтому через
// origin они переводятся обратно в индексы запроса.
func (s *Server) ImportTransactions(ctx context.Context, req *ledgerv1.ImportTransactionsRequest) (*ledgerv1.ImportTransactionsResponse, error) {
	items := req.GetTransactions()
	resp := &ledgerv1.ImportTransactionsResponse{Total: int32(len(items)), Errors: []*ledgerv1.ImportError{}}

	txs := make([]domain.Transaction, 0, len(items))
	origin := make([]int, 0, len(items)) // origin[i] — индекс txs[i] в запросе
	for i, item := range items {
		tx, err := transactionFromProto(item)
		if err != nil {
			resp.Errors = append(resp.Errors, &ledgerv1.ImportError{Index: int32(i), Error: err.Error()})
			continue
		}
		txs = append(txs, tx)
		origin = append(origin, i)
	}

	summary, err := s.svc.ImportTransactions(ctx, txs, int(req.GetWorkers()))
	if err != nil {
		// Прерванный импорт: принятые транзакции уже сохранены, клиент получает
		// DEADLINE_EXCEEDED / CANCELED, частичный итог пишется в лог сервисом.
		return nil, s.toStatus(ctx, err)
	}

	resp.Accepted = summary.Accepted
	resp.Rejected = summary.Rejected + int64(len(resp.Errors))
	for _, e := range summary.Errors {
		idx := e.Index
		if idx >= 0 && idx < len(origin) {
			idx = origin[idx]
		}
		resp.Errors = append(resp.Errors, &ledgerv1.ImportError{Index: int32(idx), Error: s.importErrorMessage(e.Err)})
	}
	sort.Slice(resp.Errors, func(i, j int) bool { return resp.Errors[i].Index < resp.Errors[j].Index })
	return resp, nil
}
