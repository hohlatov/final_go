// Package token — выпуск JWT (реализация domain.TokenIssuer).
//
// Токен подписывается HMAC-SHA256 общим секретом JWT_SECRET. Тот же секрет
// есть у Gateway: он проверяет подпись, срок действия и издателя сам, без
// обращения к Auth на каждый запрос.
//
// Полезная нагрузка:
//
//	{"iss":"cashcraft-auth","sub":"42","login":"alice","iat":…,"exp":…}
package token

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"auth/internal/domain"
)

// Значения по умолчанию.
const (
	DefaultTTL    = 24 * time.Hour
	DefaultIssuer = "cashcraft-auth"
	// MinSecretLen — секрет HS256 короче 32 байт легко подобрать.
	MinSecretLen = 32
)

// Claims — содержимое токена.
type Claims struct {
	Login string `json:"login"`
	jwt.RegisteredClaims
}

// Config — настройки выпуска токенов.
type Config struct {
	Secret []byte
	TTL    time.Duration
	Issuer string
}

// ConfigFromEnv читает JWT_SECRET (обязателен, не короче 32 байт),
// JWT_TTL (по умолчанию 24h) и JWT_ISSUER (по умолчанию cashcraft-auth).
func ConfigFromEnv() (Config, error) {
	cfg := Config{Secret: []byte(os.Getenv("JWT_SECRET")), TTL: DefaultTTL, Issuer: DefaultIssuer}
	if len(cfg.Secret) < MinSecretLen {
		return Config{}, fmt.Errorf("JWT_SECRET должна быть задана и быть не короче %d байт (сгенерируйте: openssl rand -hex 32)", MinSecretLen)
	}
	if v := strings.TrimSpace(os.Getenv("JWT_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("JWT_TTL должна быть положительной длительностью, например 24h, получено %q", v)
		}
		cfg.TTL = d
	}
	if v := strings.TrimSpace(os.Getenv("JWT_ISSUER")); v != "" {
		cfg.Issuer = v
	}
	return cfg, nil
}

// Issuer выпускает токены.
type Issuer struct {
	cfg Config
	now func() time.Time
}

// NewIssuer создаёт выпускающего токены.
func NewIssuer(cfg Config) (*Issuer, error) {
	if len(cfg.Secret) < MinSecretLen {
		return nil, errors.New("секрет JWT короче 32 байт")
	}
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultTTL
	}
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	return &Issuer{cfg: cfg, now: time.Now}, nil
}

var _ domain.TokenIssuer = (*Issuer)(nil)

// Issue выпускает токен для пользователя на cfg.TTL.
func (i *Issuer) Issue(u domain.User) (domain.Token, error) {
	now := i.now().UTC().Truncate(time.Second)
	exp := now.Add(i.cfg.TTL)
	claims := Claims{
		Login: u.Login,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    i.cfg.Issuer,
			Subject:   strconv.FormatInt(u.ID, 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(i.cfg.Secret)
	if err != nil {
		return domain.Token{}, err
	}
	return domain.Token{Value: signed, ExpiresAt: exp}, nil
}
