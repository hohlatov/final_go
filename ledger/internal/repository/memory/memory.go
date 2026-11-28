// Package memory — реализация доменных репозиториев в памяти процесса.
//
// Используется в unit-тестах и консольной демонстрации (ledger -demo), где БД
// не нужна. Сортировки и округления совпадают с repository/pg, поэтому сервис
// работает с обеими реализациями одинаково. Как и запросы к БД, методы
// возвращают ctx.Err(), если контекст уже отменён.
package memory

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"

	"ledger/internal/domain"
)

var (
	_ domain.BudgetRepository  = (*BudgetRepository)(nil)
	_ domain.ExpenseRepository = (*ExpenseRepository)(nil)
	_ domain.TxManager         = (*TxManager)(nil)
)

// BudgetRepository хранит бюджеты в map по категории.
type BudgetRepository struct {
	mu      sync.RWMutex
	budgets map[string]domain.Budget
}

// NewBudgetRepository создаёт пустой репозиторий бюджетов.
func NewBudgetRepository() *BudgetRepository {
	return &BudgetRepository{budgets: make(map[string]domain.Budget)}
}

func (r *BudgetRepository) Upsert(ctx context.Context, b domain.Budget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.budgets[b.Category] = b
	return nil
}

func (r *BudgetRepository) GetByCategory(ctx context.Context, category string) (domain.Budget, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Budget{}, false, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.budgets[category]
	return b, ok, nil
}

// List — как ORDER BY category.
func (r *BudgetRepository) List(ctx context.Context) ([]domain.Budget, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]domain.Budget, 0, len(r.budgets))
	for _, b := range r.budgets {
		result = append(result, b)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Category < result[j].Category })
	return result, nil
}

// ExpenseRepository хранит расходы в срезе; ID — порядковый номер, как SERIAL.
type ExpenseRepository struct {
	mu           sync.RWMutex
	transactions []domain.Transaction
}

// NewExpenseRepository создаёт пустой репозиторий расходов.
func NewExpenseRepository() *ExpenseRepository {
	return &ExpenseRepository{transactions: make([]domain.Transaction, 0)}
}

func (r *ExpenseRepository) Add(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transaction{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	tx.ID = len(r.transactions) + 1
	r.transactions = append(r.transactions, tx)
	return tx, nil
}

// List — как ORDER BY date DESC, id DESC. Возвращает копию.
func (r *ExpenseRepository) List(ctx context.Context) ([]domain.Transaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]domain.Transaction, len(r.transactions))
	copy(result, r.transactions)
	sort.Slice(result, func(i, j int) bool {
		if !result[i].Date.Equal(result[j].Date) {
			return result[i].Date.After(result[j].Date)
		}
		return result[i].ID > result[j].ID
	})
	return result, nil
}

func (r *ExpenseRepository) SumByCategory(ctx context.Context, category string) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var total float64
	for _, tx := range r.transactions {
		if tx.Category == category {
			total += tx.Amount
		}
	}
	return roundCents(total), nil
}

func (r *ExpenseRepository) CategoriesInPeriod(ctx context.Context, from, to time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	seen := make(map[string]bool)
	result := make([]string, 0)
	for _, tx := range r.transactions {
		if inPeriod(tx, from, to) && !seen[tx.Category] {
			seen[tx.Category] = true
			result = append(result, tx.Category)
		}
	}
	sort.Strings(result)
	return result, nil
}

func (r *ExpenseRepository) SumByCategoryInPeriod(ctx context.Context, category string, from, to time.Time) (domain.CategorySummary, error) {
	if err := ctx.Err(); err != nil {
		return domain.CategorySummary{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	s := domain.CategorySummary{Category: category}
	for _, tx := range r.transactions {
		if tx.Category == category && inPeriod(tx, from, to) {
			s.Total += tx.Amount
			s.Count++
		}
	}
	s.Total = roundCents(s.Total)
	return s, nil
}

func inPeriod(tx domain.Transaction, from, to time.Time) bool {
	return !tx.Date.Before(from) && !tx.Date.After(to)
}

// TxManager выполняет блоки WithinTx строго по очереди. Так проверка лимита
// и добавление расхода атомарны относительно других таких же блоков, как
// SELECT … FOR UPDATE в PostgreSQL. Отката нет: в памяти fn либо успевает
// записать, либо возвращает ошибку до записи.
type TxManager struct {
	mu sync.Mutex
}

// NewTxManager создаёт менеджер транзакций в памяти.
func NewTxManager() *TxManager { return &TxManager{} }

func (m *TxManager) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fn(ctx)
}

// roundCents повторяет NUMERIC(14,2): сумма float64 без «шума» после копеек.
func roundCents(x float64) float64 { return math.Round(x*100) / 100 }
