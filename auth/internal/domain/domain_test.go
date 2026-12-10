package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateCredentials(t *testing.T) {
	tests := []struct {
		name, login, password string
		wantField             string // "" — ошибки нет
	}{
		{"корректные", "alice", "secret123", ""},
		{"email как логин", "alice@example.com", "secret123", ""},
		{"точка, дефис, подчёркивание", "a.b_c-d", "12345678", ""},
		{"пустой логин", "", "secret123", "login"},
		{"короткий логин", "ab", "secret123", "login"},
		{"длинный логин", strings.Repeat("a", 65), "secret123", "login"},
		{"кириллица в логине", "алиса", "secret123", "login"},
		{"пробел в логине", "al ice", "secret123", "login"},
		{"короткий пароль", "alice", "1234567", "password"},
		{"пароль длиннее 72 байт", "alice", strings.Repeat("x", 73), "password"},
		{"пароль ровно 72 байта", "alice", strings.Repeat("x", 72), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateCredentials(tt.login, tt.password)
			if tt.wantField == "" {
				if err != nil {
					t.Fatalf("неожиданная ошибка: %v", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Field != tt.wantField {
				t.Fatalf("ожидалась ошибка поля %q, получено %v", tt.wantField, err)
			}
		})
	}
}

func TestNormalizeLogin(t *testing.T) {
	if got := NormalizeLogin("  Alice@Example.COM "); got != "alice@example.com" {
		t.Errorf("получено %q", got)
	}
}
