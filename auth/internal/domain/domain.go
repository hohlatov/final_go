// Package domain — ядро сервиса Auth: пользователь, правила для логина и
// пароля, доменные ошибки и контракты внешних зависимостей (хранилище,
// хеширование паролей, выпуск токенов).
//
// Пакет не зависит ни от БД, ни от bcrypt, ни от JWT, ни от gRPC:
//
//	service ──► domain ◄── repository/pg, repository/memory, password, token
package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// User — зарегистрированный пользователь.
type User struct {
	ID           int64
	Login        string
	PasswordHash string // bcrypt; наружу не отдаётся
	CreatedAt    time.Time
}

// Token — выпущенный токен доступа.
type Token struct {
	Value     string
	ExpiresAt time.Time
}

// Ограничения на логин и пароль.
const (
	MinLoginLen    = 3
	MaxLoginLen    = 64
	MinPasswordLen = 8
	MaxPasswordLen = 72 // bcrypt учитывает только первые 72 байта
)

// Доменные ошибки.
var (
	// ErrLoginTaken — пользователь с таким логином уже есть.
	ErrLoginTaken = errors.New("логин уже занят")
	// ErrInvalidCredentials — неверный логин или пароль. Сообщение одно на оба
	// случая, чтобы по ответу нельзя было узнать, существует ли логин.
	ErrInvalidCredentials = errors.New("неверный логин или пароль")
)

// ValidationError — логин или пароль не прошли проверку формата.
type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("поле %q: %s", e.Field, e.Reason)
}

// NormalizeLogin — логин хранится без пробелов по краям и в нижнем регистре:
// «Alice» и «alice» — один пользователь.
func NormalizeLogin(login string) string {
	return strings.ToLower(strings.TrimSpace(login))
}

// ValidateCredentials проверяет нормализованный логин и пароль при регистрации.
func ValidateCredentials(login, password string) error {
	switch n := utf8.RuneCountInString(login); {
	case n == 0:
		return &ValidationError{"login", "не может быть пустым"}
	case n < MinLoginLen || n > MaxLoginLen:
		return &ValidationError{"login", fmt.Sprintf("длина от %d до %d символов", MinLoginLen, MaxLoginLen)}
	}
	for _, r := range login {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("._-@", r)) {
			return &ValidationError{"login", "допустимы латинские буквы, цифры и символы . _ - @"}
		}
	}
	switch n := len(password); {
	case n < MinPasswordLen:
		return &ValidationError{"password", fmt.Sprintf("не короче %d символов", MinPasswordLen)}
	case n > MaxPasswordLen:
		return &ValidationError{"password", fmt.Sprintf("не длиннее %d байт", MaxPasswordLen)}
	}
	return nil
}

// UserRepository — хранилище пользователей.
type UserRepository interface {
	// Create сохраняет пользователя и возвращает его с ID и временем создания.
	// Если логин занят — ошибка ErrLoginTaken.
	Create(ctx context.Context, login, passwordHash string) (User, error)
	// GetByLogin ищет пользователя по нормализованному логину; ok == false, если его нет.
	GetByLogin(ctx context.Context, login string) (u User, ok bool, err error)
}

// PasswordHasher хеширует и проверяет пароли.
type PasswordHasher interface {
	Hash(password string) (string, error)
	// Compare возвращает nil, если пароль соответствует хешу.
	Compare(hash, password string) error
}

// TokenIssuer выпускает токен доступа для пользователя.
type TokenIssuer interface {
	Issue(u User) (Token, error)
}
