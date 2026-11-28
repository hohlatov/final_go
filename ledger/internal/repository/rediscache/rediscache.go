// Package rediscache — кеширование поверх Redis для слоя хранения.
//
//   - ReportCache реализует domain.ReportCache: отчёты лежат по ключу
//     report:summary:<from>:<to>.
//   - BudgetRepository — декоратор domain.BudgetRepository: кеширует List
//     в budgets:all и сбрасывает ключ при Upsert. Сервис про этот кеш не знает.
//
// Пакет зависит от domain и internal/cache, но не от конкретной БД.
package rediscache

import (
	"context"
	"fmt"
	"log"
	"time"

	"ledger/internal/cache"
	"ledger/internal/domain"
)

// DefaultTTL — время жизни отчётов и списка бюджетов в Redis.
const DefaultTTL = 30 * time.Second

// BudgetsKey — ключ списка бюджетов.
const BudgetsKey = "budgets:all"

var (
	_ domain.ReportCache      = (*ReportCache)(nil)
	_ domain.BudgetRepository = (*BudgetRepository)(nil)
)

// ReportKey — ключ отчёта: report:summary:<from>:<to>.
func ReportKey(from, to time.Time) string {
	return fmt.Sprintf("report:summary:%s:%s", from.Format(domain.DateLayout), to.Format(domain.DateLayout))
}

// ReportCache хранит готовые отчёты в Redis с TTL.
type ReportCache struct {
	c   *cache.Cache
	ttl time.Duration
}

// NewReportCache создаёт кеш отчётов.
func NewReportCache(c *cache.Cache, ttl time.Duration) *ReportCache {
	return &ReportCache{c: c, ttl: ttl}
}

func (r *ReportCache) GetReport(ctx context.Context, from, to time.Time) (domain.ReportSummary, bool, error) {
	var report domain.ReportSummary
	hit, err := r.c.GetJSON(ctx, ReportKey(from, to), &report)
	if err != nil || !hit {
		return domain.ReportSummary{}, false, err
	}
	return report, true, nil
}

func (r *ReportCache) SetReport(ctx context.Context, from, to time.Time, report domain.ReportSummary) error {
	return r.c.SetJSON(ctx, ReportKey(from, to), report, r.ttl)
}

// BudgetRepository добавляет кеш списка бюджетов к любой реализации
// domain.BudgetRepository. Ошибки Redis не ломают работу: при них данные
// читаются из исходного репозитория.
type BudgetRepository struct {
	next domain.BudgetRepository
	c    *cache.Cache
	ttl  time.Duration
}

// NewBudgetRepository оборачивает next кешем.
func NewBudgetRepository(next domain.BudgetRepository, c *cache.Cache, ttl time.Duration) *BudgetRepository {
	return &BudgetRepository{next: next, c: c, ttl: ttl}
}

// Upsert записывает бюджет и удаляет budgets:all, чтобы новый лимит был виден сразу.
func (r *BudgetRepository) Upsert(ctx context.Context, b domain.Budget) error {
	if err := r.next.Upsert(ctx, b); err != nil {
		return err
	}
	if err := r.c.Del(ctx, BudgetsKey); err != nil {
		log.Printf("ledger: не удалось сбросить кеш %s: %v", BudgetsKey, err)
	}
	return nil
}

// GetByCategory не кешируется: он участвует в проверке лимита и должен
// видеть актуальные данные (и блокировку внутри транзакции).
func (r *BudgetRepository) GetByCategory(ctx context.Context, category string) (domain.Budget, bool, error) {
	return r.next.GetByCategory(ctx, category)
}

// List читает budgets:all, а при промахе берёт список из next и кладёт в кеш.
func (r *BudgetRepository) List(ctx context.Context) ([]domain.Budget, error) {
	var cached []domain.Budget
	hit, err := r.c.GetJSON(ctx, BudgetsKey, &cached)
	switch {
	case err != nil:
		log.Printf("ledger: ошибка чтения кеша %s, читаем из БД: %v", BudgetsKey, err)
	case hit:
		return cached, nil
	}

	budgets, err := r.next.List(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.c.SetJSON(ctx, BudgetsKey, budgets, r.ttl); err != nil {
		log.Printf("ledger: не удалось записать кеш %s: %v", BudgetsKey, err)
	}
	return budgets, nil
}
