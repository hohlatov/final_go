// Package memory — хранилище пользователей в памяти (для тестов).
package memory

import (
	"context"
	"sync"
	"time"

	"auth/internal/domain"
)

// Users — потокобезопасное хранилище пользователей в памяти.
type Users struct {
	mu     sync.Mutex
	byName map[string]domain.User
	nextID int64
}

// NewUsers создаёт пустое хранилище.
func NewUsers() *Users { return &Users{byName: map[string]domain.User{}} }

var _ domain.UserRepository = (*Users)(nil)

func (r *Users) Create(_ context.Context, login, hash string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[login]; ok {
		return domain.User{}, domain.ErrLoginTaken
	}
	r.nextID++
	u := domain.User{ID: r.nextID, Login: login, PasswordHash: hash, CreatedAt: time.Now().UTC()}
	r.byName[login] = u
	return u, nil
}

func (r *Users) GetByLogin(_ context.Context, login string) (domain.User, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.byName[login]
	return u, ok, nil
}
