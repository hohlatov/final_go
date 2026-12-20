package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ledger/internal/domain"
)

// BudgetRepository — бюджеты в таблице budgets.
type BudgetRepository struct {
	db *sql.DB
}

// NewBudgetRepository создаёт репозиторий бюджетов поверх пула соединений.
func NewBudgetRepository(db *sql.DB) *BudgetRepository { return &BudgetRepository{db: db} }

// Upsert: UNIQUE(user_id, category) не даёт создать дубль, лимит обновляется.
// Все запросы пакета работают с данными пользователя из ctx (domain.UserFrom).
func (r *BudgetRepository) Upsert(ctx context.Context, b domain.Budget) error {
	_, err := conn(ctx, r.db).ExecContext(ctx,
		`WITH saved AS (
		   INSERT INTO budgets (user_id, category, limit_amount) VALUES ($1, $2, $3)
		   ON CONFLICT (user_id, category) DO UPDATE SET limit_amount = EXCLUDED.limit_amount
		   RETURNING user_id)
		 `+bumpVersion,
		domain.UserFrom(ctx), b.Category, b.Limit)
	if err != nil {
		return fmt.Errorf("сохранение бюджета: %w", err)
	}
	return nil
}

// GetByCategory читает бюджет категории. Внутри TxManager.WithinTx строка
// блокируется (SELECT … FOR UPDATE) до конца транзакции: так два параллельных
// добавления расходов одной категории проверяют лимит по очереди.
func (r *BudgetRepository) GetByCategory(ctx context.Context, category string) (domain.Budget, bool, error) {
	query := `SELECT limit_amount::float8 FROM budgets WHERE user_id = $1 AND category = $2`
	if inTx(ctx) {
		query += ` FOR UPDATE`
	}
	b := domain.Budget{Category: category}
	err := conn(ctx, r.db).QueryRowContext(ctx, query, domain.UserFrom(ctx), category).Scan(&b.Limit)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Budget{}, false, nil
	}
	if err != nil {
		return domain.Budget{}, false, fmt.Errorf("чтение бюджета: %w", err)
	}
	return b, true, nil
}

// List возвращает бюджеты в порядке ORDER BY category.
func (r *BudgetRepository) List(ctx context.Context) ([]domain.Budget, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx,
		`SELECT category, limit_amount::float8 FROM budgets WHERE user_id = $1 ORDER BY category`,
		domain.UserFrom(ctx))
	if err != nil {
		return nil, fmt.Errorf("чтение бюджетов: %w", err)
	}
	defer rows.Close()

	result := make([]domain.Budget, 0)
	for rows.Next() {
		var b domain.Budget
		if err := rows.Scan(&b.Category, &b.Limit); err != nil {
			return nil, fmt.Errorf("чтение бюджетов: %w", err)
		}
		result = append(result, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение бюджетов: %w", err)
	}
	return result, nil
}
