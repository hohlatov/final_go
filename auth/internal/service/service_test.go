package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"auth/internal/domain"
	"auth/internal/password"
	"auth/internal/repository/memory"
	"auth/internal/token"
)

const testSecret = "test-secret-test-secret-test-secret!"

func newTestService(t *testing.T) Service {
	t.Helper()
	issuer, err := token.NewIssuer(token.Config{Secret: []byte(testSecret), TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(memory.NewUsers(), password.Bcrypt{Cost: bcrypt.MinCost}, issuer)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestRegisterAndLogin(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)

	u, err := svc.Register(ctx, "  Alice ", "secret123")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if u.ID != 1 || u.Login != "alice" || !strings.HasPrefix(u.PasswordHash, "$2") {
		t.Errorf("пользователь %+v (логин нормализован, пароль — bcrypt-хеш)", u)
	}

	tests := []struct {
		name, login, password string
		wantErr               error
	}{
		{"верные данные", "alice", "secret123", nil},
		{"логин в другом регистре", "ALICE", "secret123", nil},
		{"неверный пароль", "alice", "wrong-password", domain.ErrInvalidCredentials},
		{"нет пользователя", "bob", "secret123", domain.ErrInvalidCredentials},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tok, user, err := svc.Login(ctx, tt.login, tt.password)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ошибка %v, ожидалась %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if tok.Value == "" || user.ID != 1 || time.Until(tok.ExpiresAt) <= 0 {
				t.Errorf("токен %+v, пользователь %+v", tok, user)
			}
		})
	}
}

func TestRegisterErrors(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)
	if _, err := svc.Register(ctx, "alice", "secret123"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, login, password string
		check                 func(error) bool
	}{
		{"логин занят (регистр не важен)", "Alice", "other-password", func(err error) bool { return errors.Is(err, domain.ErrLoginTaken) }},
		{"короткий пароль", "bob", "123", isValidation},
		{"плохой логин", "b", "secret123", isValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Register(ctx, tt.login, tt.password); !tt.check(err) {
				t.Errorf("неожиданная ошибка %v", err)
			}
		})
	}
}

func isValidation(err error) bool {
	var ve *domain.ValidationError
	return errors.As(err, &ve)
}
