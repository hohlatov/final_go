package domain

// ImportError — причина, по которой элемент пакетного импорта отклонён.
type ImportError struct {
	Index int   // индекс элемента во входном массиве (с нуля)
	Err   error // *ValidationError, обёртка ErrBudgetExceeded или ошибка хранилища
}

// ImportSummary — итог пакетного импорта транзакций.
//
// Total = Accepted + Rejected + NotProcessed(). Элементы, до которых импорт
// не дошёл из-за отмены контекста, не считаются ни принятыми, ни отклонёнными.
type ImportSummary struct {
	Total    int           // сколько элементов было во входном массиве
	Accepted int64         // сохранены
	Rejected int64         // отклонены (валидация, бюджет, ошибка БД)
	Errors   []ImportError // по одной на отклонённый элемент, по возрастанию Index
}

// NotProcessed — сколько элементов не успели обработать (импорт прерван).
func (s ImportSummary) NotProcessed() int {
	return s.Total - int(s.Accepted) - int(s.Rejected)
}
