package jwtauth

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const secret = "0123456789abcdef0123456789abcdef"

var now = time.Date(2025, 9, 1, 12, 0, 0, 0, time.UTC)

func sign(t *testing.T, method jwt.SigningMethod, key any, c jwt.Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, c).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func valid(mod func(*claims)) claims {
	c := claims{Login: "alice", RegisteredClaims: jwt.RegisteredClaims{
		Issuer: DefaultIssuer, Subject: "42",
		IssuedAt: jwt.NewNumericDate(now.Add(-time.Minute)), ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
	}}
	if mod != nil {
		mod(&c)
	}
	return c
}

func TestVerify(t *testing.T) {
	v, err := New(Config{Secret: []byte(secret)}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		token   string
		wantErr error
	}{
		{"валидный", sign(t, jwt.SigningMethodHS256, []byte(secret), valid(nil)), nil},
		{"пустой", "", ErrMissingToken},
		{"мусор", "not.a.jwt", ErrInvalidToken},
		{"чужой секрет", sign(t, jwt.SigningMethodHS256, []byte("another-secret-another-secret-123"), valid(nil)), ErrInvalidToken},
		{"истёк", sign(t, jwt.SigningMethodHS256, []byte(secret), valid(func(c *claims) {
			c.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Minute))
		})), ErrExpiredToken},
		{"без exp", sign(t, jwt.SigningMethodHS256, []byte(secret), valid(func(c *claims) { c.ExpiresAt = nil })), ErrInvalidToken},
		{"чужой издатель", sign(t, jwt.SigningMethodHS256, []byte(secret), valid(func(c *claims) { c.Issuer = "evil" })), ErrInvalidToken},
		{"нет sub", sign(t, jwt.SigningMethodHS256, []byte(secret), valid(func(c *claims) { c.Subject = "" })), ErrInvalidToken},
		{"алгоритм none", sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, valid(nil)), ErrInvalidToken},
		{"HS512 вместо HS256", sign(t, jwt.SigningMethodHS512, []byte(secret), valid(nil)), ErrInvalidToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := v.Verify(tt.token)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ошибка %v, ожидалась %v", err, tt.wantErr)
			}
			if err == nil && (p.UserID != 42 || p.Login != "alice") {
				t.Errorf("пользователь %+v", p)
			}
		})
	}
}

func TestFromHeader(t *testing.T) {
	tests := []struct {
		header, want string
		ok           bool
	}{
		{"Bearer abc.def.ghi", "abc.def.ghi", true},
		{"bearer   abc", "abc", true},
		{"", "", false},
		{"Bearer", "", false},
		{"Bearer ", "", false},
		{"Basic dXNlcjpwYXNz", "", false},
		{"abc.def.ghi", "", false},
	}
	for _, tt := range tests {
		got, err := FromHeader(tt.header)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("FromHeader(%q) = %q, %v", tt.header, got, err)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("JWT_SECRET", "short")
	if _, err := ConfigFromEnv(); err == nil {
		t.Error("короткий секрет должен быть ошибкой")
	}
	t.Setenv("JWT_SECRET", secret)
	t.Setenv("JWT_ISSUER", "my-issuer")
	cfg, err := ConfigFromEnv()
	if err != nil || cfg.Issuer != "my-issuer" || string(cfg.Secret) != secret {
		t.Errorf("cfg %+v, %v", cfg, err)
	}
}
