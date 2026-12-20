package pg

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"ledger/internal/domain"
)

// ExpenseRepository — расходы в таблице expenses.
type ExpenseRepository struct {
	db *sql.DB
}

// NewExpenseRepository создаёт репозиторий расходов поверх пула соединений.
func NewExpenseRepository(db *sql.DB) *ExpenseRepository { return &ExpenseRepository{db: db} }

// Add вставляет расход и возвращает его с id из БД. Пустое описание хранится как NULL.
func (r *ExpenseRepository) Add(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	err := conn(ctx, r.db).QueryRowContext(ctx,
		`WITH saved AS (
		   INSERT INTO expenses (user_id, amount, category, description, date)
		   VALUES ($1, $2, $3, NULLIF($4, ''), $5::date) RETURNING id, user_id),
		 bumped AS (`+bumpVersion+`)
		 SELECT id FROM saved`,
		domain.UserFrom(ctx), tx.Amount, tx.Category, tx.Description, tx.Date.Format(domain.DateLayout)).Scan(&tx.ID)
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("сохранение транзакции: %w", err)
	}
	return tx, nil
}

// List возвращает расходы в порядке ORDER BY date DESC, id DESC.
func (r *ExpenseRepository) List(ctx context.Context) ([]domain.Transaction, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx,
		`SELECT id, amount::float8, category, COALESCE(description, ''), date
		 FROM expenses WHERE user_id = $1 ORDER BY date DESC, id DESC`, domain.UserFrom(ctx))
	if err != nil {
		return nil, fmt.Errorf("чтение транзакций: %w", err)
	}
	defer rows.Close()

	result := make([]domain.Transaction, 0)
	for rows.Next() {
		var tx domain.Transaction
		if err := rows.Scan(&tx.ID, &tx.Amount, &tx.Category, &tx.Description, &tx.Date); err != nil {
			return nil, fmt.Errorf("чтение транзакций: %w", err)
		}
		tx.Date = dateOnly(tx.Date)
		result = append(result, tx)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение транзакций: %w", err)
	}
	return result, nil
}

// SumByCategory — SUM(amount) по категории.
func (r *ExpenseRepository) SumByCategory(ctx context.Context, category string) (float64, error) {
	var spent float64
	err := conn(ctx, r.db).QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount), 0)::float8 FROM expenses WHERE user_id = $1 AND category = $2`,
		domain.UserFrom(ctx), category).Scan(&spent)
	if err != nil {
		return 0, fmt.Errorf("подсчёт расходов: %w", err)
	}
	return spent, nil
}

// CategoriesInPeriod — SELECT DISTINCT category за период [from, to] включительно.
func (r *ExpenseRepository) CategoriesInPeriod(ctx context.Context, from, to time.Time) ([]string, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx,
		`SELECT DISTINCT category FROM expenses
		 WHERE user_id = $1 AND date BETWEEN $2::date AND $3::date
		 ORDER BY category`,
		domain.UserFrom(ctx), from.Format(domain.DateLayout), to.Format(domain.DateLayout))
	if err != nil {
		return nil, fmt.Errorf("список категорий: %w", err)
	}
	defer rows.Close()

	result := make([]string, 0)
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("список категорий: %w", err)
		}
		result = append(result, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("список категорий: %w", err)
	}
	return result, nil
}

// SumByCategoryInPeriod — SUM(amount) и COUNT(*) одной категории за период [from, to].
// Индекс expenses_user_category_date_idx (user_id, category, date) покрывает условие запроса.
func (r *ExpenseRepository) SumByCategoryInPeriod(ctx context.Context, category string, from, to time.Time) (domain.CategorySummary, error) {
	s := domain.CategorySummary{Category: category}
	err := conn(ctx, r.db).QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount), 0)::float8, COUNT(*)
		 FROM expenses
		 WHERE user_id = $1 AND category = $2 AND date BETWEEN $3::date AND $4::date`,
		domain.UserFrom(ctx), category, from.Format(domain.DateLayout), to.Format(domain.DateLayout)).Scan(&s.Total, &s.Count)
	if err != nil {
		return domain.CategorySummary{}, fmt.Errorf("сумма по категории %q: %w", category, err)
	}
	return s, nil
}

// dateOnly приводит DATE из драйвера к полуночи UTC, как в остальных слоях.
func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
