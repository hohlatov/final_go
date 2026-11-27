package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// postgresStore хранит данные в PostgreSQL (таблицы budgets и expenses,
// см. ledger/migrations). Деньги хранятся в NUMERIC(14,2), а в Go читаются
// как float64 через приведение ::float8.
type postgresStore struct {
	db *sql.DB
}

func newPostgresStore(db *sql.DB) *postgresStore { return &postgresStore{db: db} }

// setBudget — UPSERT: UNIQUE(category) не даёт создать дубль, лимит обновляется.
func (p *postgresStore) setBudget(ctx context.Context, b Budget) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO budgets (category, limit_amount) VALUES ($1, $2)
		 ON CONFLICT (category) DO UPDATE SET limit_amount = EXCLUDED.limit_amount`,
		b.Category, b.Limit)
	if err != nil {
		return fmt.Errorf("сохранение бюджета: %w", err)
	}
	return nil
}

func (p *postgresStore) getBudget(ctx context.Context, category string) (Budget, bool, error) {
	b := Budget{Category: category}
	err := p.db.QueryRowContext(ctx,
		`SELECT limit_amount::float8 FROM budgets WHERE category = $1`, category).Scan(&b.Limit)
	if errors.Is(err, sql.ErrNoRows) {
		return Budget{}, false, nil
	}
	if err != nil {
		return Budget{}, false, fmt.Errorf("чтение бюджета: %w", err)
	}
	return b, true, nil
}

func (p *postgresStore) listBudgets(ctx context.Context) ([]Budget, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT category, limit_amount::float8 FROM budgets ORDER BY category`)
	if err != nil {
		return nil, fmt.Errorf("чтение бюджетов: %w", err)
	}
	defer rows.Close()

	result := make([]Budget, 0)
	for rows.Next() {
		var b Budget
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

// createTransaction проверяет лимит и вставляет расход в одной SQL-транзакции.
//
// Шаги из задания (найти бюджет → посчитать потраченное → сравнить → INSERT)
// выполняются внутри BEGIN … COMMIT, а строка бюджета блокируется через
// SELECT … FOR UPDATE. Поэтому два параллельных запроса по одной категории
// проверяются по очереди и не могут вместе превысить лимит.
func (p *postgresStore) createTransaction(ctx context.Context, tx Transaction) (Transaction, error) {
	sqlTx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Transaction{}, fmt.Errorf("начало транзакции БД: %w", err)
	}
	defer sqlTx.Rollback() //nolint:errcheck // после Commit ничего не делает

	// 1. Бюджет категории (если бюджета нет — добавляем без лимита, как и раньше).
	var limit float64
	err = sqlTx.QueryRowContext(ctx,
		`SELECT limit_amount::float8 FROM budgets WHERE category = $1 FOR UPDATE`, tx.Category).Scan(&limit)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// лимита нет
	case err != nil:
		return Transaction{}, fmt.Errorf("чтение бюджета: %w", err)
	default:
		// 2. Уже потраченная сумма.
		var spent float64
		if err := sqlTx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(amount), 0)::float8 FROM expenses WHERE category = $1`, tx.Category).Scan(&spent); err != nil {
			return Transaction{}, fmt.Errorf("подсчёт расходов: %w", err)
		}
		// 3. Сравнение с лимитом.
		if err := checkBudget(Budget{Category: tx.Category, Limit: limit}, spent, tx.Amount); err != nil {
			return Transaction{}, err
		}
	}

	// 4. Вставка. Пустое описание хранится как NULL.
	err = sqlTx.QueryRowContext(ctx,
		`INSERT INTO expenses (amount, category, description, date)
		 VALUES ($1, $2, NULLIF($3, ''), $4::date) RETURNING id`,
		tx.Amount, tx.Category, tx.Description, tx.Date.Format(dateLayout)).Scan(&tx.ID)
	if err != nil {
		return Transaction{}, fmt.Errorf("сохранение транзакции: %w", err)
	}
	if err := sqlTx.Commit(); err != nil {
		return Transaction{}, fmt.Errorf("фиксация транзакции БД: %w", err)
	}
	return tx, nil
}

func (p *postgresStore) listTransactions(ctx context.Context) ([]Transaction, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, amount::float8, category, COALESCE(description, ''), date
		 FROM expenses ORDER BY date DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("чтение транзакций: %w", err)
	}
	defer rows.Close()

	result := make([]Transaction, 0)
	for rows.Next() {
		var tx Transaction
		if err := rows.Scan(&tx.ID, &tx.Amount, &tx.Category, &tx.Description, &tx.Date); err != nil {
			return nil, fmt.Errorf("чтение транзакций: %w", err)
		}
		tx.Date = toDate(tx.Date)
		result = append(result, tx)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение транзакций: %w", err)
	}
	return result, nil
}

func (p *postgresStore) spentByCategory(ctx context.Context, category string) (float64, error) {
	var spent float64
	err := p.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount), 0)::float8 FROM expenses WHERE category = $1`, category).Scan(&spent)
	if err != nil {
		return 0, fmt.Errorf("подсчёт расходов: %w", err)
	}
	return spent, nil
}

// summarize — SUM(amount) GROUP BY category за период [from, to] включительно.
func (p *postgresStore) summarize(ctx context.Context, from, to time.Time) ([]CategorySummary, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT category, SUM(amount)::float8, COUNT(*)
		 FROM expenses
		 WHERE date BETWEEN $1::date AND $2::date
		 GROUP BY category
		 ORDER BY category`,
		from.Format(dateLayout), to.Format(dateLayout))
	if err != nil {
		return nil, fmt.Errorf("построение отчёта: %w", err)
	}
	defer rows.Close()

	result := make([]CategorySummary, 0)
	for rows.Next() {
		var s CategorySummary
		if err := rows.Scan(&s.Category, &s.Total, &s.Count); err != nil {
			return nil, fmt.Errorf("построение отчёта: %w", err)
		}
		result = append(result, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("построение отчёта: %w", err)
	}
	return result, nil
}

// reset очищает таблицы и сбрасывает счётчики id. Только для тестов!
func (p *postgresStore) reset(ctx context.Context) error {
	_, err := p.db.ExecContext(ctx, `TRUNCATE expenses, budgets RESTART IDENTITY`)
	return err
}
