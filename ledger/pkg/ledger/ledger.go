// Package ledger содержит бизнес-логику учёта транзакций и бюджетов.
//
// Файлы пакета:
//   - validation.go     — интерфейс Validatable, CheckValid, ошибки валидации;
//   - transaction.go    — модель Transaction и её Validate;
//   - budget.go         — модель Budget и её Validate;
//   - ledger.go         — публичные операции и бизнес-правила (этот файл);
//   - report.go         — отчёт за период с кешированием в Redis;
//   - connect.go        — подключение к PostgreSQL и Redis из переменных окружения;
//   - store.go          — интерфейс хранилища;
//   - postgres_store.go — хранилище в PostgreSQL;
//   - memory_store.go   — хранилище в памяти (до вызова Connect: тесты, демо);
//   - loader.go         — загрузка бюджетов из JSON;
//   - reset.go          — очистка хранилища для тестов.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"
)

const (
	dateLayout = "2006-01-02"

	// opTimeout ограничивает время одной операции с БД для функций без ctx.
	opTimeout = 5 * time.Second

	budgetsCacheKey = "budgets:all"
	budgetsCacheTTL = 30 * time.Second
)

// ErrBudgetExceeded — транзакция нарушает бюджет категории.
var ErrBudgetExceeded = errors.New("budget exceeded")

// AddTransaction валидирует транзакцию, проверяет бюджет и сохраняет её.
//
// Возвращает *ValidationError, если данные некорректны, или ошибку,
// оборачивающую ErrBudgetExceeded, если транзакция превышает бюджет категории.
// В обоих случаях транзакция не сохраняется.
func AddTransaction(tx Transaction) error {
	_, err := CreateTransaction(tx)
	return err
}

// CreateTransaction работает как AddTransaction и возвращает сохранённую
// транзакцию: с id, сгенерированным БД, нормализованной категорией и датой.
// Если дата не указана, подставляется сегодняшняя.
func CreateTransaction(tx Transaction) (Transaction, error) {
	if tx.Date.IsZero() {
		tx.Date = time.Now()
	}
	// Проверка данных отделена от бизнес-логики: модель проверяет себя сама.
	if err := tx.Validate(); err != nil {
		return Transaction{}, err
	}
	tx.Category = normalizeCategory(tx.Category)
	tx.Date = toDate(tx.Date)
	tx.Amount = roundCents(tx.Amount) // как NUMERIC(14,2) в БД

	ctx, cancel := opContext()
	defer cancel()
	return getStore().createTransaction(ctx, tx)
}

// ListTransactions возвращает все транзакции, новые первыми
// (ORDER BY date DESC, id DESC).
func ListTransactions() ([]Transaction, error) {
	ctx, cancel := opContext()
	defer cancel()
	return getStore().listTransactions(ctx)
}

// SpentByCategory возвращает сумму всех транзакций категории.
func SpentByCategory(category string) (float64, error) {
	ctx, cancel := opContext()
	defer cancel()
	return getStore().spentByCategory(ctx, normalizeCategory(category))
}

// SetBudget валидирует бюджет и добавляет его или обновляет лимит (UPSERT).
// После записи сбрасывает кеш списка бюджетов.
func SetBudget(b Budget) error {
	if err := b.Validate(); err != nil {
		return err
	}
	b.Category = normalizeCategory(b.Category)
	b.Limit = roundCents(b.Limit)

	ctx, cancel := opContext()
	defer cancel()
	if err := getStore().setBudget(ctx, b); err != nil {
		return err
	}
	if c := getCache(); c != nil {
		if err := c.Del(ctx, budgetsCacheKey); err != nil {
			log.Printf("ledger: не удалось сбросить кеш %s: %v", budgetsCacheKey, err)
		}
	}
	return nil
}

// GetBudget возвращает бюджет категории и признак его наличия.
func GetBudget(category string) (Budget, bool, error) {
	ctx, cancel := opContext()
	defer cancel()
	return getStore().getBudget(ctx, normalizeCategory(category))
}

// ListBudgets возвращает все бюджеты, отсортированные по категории.
// Результат кешируется в Redis (ключ budgets:all, TTL 30 секунд), если кеш подключён.
func ListBudgets() ([]Budget, error) {
	ctx, cancel := opContext()
	defer cancel()

	c := getCache()
	if c != nil {
		var cached []Budget
		hit, err := c.GetJSON(ctx, budgetsCacheKey, &cached)
		if err != nil {
			log.Printf("ledger: ошибка чтения кеша %s, читаем из БД: %v", budgetsCacheKey, err)
		} else if hit {
			return cached, nil
		}
	}

	budgets, err := getStore().listBudgets(ctx)
	if err != nil {
		return nil, err
	}
	if c != nil {
		if err := c.SetJSON(ctx, budgetsCacheKey, budgets, budgetsCacheTTL); err != nil {
			log.Printf("ledger: не удалось записать кеш %s: %v", budgetsCacheKey, err)
		}
	}
	return budgets, nil
}

// checkBudget — бизнес-правило: потраченное вместе с новой суммой
// не должно превышать лимит. Общее для всех хранилищ.
func checkBudget(b Budget, spent, amount float64) error {
	if exceedsLimit(spent+amount, b.Limit) {
		return fmt.Errorf("%w: категория %q, лимит %.2f, уже потрачено %.2f, транзакция %.2f (доступно %.2f)",
			ErrBudgetExceeded, b.Category, b.Limit, spent, amount, b.Limit-spent)
	}
	return nil
}

// exceedsLimit сравнивает суммы с точностью до копеек. Так погрешность float64
// не помешает уложиться ровно в лимит (например, 0.1 + 0.2 при лимите 0.3).
func exceedsLimit(total, limit float64) bool {
	return math.Round(total*100) > math.Round(limit*100)
}

// normalizeCategory приводит категорию к виду, в котором она хранится:
// без пробелов по краям и в нижнем регистре. Поэтому «Еда», «еда» и « ЕДА »
// — одна категория, а UNIQUE(category) в budgets защищает от дублей.
func normalizeCategory(category string) string {
	return strings.ToLower(strings.TrimSpace(category))
}

// toDate отбрасывает время суток: в БД дата хранится как DATE.
func toDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func opContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), opTimeout)
}
