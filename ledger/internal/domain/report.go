package domain

// CategorySummary — итог по одной категории за период.
type CategorySummary struct {
	Category string  `json:"category"`
	Total    float64 `json:"total"`
	Count    int     `json:"count"`
}

// ReportSummary — отчёт о расходах за период [From, To] включительно.
type ReportSummary struct {
	From       string            `json:"from"` // ГГГГ-ММ-ДД
	To         string            `json:"to"`   // ГГГГ-ММ-ДД
	Total      float64           `json:"total"`
	Categories []CategorySummary `json:"categories"`

	// FromCache — true, если отчёт взят из кеша (cache hit). В кеш не сохраняется.
	FromCache bool `json:"-"`
}
