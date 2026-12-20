// Package app — слой сборки Ledger (composition root).
//
// Это единственный пакет, который знает все реализации: он читает
// конфигурацию из окружения, открывает PostgreSQL и Redis, создаёт
// репозитории и собирает из них service.Service. Внешний слой вызывает одну
// фабричную функцию New и получает готовый сервис и функцию закрытия ресурсов.
//
// Миграции фабрика не запускает: их применяют заранее командой goose (ДЗ 7).
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"ledger/internal/cache"
	"ledger/internal/db"
	"ledger/internal/repository/memory"
	"ledger/internal/repository/pg"
	"ledger/internal/repository/rediscache"
	"ledger/internal/service"
)

// Config — настройки подключений Ledger.
type Config struct {
	DatabaseURL string       // DSN PostgreSQL
	Redis       cache.Config // Redis для кеша; недоступный Redis не мешает запуску
}

// ConfigFromEnv читает конфигурацию из окружения.
//
// PostgreSQL: DATABASE_URL или DB_HOST/DB_PORT/DB_USER/DB_PASS/DB_NAME/DB_SSLMODE
// (значения по умолчанию — в internal/db). Redis: REDIS_ADDR/REDIS_DB/REDIS_PASSWORD.
func ConfigFromEnv() (Config, error) {
	redisCfg, err := cache.ConfigFromEnv()
	if err != nil {
		return Config{}, err
	}
	return Config{DatabaseURL: db.DSNFromEnv(), Redis: redisCfg}, nil
}

// App — собранный Ledger: сервис и функции для жизненного цикла процесса.
type App struct {
	Service service.Service
	// Ping проверяет, что PostgreSQL отвечает (для readiness gRPC-сервера).
	Ping func(ctx context.Context) error
	// Close закрывает пул БД и клиент Redis.
	Close func() error
}

// New читает конфигурацию из окружения и собирает сервис (см. NewWithConfig).
func New(ctx context.Context) (service.Service, func() error, error) {
	a, err := Open(ctx)
	if err != nil {
		return nil, nil, err
	}
	return a.Service, a.Close, nil
}

// Open читает конфигурацию из окружения и собирает App (см. OpenWithConfig).
func Open(ctx context.Context) (*App, error) {
	cfg, err := ConfigFromEnv()
	if err != nil {
		return nil, err
	}
	return OpenWithConfig(ctx, cfg)
}

// NewWithConfig — то же, что OpenWithConfig, но возвращает только сервис и close.
func NewWithConfig(ctx context.Context, cfg Config) (service.Service, func() error, error) {
	a, err := OpenWithConfig(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	return a.Service, a.Close, nil
}

// OpenWithConfig подключается к PostgreSQL (ctx передаётся в Ping), проверяет,
// что миграции применены, создаёт клиента Redis и собирает сервис.
//
// Возвращает App: сервис, проверку доступности БД и функцию Close, которая
// закрывает пул БД и клиент Redis. При ошибке подключения к БД возвращает
// ошибку, и все уже открытые ресурсы закрыты. Недоступный Redis — не ошибка:
// пишется предупреждение, а клиент переподключится сам.
func OpenWithConfig(ctx context.Context, cfg Config) (*App, error) {
	conn, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("не удалось подключиться к PostgreSQL %s: %w "+
			"(проверьте DATABASE_URL или DB_HOST/DB_PORT/DB_USER/DB_PASS/DB_NAME и что сервер запущен)",
			db.Redact(cfg.DatabaseURL), err)
	}
	if err := pg.CheckSchema(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	log.Printf("ledger: подключено к PostgreSQL %s (пул: max open %d, max idle %d)",
		db.Redact(cfg.DatabaseURL), db.MaxOpenConns, db.MaxIdleConns)

	// Клиент создаётся всегда: если Redis сейчас недоступен, кеш заработает,
	// когда он появится, без перезапуска Ledger.
	c := cache.Open(cfg.Redis)
	if err := c.Ping(ctx); err != nil {
		log.Printf("ledger: ВНИМАНИЕ: %v — пока данные читаются из PostgreSQL, подключение повторится само", err)
	} else {
		log.Printf("ledger: подключено к Redis %s (db %d)", cfg.Redis.Addr, cfg.Redis.DB)
	}

	closeFn := func() error {
		return errors.Join(c.Close(), conn.Close())
	}
	return &App{Service: newPostgresService(conn, c), Ping: conn.PingContext, Close: closeFn}, nil
}

// newPostgresService собирает сервис поверх PostgreSQL и кеша Redis.
func newPostgresService(conn *sql.DB, c *cache.Cache) service.Service {
	versions := pg.NewVersions(conn)
	budgets := rediscache.NewBudgetRepository(pg.NewBudgetRepository(conn), c, versions, rediscache.DefaultTTL)
	reports := rediscache.NewReportCache(c, versions, rediscache.DefaultTTL)
	return service.New(budgets, pg.NewExpenseRepository(conn), pg.NewTxManager(conn), reports)
}

// NewInMemory собирает сервис поверх репозиториев в памяти, без БД и кеша.
// Для тестов и консольной демонстрации.
func NewInMemory() service.Service {
	return service.New(memory.NewBudgetRepository(), memory.NewExpenseRepository(), memory.NewTxManager(), nil)
}
