package memory

import (
	"context"
	"sync"

	"ledger/internal/domain"
)

var _ domain.DataVersions = (*Versions)(nil)

// Versions — версии данных пользователей в памяти. Один экземпляр передают
// в NewBudgetRepository и NewExpenseRepository, чтобы их записи увеличивали версию.
// Для nil все операции — пустые.
type Versions struct {
	mu     sync.Mutex
	byUser map[int64]int64
}

// NewVersions создаёт счётчик версий.
func NewVersions() *Versions { return &Versions{byUser: make(map[int64]int64)} }

// Version возвращает версию данных пользователя из ctx.
func (v *Versions) Version(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.byUser[domain.UserFrom(ctx)], nil
}

func (v *Versions) bump(ctx context.Context) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.byUser[domain.UserFrom(ctx)]++
}

// first возвращает переданный счётчик версий или nil.
func first(versions []*Versions) *Versions {
	if len(versions) == 0 {
		return nil
	}
	return versions[0]
}
