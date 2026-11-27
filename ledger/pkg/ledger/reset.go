package ledger

// Reset очищает хранилище транзакций и бюджетов.
//
// Предназначена для тестов: данные хранятся в глобальных переменных пакета,
// и без очистки сценарии влияли бы друг на друга. Вызывайте в начале теста
// или в t.Cleanup(ledger.Reset).
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	transactions = make([]Transaction, 0)
	budgets = make(map[string]Budget)
}
