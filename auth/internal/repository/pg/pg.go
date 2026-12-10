// Package pg — хранилище пользователей в PostgreSQL (таблица users).
package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // драйвер "pgx" для database/sql

	"auth/internal/domain"
)

// Open открывает пул соединений и проверяет, что таблица users создана миграцией.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("некорректная строка подключения: %w", err)
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("PostgreSQL %s не отвечает: %w", Redact(dsn), err)
	}
	if _, err := db.ExecContext(ctx, "SELECT 1 FROM users LIMIT 0"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("в базе нет таблицы users: %w. Примените миграции: "+
			`goose -dir ./auth/migrations -table auth_goose_db_version postgres "$DATABASE_URL" up`, err)
	}
	return db, nil
}

// Redact скрывает пароль в DSN для логов.
func Redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		return "<DSN в нестандартном формате>"
	}
	return u.Redacted()
}

// Users — пользователи в таблице users.
type Users struct{ db *sql.DB }

// NewUsers создаёт репозиторий поверх пула соединений.
func NewUsers(db *sql.DB) *Users { return &Users{db: db} }

var _ domain.UserRepository = (*Users)(nil)

// uniqueViolation — код ошибки PostgreSQL «нарушено ограничение UNIQUE».
const uniqueViolation = "23505"

func (r *Users) Create(ctx context.Context, login, hash string) (domain.User, error) {
	u := domain.User{Login: login, PasswordHash: hash}
	err := r.db.QueryRowContext(ctx,
		`INSERT INTO users (login, password_hash) VALUES ($1, $2) RETURNING id, created_at`,
		login, hash).Scan(&u.ID, &u.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return domain.User{}, domain.ErrLoginTaken
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("сохранение пользователя: %w", err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return u, nil
}

func (r *Users) GetByLogin(ctx context.Context, login string) (domain.User, bool, error) {
	var u domain.User
	err := r.db.QueryRowContext(ctx,
		`SELECT id, login, password_hash, created_at FROM users WHERE login = $1`, login).
		Scan(&u.ID, &u.Login, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, false, nil
	}
	if err != nil {
		return domain.User{}, false, fmt.Errorf("поиск пользователя: %w", err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return u, true, nil
}
