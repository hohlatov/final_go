package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"ledger/pkg/ledger"
)

// dateLayout — формат даты в JSON API.
const dateLayout = "2006-01-02"

// CreateTransactionRequest — тело запроса POST /api/transactions.
type CreateTransactionRequest struct {
	Amount      float64 `json:"amount"`
	Category    string  `json:"category"`
	Description string  `json:"description"`
	Date        string  `json:"date"` // ГГГГ-ММ-ДД, необязательно (по умолчанию — сегодня)
}

// TransactionResponse — транзакция в ответах API.
type TransactionResponse struct {
	ID          int     `json:"id"`
	Amount      float64 `json:"amount"`
	Category    string  `json:"category"`
	Description string  `json:"description"`
	Date        string  `json:"date"`
}

// CreateBudgetRequest — тело запроса POST /api/budgets.
type CreateBudgetRequest struct {
	Category string  `json:"category"`
	Limit    float64 `json:"limit"`
}

// BudgetResponse — бюджет в ответах API.
type BudgetResponse struct {
	Category string  `json:"category"`
	Limit    float64 `json:"limit"`
}

// ToDomain преобразует запрос в доменную транзакцию.
// Ошибка возвращается только при неверном формате даты. Остальные поля
// проверяет сервис Ledger (доменный метод Validate), а не HTTP-слой.
func (r CreateTransactionRequest) ToDomain() (ledger.Transaction, error) {
	tx := ledger.Transaction{
		Amount:      r.Amount,
		Category:    r.Category,
		Description: r.Description,
	}

	date := strings.TrimSpace(r.Date)
	if date == "" {
		tx.Date = time.Now()
		return tx, nil
	}
	d, err := time.Parse(dateLayout, date)
	if err != nil {
		return ledger.Transaction{}, fmt.Errorf("поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено %q", r.Date)
	}
	tx.Date = d
	return tx, nil
}

// ToDomain преобразует запрос в доменный бюджет.
func (r CreateBudgetRequest) ToDomain() ledger.Budget {
	return ledger.Budget{Category: r.Category, Limit: r.Limit}
}

// NewTransactionResponse преобразует доменную транзакцию в DTO ответа.
func NewTransactionResponse(tx ledger.Transaction) TransactionResponse {
	return TransactionResponse{
		ID:          tx.ID,
		Amount:      tx.Amount,
		Category:    tx.Category,
		Description: tx.Description,
		Date:        tx.Date.Format(dateLayout),
	}
}

// NewTransactionResponses преобразует список транзакций.
// Для пустого списка возвращает пустой срез, а не nil, чтобы в JSON был [], а не null.
func NewTransactionResponses(txs []ledger.Transaction) []TransactionResponse {
	result := make([]TransactionResponse, 0, len(txs))
	for _, tx := range txs {
		result = append(result, NewTransactionResponse(tx))
	}
	return result
}

// NewBudgetResponse преобразует доменный бюджет в DTO ответа.
func NewBudgetResponse(b ledger.Budget) BudgetResponse {
	return BudgetResponse{Category: b.Category, Limit: b.Limit}
}

// ReportSummaryResponse — ответ GET /api/reports/summary.
type ReportSummaryResponse struct {
	From       string                    `json:"from"`
	To         string                    `json:"to"`
	Total      float64                   `json:"total"`
	Categories []CategorySummaryResponse `json:"categories"`
}

// CategorySummaryResponse — итог по категории в отчёте.
type CategorySummaryResponse struct {
	Category string  `json:"category"`
	Total    float64 `json:"total"`
	Count    int     `json:"count"`
}

// NewReportSummaryResponse преобразует доменный отчёт (категории без данных дают []).
func NewReportSummaryResponse(r ledger.ReportSummary) ReportSummaryResponse {
	resp := ReportSummaryResponse{
		From:       r.From,
		To:         r.To,
		Total:      r.Total,
		Categories: make([]CategorySummaryResponse, 0, len(r.Categories)),
	}
	for _, c := range r.Categories {
		resp.Categories = append(resp.Categories, CategorySummaryResponse(c))
	}
	return resp
}

// parseReportPeriod читает параметры from и to (ГГГГ-ММ-ДД).
// По умолчанию: from — 1-е число текущего месяца, to — сегодня.
func parseReportPeriod(q url.Values, now time.Time) (from, to time.Time, err error) {
	from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	for _, p := range []struct {
		name string
		dst  *time.Time
	}{{"from", &from}, {"to", &to}} {
		v := strings.TrimSpace(q.Get(p.name))
		if v == "" {
			continue
		}
		d, perr := time.Parse(dateLayout, v)
		if perr != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("параметр %q: ожидается дата в формате ГГГГ-ММ-ДД, получено %q", p.name, v)
		}
		*p.dst = d
	}
	return from, to, nil
}

// NewBudgetResponses преобразует список бюджетов (пустой список даёт []).
func NewBudgetResponses(bs []ledger.Budget) []BudgetResponse {
	result := make([]BudgetResponse, 0, len(bs))
	for _, b := range bs {
		result = append(result, NewBudgetResponse(b))
	}
	return result
}

// BulkImportResponse — ответ POST /api/transactions/bulk.
type BulkImportResponse struct {
	Total    int               `json:"total"`    // элементов в запросе
	Accepted int64             `json:"accepted"` // сохранено
	Rejected int64             `json:"rejected"` // отклонено
	Errors   []BulkImportError `json:"errors"`   // по возрастанию index; [] если ошибок нет
}

// BulkImportError — причина отказа по одному элементу массива.
type BulkImportError struct {
	Index int    `json:"index"` // индекс элемента в массиве запроса, с нуля
	Error string `json:"error"`
}
