// Package rediscache — кеширование поверх Redis для слоя хранения.
//
//   - ReportCache реализует domain.ReportCache: отчёты.
//   - BudgetRepository — декоратор domain.BudgetRepository: кеширует List.
//     Сервис про этот кеш не знает.
//
// В ключ входят пользователь и версия его данных (domain.DataVersions):
// user:N:v<V>:report:summary:<from>:<to> и user:N:v<V>:budgets:all. Запись в БД
// увеличивает версию в той же транзакции, поэтому прежние ключи больше не
// читаются и исчезают по TTL. Удалять и искать ключи (SCAN, DEL) не нужно,
// запись не обращается к Redis, а отчёт, посчитанный по старым данным, не может
// вытеснить свежий. Без пользователя в ctx (консольный режим, тесты) префикса
// user:N: нет.
//
// Здесь же считаются hit/miss/error/skipped для /metrics (см. internal/cache).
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

// BudgetsKey — ключ списка бюджетов без префикса пользователя и версии.
const BudgetsKey = "budgets:all"

// ReportKeyPrefix — начало ключа отчёта после префикса пользователя и версии.
const ReportKeyPrefix = "report:summary:"

var (
	_ domain.ReportCache      = (*ReportCache)(nil)
	_ domain.BudgetRepository = (*BudgetRepository)(nil)
)

// Prefix — начало ключей пользователя из ctx для версии данных: "user:N:vV:"
// или "vV:" для пользователя 0.
func Prefix(ctx context.Context, version int64) string {
	if id := domain.UserFrom(ctx); id != 0 {
		return fmt.Sprintf("user:%d:v%d:", id, version)
	}
	return fmt.Sprintf("v%d:", version)
}

// ReportKey — ключ отчёта без префикса: report:summary:<from>:<to>.
func ReportKey(from, to time.Time) string {
	return fmt.Sprintf(ReportKeyPrefix+"%s:%s", from.Format(domain.DateLayout), to.Format(domain.DateLayout))
}

// ReportCache хранит готовые отчёты в Redis с TTL.
type ReportCache struct {
	c        *cache.Cache
	versions domain.DataVersions
	ttl      time.Duration
}

// NewReportCache создаёт кеш отчётов.
func NewReportCache(c *cache.Cache, versions domain.DataVersions, ttl time.Duration) *ReportCache {
	return &ReportCache{c: c, versions: versions, ttl: ttl}
}

// GetReport читает версию данных и отчёт этой версии.
func (r *ReportCache) GetReport(ctx context.Context, from, to time.Time) (domain.ReportSummary, int64, bool, error) {
	var report domain.ReportSummary
	version, err := r.versions.Version(ctx)
	hit := false
	if err == nil {
		hit, err = r.c.GetJSON(ctx, Prefix(ctx, version)+ReportKey(from, to), &report)
	}
	switch {
	case err != nil:
		cache.Count(cache.KindReport, cache.ResultError)
		return domain.ReportSummary{}, version, false, err
	case !hit:
		cache.Count(cache.KindReport, cache.ResultMiss)
		return domain.ReportSummary{}, version, false, nil
	}
	cache.Count(cache.KindReport, cache.ResultHit)
	return report, version, true, nil
}

// SetReport сохраняет отчёт под версией, прочитанной до расчёта.
func (r *ReportCache) SetReport(ctx context.Context, version int64, from, to time.Time, report domain.ReportSummary) error {
	err := r.c.SetJSON(ctx, Prefix(ctx, version)+ReportKey(from, to), report, r.ttl)
	if err != nil {
		cache.Count(cache.KindReport, cache.ResultError)
	}
	return err
}

// SkipReport учитывает пропущенную запись отчёта в метриках.
func (r *ReportCache) SkipReport() { cache.Count(cache.KindReport, cache.ResultSkipped) }

// BudgetRepository добавляет кеш списка бюджетов к любой реализации
// domain.BudgetRepository. Ошибки Redis не ломают работу: при них данные
// читаются из исходного репозитория.
type BudgetRepository struct {
	next     domain.BudgetRepository
	c        *cache.Cache
	versions domain.DataVersions
	ttl      time.Duration
}

// NewBudgetRepository оборачивает next кешем.
func NewBudgetRepository(next domain.BudgetRepository, c *cache.Cache, versions domain.DataVersions, ttl time.Duration) *BudgetRepository {
	return &BudgetRepository{next: next, c: c, versions: versions, ttl: ttl}
}

// Upsert только записывает бюджет: next увеличивает версию данных, и прежний
// список из кеша больше не читается.
func (r *BudgetRepository) Upsert(ctx context.Context, b domain.Budget) error {
	return r.next.Upsert(ctx, b)
}

// GetByCategory не кешируется: он участвует в проверке лимита и должен
// видеть актуальные данные (и блокировку внутри транзакции).
func (r *BudgetRepository) GetByCategory(ctx context.Context, category string) (domain.Budget, bool, error) {
	return r.next.GetByCategory(ctx, category)
}

// List читает budgets:all текущей версии, а при промахе берёт список из next и
// кладёт в кеш.
func (r *BudgetRepository) List(ctx context.Context) ([]domain.Budget, error) {
	version, err := r.versions.Version(ctx)
	key := Prefix(ctx, version) + BudgetsKey
	var cached []domain.Budget
	hit := false
	if err == nil {
		hit, err = r.c.GetJSON(ctx, key, &cached)
	}
	switch {
	case err != nil:
		cache.Count(cache.KindBudgets, cache.ResultError)
		log.Printf("ledger: ошибка чтения кеша %s, читаем из БД: %v", key, err)
	case hit:
		cache.Count(cache.KindBudgets, cache.ResultHit)
		log.Printf("ledger: список бюджетов: cache hit (%s)", key)
		return cached, nil
	default:
		cache.Count(cache.KindBudgets, cache.ResultMiss)
	}
	readFailed := err != nil

	budgets, err := r.next.List(ctx)
	if err != nil {
		return nil, err
	}
	if readFailed { // Redis только что не ответил: не ждём его второй раз
		cache.Count(cache.KindBudgets, cache.ResultSkipped)
		return budgets, nil
	}
	if err := r.c.SetJSON(ctx, key, budgets, r.ttl); err != nil {
		cache.Count(cache.KindBudgets, cache.ResultError)
		log.Printf("ledger: не удалось записать кеш %s: %v", key, err)
	} else {
		log.Printf("ledger: список бюджетов: cache miss, прочитан из PostgreSQL и сохранён в %s (TTL %s)", key, r.ttl)
	}
	return budgets, nil
}
