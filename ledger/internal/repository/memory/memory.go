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

// budgetKey — бюджет уникален в пределах пользователя, как UNIQUE(user_id, category).
type budgetKey struct {
	user     int64
	category string
}

// BudgetRepository хранит бюджеты в map по (пользователь, категория).
// Пользователь берётся из ctx (domain.UserFrom), как и в repository/pg.
type BudgetRepository struct {
	mu       sync.RWMutex
	budgets  map[budgetKey]domain.Budget
	versions *Versions // nil — версии не считаются
}

// NewBudgetRepository создаёт пустой репозиторий бюджетов.
// versions (необязательно) растёт при каждой записи, как data_versions в pg.
func NewBudgetRepository(versions ...*Versions) *BudgetRepository {
	return &BudgetRepository{budgets: make(map[budgetKey]domain.Budget), versions: first(versions)}
}

func (r *BudgetRepository) Upsert(ctx context.Context, b domain.Budget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.budgets[budgetKey{domain.UserFrom(ctx), b.Category}] = b
	r.versions.bump(ctx)
	return nil
}

func (r *BudgetRepository) GetByCategory(ctx context.Context, category string) (domain.Budget, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Budget{}, false, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.budgets[budgetKey{domain.UserFrom(ctx), category}]
	return b, ok, nil
}

// List — как ORDER BY category.
func (r *BudgetRepository) List(ctx context.Context) ([]domain.Budget, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	user := domain.UserFrom(ctx)
	result := make([]domain.Budget, 0, len(r.budgets))
	for k, b := range r.budgets {
		if k.user == user {
			result = append(result, b)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Category < result[j].Category })
	return result, nil
}

// ExpenseRepository хранит расходы в срезе; ID — порядковый номер, как SERIAL
// (общий для всех пользователей). owners[i] — пользователь transactions[i].
type ExpenseRepository struct {
	mu           sync.RWMutex
	transactions []domain.Transaction
	owners       []int64
	versions     *Versions // nil — версии не считаются
}

// NewExpenseRepository создаёт пустой репозиторий расходов.
// versions — как в NewBudgetRepository.
func NewExpenseRepository(versions ...*Versions) *ExpenseRepository {
	return &ExpenseRepository{transactions: make([]domain.Transaction, 0), versions: first(versions)}
}

// own возвращает транзакции пользователя из ctx. Вызывать под r.mu.
func (r *ExpenseRepository) own(ctx context.Context) []domain.Transaction {
	user := domain.UserFrom(ctx)
	result := make([]domain.Transaction, 0, len(r.transactions))
	for i, tx := range r.transactions {
		if r.owners[i] == user {
			result = append(result, tx)
		}
	}
	return result
}

func (r *ExpenseRepository) Add(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transaction{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	tx.ID = len(r.transactions) + 1
	r.transactions = append(r.transactions, tx)
	r.owners = append(r.owners, domain.UserFrom(ctx))
	r.versions.bump(ctx)
	return tx, nil
}

// List — как ORDER BY date DESC, id DESC. Возвращает копию.
func (r *ExpenseRepository) List(ctx context.Context) ([]domain.Transaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := r.own(ctx)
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
	for _, tx := range r.own(ctx) {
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
	for _, tx := range r.own(ctx) {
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
	for _, tx := range r.own(ctx) {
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
