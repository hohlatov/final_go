// Package service — бизнес-логика Auth: регистрация и вход.
//
// Зависимости (хранилище, хеширование паролей, выпуск токенов) приходят через
// интерфейсы домена; конкретные реализации собирает main.
package service

import (
	"context"
	"fmt"

	"auth/internal/domain"
)

// Service — операции Auth.
type Service interface {
	// Register создаёт пользователя. Ошибки: *domain.ValidationError,
	// domain.ErrLoginTaken.
	Register(ctx context.Context, login, password string) (domain.User, error)
	// Login проверяет логин и пароль и выпускает токен.
	// Ошибка domain.ErrInvalidCredentials — пользователя нет или пароль неверный.
	Login(ctx context.Context, login, password string) (domain.Token, domain.User, error)
}

type auth struct {
	users  domain.UserRepository
	hasher domain.PasswordHasher
	tokens domain.TokenIssuer
	// dummyHash сравнивается с паролем, когда логина нет: так время ответа не
	// выдаёт, существует ли пользователь.
	dummyHash string
}

// New собирает сервис. Все зависимости обязательны.
func New(users domain.UserRepository, hasher domain.PasswordHasher, tokens domain.TokenIssuer) (Service, error) {
	if users == nil || hasher == nil || tokens == nil {
		panic("service.New: users, hasher и tokens обязательны")
	}
	dummy, err := hasher.Hash("dummy-password-for-timing")
	if err != nil {
		return nil, fmt.Errorf("хеширование пароля: %w", err)
	}
	return &auth{users: users, hasher: hasher, tokens: tokens, dummyHash: dummy}, nil
}

func (a *auth) Register(ctx context.Context, login, password string) (domain.User, error) {
	login = domain.NormalizeLogin(login)
	if err := domain.ValidateCredentials(login, password); err != nil {
		return domain.User{}, err
	}
	hash, err := a.hasher.Hash(password)
	if err != nil {
		return domain.User{}, fmt.Errorf("хеширование пароля: %w", err)
	}
	return a.users.Create(ctx, login, hash)
}

func (a *auth) Login(ctx context.Context, login, password string) (domain.Token, domain.User, error) {
	u, ok, err := a.users.GetByLogin(ctx, domain.NormalizeLogin(login))
	if err != nil {
		return domain.Token{}, domain.User{}, err
	}
	if !ok {
		_ = a.hasher.Compare(a.dummyHash, password)
		return domain.Token{}, domain.User{}, domain.ErrInvalidCredentials
	}
	if err := a.hasher.Compare(u.PasswordHash, password); err != nil {
		return domain.Token{}, domain.User{}, domain.ErrInvalidCredentials
	}
	tok, err := a.tokens.Issue(u)
	if err != nil {
		return domain.Token{}, domain.User{}, fmt.Errorf("выпуск токена: %w", err)
	}
	return tok, u, nil
}
