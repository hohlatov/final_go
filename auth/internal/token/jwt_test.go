package token

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"auth/internal/domain"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestIssue(t *testing.T) {
	iss, err := NewIssuer(Config{Secret: []byte(secret), TTL: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2025, 9, 1, 12, 0, 0, 0, time.UTC)
	iss.now = func() time.Time { return now }

	tok, err := iss.Issue(domain.User{ID: 42, Login: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if !tok.ExpiresAt.Equal(now.Add(2 * time.Hour)) {
		t.Errorf("ExpiresAt = %v", tok.ExpiresAt)
	}

	var claims Claims
	_, err = jwt.ParseWithClaims(tok.Value, &claims, func(*jwt.Token) (any, error) { return []byte(secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("токен не проверяется: %v", err)
	}
	if claims.Subject != "42" || claims.Login != "alice" || claims.Issuer != DefaultIssuer {
		t.Errorf("claims %+v", claims)
	}

	// Чужой секрет — подпись неверна.
	_, err = jwt.Parse(tok.Value, func(*jwt.Token) (any, error) { return []byte(strings.Repeat("x", 32)), nil },
		jwt.WithTimeFunc(func() time.Time { return now }))
	if err == nil {
		t.Error("токен не должен проверяться чужим секретом")
	}
}

func TestConfigFromEnv(t *testing.T) {
	tests := []struct {
		name, secret, ttl string
		wantErr           bool
		wantTTL           time.Duration
	}{
		{"нет секрета", "", "", true, 0},
		{"короткий секрет", "short", "", true, 0},
		{"по умолчанию", secret, "", false, DefaultTTL},
		{"свой срок", secret, "15m", false, 15 * time.Minute},
		{"плохой срок", secret, "soon", true, 0},
		{"отрицательный срок", secret, "-1h", true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("JWT_SECRET", tt.secret)
			t.Setenv("JWT_TTL", tt.ttl)
			cfg, err := ConfigFromEnv()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ошибка %v, ожидалась: %v", err, tt.wantErr)
			}
			if err == nil && cfg.TTL != tt.wantTTL {
				t.Errorf("TTL = %v, ожидалось %v", cfg.TTL, tt.wantTTL)
			}
		})
	}
}
