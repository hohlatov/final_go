package domain

// CategorySummary — итог по одной категории за период.
type CategorySummary struct {
	Category string  `json:"category"`
	Total    float64 `json:"total"`
	Count    int     `json:"count"`

	// Limit — лимит бюджета категории; 0 — бюджета нет.
	Limit float64 `json:"limit"`
	// BudgetUsedPercent — Total / Limit * 100 (процент выполнения бюджета); 0 — бюджета нет.
	BudgetUsedPercent float64 `json:"budget_used_percent"`
}

// ReportSummary — отчёт о расходах за период [From, To] включительно.
//
// В Categories попадают категории с расходами за период и категории с
// бюджетом (у них может быть Total == 0): так видно, сколько бюджета осталось.
type ReportSummary struct {
	From       string            `json:"from"` // ГГГГ-ММ-ДД
	To         string            `json:"to"`   // ГГГГ-ММ-ДД
	Total      float64           `json:"total"`
	Categories []CategorySummary `json:"categories"`

	// BudgetLimit — сумма лимитов всех бюджетов.
	BudgetLimit float64 `json:"budget_limit"`
	// BudgetSpent — потрачено за период в категориях, у которых есть бюджет.
	BudgetSpent float64 `json:"budget_spent"`
	// BudgetUsedPercent — BudgetSpent / BudgetLimit * 100; 0, если бюджетов нет.
	BudgetUsedPercent float64 `json:"budget_used_percent"`

	// FromCache — true, если отчёт взят из кеша (cache hit). В кеш не сохраняется.
	FromCache bool `json:"-"`
}
