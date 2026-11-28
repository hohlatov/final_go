package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"ledger/internal/domain"
)

// GetReportSummary возвращает сумму расходов по категориям за период.
//
// Сначала отчёт ищется в кеше. Если он найден, это cache hit. Если нет
// (cache miss), отчёт считается в хранилище, сохраняется в кеш и возвращается.
// Если кеш недоступен или не подключён, отчёт просто считается в хранилище.
func (s *ledger) GetReportSummary(ctx context.Context, from, to time.Time) (domain.ReportSummary, error) {
	from, to = toDate(from), toDate(to)
	period := from.Format(domain.DateLayout) + " — " + to.Format(domain.DateLayout)
	if from.After(to) {
		return domain.ReportSummary{}, fmt.Errorf("%w: %s", domain.ErrInvalidPeriod, period)
	}

	if s.reports != nil {
		cached, hit, err := s.reports.GetReport(ctx, from, to)
		switch {
		case err != nil:
			log.Printf("ledger: ошибка чтения кеша отчёта %s, считаем в БД: %v", period, err)
		case hit:
			log.Printf("ledger: отчёт за %s: cache hit", period)
			cached.FromCache = true
			return cached, nil
		}
	}

	categories, err := s.expenses.SummaryByCategory(ctx, from, to)
	if err != nil {
		return domain.ReportSummary{}, err
	}
	report := domain.ReportSummary{
		From:       from.Format(domain.DateLayout),
		To:         to.Format(domain.DateLayout),
		Categories: categories,
	}
	for _, c := range categories {
		report.Total += c.Total
	}
	report.Total = roundCents(report.Total)

	if s.reports != nil {
		if err := s.reports.SetReport(ctx, from, to, report); err != nil {
			log.Printf("ledger: не удалось записать кеш отчёта %s: %v", period, err)
		} else {
			log.Printf("ledger: отчёт за %s: cache miss, посчитан в БД и сохранён в кеш", period)
		}
	}
	return report, nil
}
