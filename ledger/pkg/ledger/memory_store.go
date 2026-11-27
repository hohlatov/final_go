package ledger

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"
)

// memoryStore хранит данные в памяти процесса (поведение ДЗ 2–6).
// Сортировки совпадают с postgresStore, чтобы обе реализации были взаимозаменяемы.
type memoryStore struct {
	mu           sync.RWMutex
	transactions []Transaction
	budgets      map[string]Budget // ключ — нормализованная категория
}

func newMemoryStore() *memoryStore {
	return &memoryStore{transactions: make([]Transaction, 0), budgets: make(map[string]Budget)}
}

func (m *memoryStore) setBudget(_ context.Context, b Budget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.budgets[b.Category] = b
	return nil
}

func (m *memoryStore) getBudget(_ context.Context, category string) (Budget, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.budgets[category]
	return b, ok, nil
}

func (m *memoryStore) listBudgets(_ context.Context) ([]Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]Budget, 0, len(m.budgets))
	for _, b := range m.budgets {
		result = append(result, b)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Category < result[j].Category })
	return result, nil
}

func (m *memoryStore) createTransaction(_ context.Context, tx Transaction) (Transaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Проверка бюджета и добавление под одной блокировкой.
	if b, ok := m.budgets[tx.Category]; ok {
		if err := checkBudget(b, m.spentLocked(tx.Category), tx.Amount); err != nil {
			return Transaction{}, err
		}
	}
	tx.ID = len(m.transactions) + 1
	m.transactions = append(m.transactions, tx)
	return tx, nil
}

// listTransactions — как ORDER BY date DESC, id DESC.
func (m *memoryStore) listTransactions(_ context.Context) ([]Transaction, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]Transaction, len(m.transactions))
	copy(result, m.transactions)
	sort.Slice(result, func(i, j int) bool {
		if !result[i].Date.Equal(result[j].Date) {
			return result[i].Date.After(result[j].Date)
		}
		return result[i].ID > result[j].ID
	})
	return result, nil
}

func (m *memoryStore) spentByCategory(_ context.Context, category string) (float64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.spentLocked(category), nil
}

func (m *memoryStore) spentLocked(category string) float64 {
	var total float64
	for _, tx := range m.transactions {
		if tx.Category == category {
			total += tx.Amount
		}
	}
	return roundCents(total)
}

func (m *memoryStore) summarize(_ context.Context, from, to time.Time) ([]CategorySummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	byCategory := make(map[string]*CategorySummary)
	for _, tx := range m.transactions {
		if tx.Date.Before(from) || tx.Date.After(to) {
			continue
		}
		s, ok := byCategory[tx.Category]
		if !ok {
			s = &CategorySummary{Category: tx.Category}
			byCategory[tx.Category] = s
		}
		s.Total += tx.Amount
		s.Count++
	}

	result := make([]CategorySummary, 0, len(byCategory))
	for _, s := range byCategory {
		s.Total = roundCents(s.Total)
		result = append(result, *s)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Category < result[j].Category })
	return result, nil
}

func (m *memoryStore) reset(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transactions = make([]Transaction, 0)
	m.budgets = make(map[string]Budget)
	return nil
}

func roundCents(x float64) float64 { return math.Round(x*100) / 100 }
