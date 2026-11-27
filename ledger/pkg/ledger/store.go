package ledger

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"ledger/internal/cache"
)

// store — источник данных для бизнес-логики. Реализации:
//   - postgresStore — рабочее хранилище в PostgreSQL (подключается через Connect);
//   - memoryStore   — хранилище в памяти: используется, пока Connect не вызван
//     (unit-тесты и консольная демонстрация -demo).
//
// Реализации получают уже нормализованные и провалидированные данные.
// Проверку бюджета перед вставкой выполняет createTransaction, чтобы
// проверка и вставка были атомарными в рамках одного хранилища.
type store interface {
	setBudget(ctx context.Context, b Budget) error
	getBudget(ctx context.Context, category string) (Budget, bool, error)
	listBudgets(ctx context.Context) ([]Budget, error)
	createTransaction(ctx context.Context, tx Transaction) (Transaction, error)
	listTransactions(ctx context.Context) ([]Transaction, error)
	spentByCategory(ctx context.Context, category string) (float64, error)
	summarize(ctx context.Context, from, to time.Time) ([]CategorySummary, error)
	reset(ctx context.Context) error
}

// Текущее состояние пакета. По заданию на этом этапе допустимы глобальные
// переменные; в теме 8 они уйдут в слой репозиториев и DI.
var (
	stateMu sync.RWMutex
	current store        = newMemoryStore()
	dbConn  *sql.DB      // nil, если работаем в памяти
	cacheC  *cache.Cache // nil, если Redis не настроен или недоступен
)

func getStore() store {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return current
}

func getCache() *cache.Cache {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return cacheC
}

// useStore подменяет хранилище и кеш. Возвращает функцию, восстанавливающую прежние.
func useStore(s store, c *cache.Cache) (restore func()) {
	stateMu.Lock()
	prevStore, prevCache := current, cacheC
	current, cacheC = s, c
	stateMu.Unlock()

	return func() {
		stateMu.Lock()
		current, cacheC = prevStore, prevCache
		stateMu.Unlock()
	}
}
