// Package pg — реализация доменных репозиториев на PostgreSQL
// (таблицы budgets и expenses, см. ledger/migrations).
//
// Пакет зависит только от domain и database/sql. Про HTTP, Gateway и
// бизнес-правила он не знает: проверку бюджета делает сервис, а здесь только
// SQL-запросы. Деньги хранятся в NUMERIC(14,2), в Go читаются как float64
// через приведение ::float8.
package pg

import (
	"context"
	"database/sql"
	"fmt"

	"ledger/internal/domain"
)

// Проверка на этапе компиляции: типы пакета реализуют доменные контракты.
var (
	_ domain.BudgetRepository  = (*BudgetRepository)(nil)
	_ domain.ExpenseRepository = (*ExpenseRepository)(nil)
	_ domain.TxManager         = (*TxManager)(nil)
)

// querier — общее у *sql.DB и *sql.Tx: репозитории выполняют запросы
// через то, что подходит текущему ctx.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txKey struct{}

// conn возвращает открытую SQL-транзакцию из ctx (внутри TxManager.WithinTx)
// или пул соединений, если транзакции нет.
func conn(ctx context.Context, db *sql.DB) querier {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return db
}

func inTx(ctx context.Context) bool {
	_, ok := ctx.Value(txKey{}).(*sql.Tx)
	return ok
}

// TxManager реализует domain.TxManager через BEGIN … COMMIT.
type TxManager struct {
	db *sql.DB
}

// NewTxManager создаёт менеджер транзакций поверх пула соединений.
func NewTxManager(db *sql.DB) *TxManager { return &TxManager{db: db} }

// WithinTx открывает SQL-транзакцию, кладёт её в ctx для репозиториев и
// выполняет fn. Ошибка fn или паника откатывают транзакцию, иначе COMMIT.
// Вложенный вызов использует уже открытую транзакцию.
func (m *TxManager) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if inTx(ctx) {
		return fn(ctx)
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("начало транзакции БД: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // после Commit ничего не делает

	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("фиксация транзакции БД: %w", err)
	}
	return nil
}

// CheckSchema проверяет, что миграции применены, и подсказывает, что делать, если нет.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	for _, table := range []string{"budgets", "expenses", "data_versions"} {
		if _, err := db.ExecContext(ctx, "SELECT 1 FROM "+table+" LIMIT 0"); err != nil {
			return fmt.Errorf("в базе нет таблицы %s: %w. Примените миграции: "+
				`goose -dir ./ledger/migrations postgres "$DATABASE_URL" up`, table, err)
		}
	}
	return nil
}
