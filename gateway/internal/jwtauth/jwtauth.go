// Package jwtauth — проверка JWT в Gateway.
//
// Токены выпускает сервис Auth (HS256, общий секрет JWT_SECRET). Gateway
// проверяет их сам: подпись, алгоритм (только HS256), срок действия (exp),
// издателя (iss) и наличие пользователя (sub). Обращаться к Auth на каждый
// запрос не нужно.
package jwtauth

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Значения по умолчанию — те же, что у сервиса Auth.
const (
	DefaultIssuer = "cashcraft-auth"
	MinSecretLen  = 32
)

// Ошибки проверки. Текст уходит клиенту в ответе 401.
var (
	ErrMissingToken = errors.New("требуется авторизация: заголовок Authorization: Bearer <token>")
	ErrInvalidToken = errors.New("токен недействителен")
	ErrExpiredToken = errors.New("срок действия токена истёк, получите новый: POST /api/auth/login")
)

// Principal — пользователь, от имени которого выполняется запрос.
type Principal struct {
	UserID int64
	Login  string
}

type claims struct {
	Login string `json:"login"`
	jwt.RegisteredClaims
}

// Verifier проверяет токены.
type Verifier struct {
	secret []byte
	parser *jwt.Parser
}

// Config — настройки проверки.
type Config struct {
	Secret []byte
	Issuer string
}

// ConfigFromEnv читает JWT_SECRET (обязателен, не короче 32 байт) и JWT_ISSUER.
func ConfigFromEnv() (Config, error) {
	cfg := Config{Secret: []byte(os.Getenv("JWT_SECRET")), Issuer: DefaultIssuer}
	if len(cfg.Secret) < MinSecretLen {
		return Config{}, fmt.Errorf("JWT_SECRET должна быть задана и быть не короче %d байт — та же, что у сервиса Auth", MinSecretLen)
	}
	if v := strings.TrimSpace(os.Getenv("JWT_ISSUER")); v != "" {
		cfg.Issuer = v
	}
	return cfg, nil
}

// New создаёт проверяющего. now == nil — текущее время.
func New(cfg Config, now func() time.Time) (*Verifier, error) {
	if len(cfg.Secret) < MinSecretLen {
		return nil, fmt.Errorf("секрет JWT короче %d байт", MinSecretLen)
	}
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(5 * time.Second),
	}
	if now != nil {
		opts = append(opts, jwt.WithTimeFunc(now))
	}
	return &Verifier{secret: cfg.Secret, parser: jwt.NewParser(opts...)}, nil
}

// Verify проверяет токен и возвращает пользователя.
func (v *Verifier) Verify(token string) (Principal, error) {
	if strings.TrimSpace(token) == "" {
		return Principal{}, ErrMissingToken
	}
	var c claims
	_, err := v.parser.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return v.secret, nil })
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return Principal{}, ErrExpiredToken
	case err != nil:
		return Principal{}, ErrInvalidToken
	}
	id, err := strconv.ParseInt(c.Subject, 10, 64)
	if err != nil || id <= 0 {
		return Principal{}, ErrInvalidToken
	}
	return Principal{UserID: id, Login: c.Login}, nil
}

// FromHeader достаёт токен из значения заголовка Authorization ("Bearer <token>").
func FromHeader(h string) (string, error) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(h), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", ErrMissingToken
	}
	return strings.TrimSpace(token), nil
}
