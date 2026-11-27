package ledger

import "fmt"

// Reset очищает хранилище транзакций и бюджетов и связанные ключи кеша.
//
// Только для тестов! С PostgreSQL выполняет TRUNCATE expenses, budgets,
// поэтому тесты, работающие с БД, используют отдельную базу (TEST_DATABASE_URL).
// Вызывайте в начале теста или в t.Cleanup(ledger.Reset).
// При ошибке паникует, чтобы тест не продолжился на грязных данных.
func Reset() {
	ctx, cancel := opContext()
	defer cancel()

	if err := getStore().reset(ctx); err != nil {
		panic(fmt.Sprintf("ledger.Reset: %v", err))
	}
	if c := getCache(); c != nil {
		if err := c.Del(ctx, budgetsCacheKey); err != nil {
			panic(fmt.Sprintf("ledger.Reset: %v", err))
		}
		if err := c.DelPrefix(ctx, "report:summary:"); err != nil {
			panic(fmt.Sprintf("ledger.Reset: %v", err))
		}
	}
}
