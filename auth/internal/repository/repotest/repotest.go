// Package repotest — общий набор проверок для реализаций domain.UserRepository.
package repotest

import (
	"context"
	"errors"
	"testing"

	"auth/internal/domain"
)

// Run проверяет контракт хранилища пользователей. login — уникальный логин для прогона.
func Run(t *testing.T, repo domain.UserRepository, login string) {
	t.Helper()
	ctx := context.Background()

	u, err := repo.Create(ctx, login, "hash-1")
	if err != nil || u.ID <= 0 || u.Login != login || u.CreatedAt.IsZero() {
		t.Fatalf("Create: %+v, %v", u, err)
	}
	if _, err := repo.Create(ctx, login, "hash-2"); !errors.Is(err, domain.ErrLoginTaken) {
		t.Errorf("повторный Create: ожидалась ErrLoginTaken, получено %v", err)
	}
	got, ok, err := repo.GetByLogin(ctx, login)
	if err != nil || !ok || got.ID != u.ID || got.PasswordHash != "hash-1" {
		t.Errorf("GetByLogin: %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := repo.GetByLogin(ctx, login+"-missing"); ok || err != nil {
		t.Errorf("GetByLogin несуществующего: ok=%v, err=%v", ok, err)
	}
}
