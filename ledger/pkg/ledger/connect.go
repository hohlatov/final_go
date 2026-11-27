package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"ledger/internal/cache"
	"ledger/internal/db"
)

// Connect подключает пакет к PostgreSQL и Redis по переменным окружения
// и переключает хранилище с памяти на PostgreSQL.
//
// PostgreSQL: DATABASE_URL или DB_HOST/DB_PORT/DB_USER/DB_PASS/DB_NAME
// (см. internal/db). Ошибка подключения или отсутствие таблиц (не применены
// миграции) возвращается как ошибка, и приложение должно завершиться.
//
// Redis: REDIS_ADDR/REDIS_DB/REDIS_PASSWORD (см. internal/cache). Кеш
// необязателен: если Redis недоступен, пишется предупреждение и Ledger
// работает без кеша, напрямую с PostgreSQL.
func Connect(ctx context.Context) error {
	dsn := db.DSNFromEnv()
	conn, err := db.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("не удалось подключиться к PostgreSQL %s: %w "+
			"(проверьте DATABASE_URL или DB_HOST/DB_PORT/DB_USER/DB_PASS/DB_NAME и что сервер запущен)",
			db.Redact(dsn), err)
	}
	if err := verifySchema(ctx, conn); err != nil {
		_ = conn.Close()
		return err
	}
	log.Printf("ledger: подключено к PostgreSQL %s (пул: max open %d, max idle %d)",
		db.Redact(dsn), db.MaxOpenConns, db.MaxIdleConns)

	var c *cache.Cache
	cfg, err := cache.ConfigFromEnv()
	if err != nil {
		_ = conn.Close()
		return err
	}
	if c, err = cache.Open(ctx, cfg); err != nil {
		log.Printf("ledger: ВНИМАНИЕ: %v — кеш отключён, данные читаются напрямую из PostgreSQL", err)
		c = nil
	} else {
		log.Printf("ledger: подключено к Redis %s (db %d)", cfg.Addr, cfg.DB)
	}

	stateMu.Lock()
	current, dbConn, cacheC = newPostgresStore(conn), conn, c
	stateMu.Unlock()
	return nil
}

// Close закрывает соединения с PostgreSQL и Redis и возвращает пакет
// к хранилищу в памяти.
func Close() error {
	stateMu.Lock()
	conn, c := dbConn, cacheC
	current, dbConn, cacheC = newMemoryStore(), nil, nil
	stateMu.Unlock()

	var errs []error
	if conn != nil {
		errs = append(errs, conn.Close())
	}
	if c != nil {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}

// verifySchema проверяет, что миграции применены, и подсказывает, что делать, если нет.
func verifySchema(ctx context.Context, conn *sql.DB) error {
	for _, table := range []string{"budgets", "expenses"} {
		if _, err := conn.ExecContext(ctx, "SELECT 1 FROM "+table+" LIMIT 0"); err != nil {
			return fmt.Errorf("в базе нет таблицы %s: %w. Примените миграции: "+
				`goose -dir ./ledger/migrations postgres "$DATABASE_URL" up`, table, err)
		}
	}
	return nil
}
