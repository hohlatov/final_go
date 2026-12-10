package grpcserver

import (
	"fmt"
	"strings"
	"time"

	"ledger/internal/domain"
	ledgerv1 "ledger/ledger/v1"
)

// parseDate разбирает дату ГГГГ-ММ-ДД. field — имя поля для текста ошибки,
// например `поле "date"` или `параметр "from"`.
func parseDate(field, v string) (time.Time, error) {
	d, err := time.Parse(domain.DateLayout, strings.TrimSpace(v))
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: ожидается дата в формате ГГГГ-ММ-ДД, получено %q", field, v)
	}
	return d, nil
}

// transactionFromProto переводит запрос в доменную транзакцию. Ошибка — только
// неверный формат даты; остальные поля проверяет сервис (domain.Validate).
// Пустая дата остаётся нулевой: сервис подставит сегодняшнюю.
func transactionFromProto(req *ledgerv1.CreateTransactionRequest) (domain.Transaction, error) {
	tx := domain.Transaction{
		Amount:      req.GetAmount(),
		Category:    req.GetCategory(),
		Description: req.GetDescription(),
	}
	if strings.TrimSpace(req.GetDate()) == "" {
		return tx, nil
	}
	d, err := parseDate(`поле "date"`, req.GetDate())
	if err != nil {
		return domain.Transaction{}, err
	}
	tx.Date = d
	return tx, nil
}

func transactionToProto(tx domain.Transaction) *ledgerv1.Transaction {
	return &ledgerv1.Transaction{
		Id:          int64(tx.ID),
		Amount:      tx.Amount,
		Category:    tx.Category,
		Description: tx.Description,
		Date:        tx.Date.Format(domain.DateLayout),
	}
}

func budgetFromProto(req *ledgerv1.CreateBudgetRequest) domain.Budget {
	return domain.Budget{Category: req.GetCategory(), Limit: req.GetLimit()}
}

func budgetToProto(b domain.Budget) *ledgerv1.Budget {
	return &ledgerv1.Budget{Category: b.Category, Limit: b.Limit}
}

// reportPeriodFromProto читает период отчёта. Пустые границы — как в HTTP API:
// from — 1-е число текущего месяца, to — сегодня.
func reportPeriodFromProto(req *ledgerv1.ReportSummaryRequest, now time.Time) (from, to time.Time, err error) {
	from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	for _, p := range []struct {
		name, value string
		dst         *time.Time
	}{{"from", req.GetFrom(), &from}, {"to", req.GetTo(), &to}} {
		if strings.TrimSpace(p.value) == "" {
			continue
		}
		if *p.dst, err = parseDate(fmt.Sprintf("параметр %q", p.name), p.value); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	return from, to, nil
}

func reportToProto(r domain.ReportSummary) *ledgerv1.ReportSummaryResponse {
	resp := &ledgerv1.ReportSummaryResponse{
		Totals:     make(map[string]float64, len(r.Categories)),
		From:       r.From,
		To:         r.To,
		Total:      r.Total,
		Categories: make([]*ledgerv1.CategorySummary, 0, len(r.Categories)),
		FromCache:  r.FromCache,

		BudgetLimit:       r.BudgetLimit,
		BudgetSpent:       r.BudgetSpent,
		BudgetUsedPercent: r.BudgetUsedPercent,
	}
	for _, c := range r.Categories {
		resp.Totals[c.Category] = c.Total
		resp.Categories = append(resp.Categories, &ledgerv1.CategorySummary{
			Category: c.Category, Total: c.Total, Count: int64(c.Count),
			Limit: c.Limit, BudgetUsedPercent: c.BudgetUsedPercent,
		})
	}
	return resp
}

// exportPeriodFromProto читает период выгрузки: пустая граница — без ограничения
// (нулевое time.Time).
func exportPeriodFromProto(req *ledgerv1.ExportTransactionsRequest) (from, to time.Time, err error) {
	for _, p := range []struct {
		name, value string
		dst         *time.Time
	}{{"from", req.GetFrom(), &from}, {"to", req.GetTo(), &to}} {
		if strings.TrimSpace(p.value) == "" {
			continue
		}
		if *p.dst, err = parseDate(fmt.Sprintf("параметр %q", p.name), p.value); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	return from, to, nil
}
