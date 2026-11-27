package ledger

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// ReportCacheTTL — время жизни отчёта в Redis.
const ReportCacheTTL = 30 * time.Second

// ErrInvalidPeriod — начало периода позже конца.
var ErrInvalidPeriod = errors.New("начало периода не может быть позже конца")

// CategorySummary — итог по одной категории за период.
type CategorySummary struct {
	Category string  `json:"category"`
	Total    float64 `json:"total"`
	Count    int     `json:"count"`
}

// ReportSummary — отчёт о расходах за период [From, To] включительно.
type ReportSummary struct {
	From       string            `json:"from"` // ГГГГ-ММ-ДД
	To         string            `json:"to"`   // ГГГГ-ММ-ДД
	Total      float64           `json:"total"`
	Categories []CategorySummary `json:"categories"`

	// FromCache — true, если отчёт взят из Redis (cache hit). В кеш не сохраняется.
	FromCache bool `json:"-"`
}

// ReportCacheKey — ключ отчёта в Redis: report:summary:<from>:<to>.
func ReportCacheKey(from, to time.Time) string {
	return fmt.Sprintf("report:summary:%s:%s", from.Format(dateLayout), to.Format(dateLayout))
}

// GetReportSummary возвращает сумму расходов по категориям за период.
//
// Сначала отчёт ищется в Redis по ключу report:summary:<from>:<to>. Если он найден,
// это cache hit. Если нет (cache miss), отчёт считается в БД через
// SUM(amount) GROUP BY category, сохраняется в Redis на ReportCacheTTL и возвращается.
// Если Redis недоступен, отчёт просто считается в БД.
func GetReportSummary(ctx context.Context, from, to time.Time) (ReportSummary, error) {
	from, to = toDate(from), toDate(to)
	if from.After(to) {
		return ReportSummary{}, fmt.Errorf("%w: %s > %s", ErrInvalidPeriod, from.Format(dateLayout), to.Format(dateLayout))
	}
	key := ReportCacheKey(from, to)

	c := getCache()
	if c != nil {
		var cached ReportSummary
		hit, err := c.GetJSON(ctx, key, &cached)
		switch {
		case err != nil:
			log.Printf("ledger: ошибка чтения кеша %s, считаем в БД: %v", key, err)
		case hit:
			log.Printf("ledger: отчёт %s — cache hit", key)
			cached.FromCache = true
			return cached, nil
		}
	}

	categories, err := getStore().summarize(ctx, from, to)
	if err != nil {
		return ReportSummary{}, err
	}
	report := ReportSummary{
		From:       from.Format(dateLayout),
		To:         to.Format(dateLayout),
		Categories: categories,
	}
	for _, s := range categories {
		report.Total += s.Total
	}
	report.Total = roundCents(report.Total)

	if c != nil {
		if err := c.SetJSON(ctx, key, report, ReportCacheTTL); err != nil {
			log.Printf("ledger: не удалось записать кеш %s: %v", key, err)
		} else {
			log.Printf("ledger: отчёт %s — cache miss, посчитан в БД и сохранён на %s", key, ReportCacheTTL)
		}
	}
	return report, nil
}
