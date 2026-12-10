package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	ledgerv1 "gateway/ledger/v1"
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

// ToProto формирует gRPC-запрос к Ledger. Поля не проверяются: формат даты,
// сумму и категорию проверяет Ledger (INVALID_ARGUMENT → 400). Пустая дата —
// сегодня по часам Ledger.
func (r CreateTransactionRequest) ToProto() *ledgerv1.CreateTransactionRequest {
	return &ledgerv1.CreateTransactionRequest{
		Amount:      r.Amount,
		Category:    r.Category,
		Description: r.Description,
		Date:        strings.TrimSpace(r.Date),
	}
}

// ToProto формирует gRPC-запрос SetBudget.
func (r CreateBudgetRequest) ToProto() *ledgerv1.CreateBudgetRequest {
	return &ledgerv1.CreateBudgetRequest{Category: r.Category, Limit: r.Limit}
}

// NewTransactionResponse преобразует транзакцию из ответа Ledger в DTO.
func NewTransactionResponse(tx *ledgerv1.Transaction) TransactionResponse {
	return TransactionResponse{
		ID:          int(tx.GetId()),
		Amount:      tx.GetAmount(),
		Category:    tx.GetCategory(),
		Description: tx.GetDescription(),
		Date:        tx.GetDate(),
	}
}

// NewTransactionResponses преобразует список транзакций.
// Для пустого списка возвращает пустой срез, а не nil, чтобы в JSON был [], а не null.
func NewTransactionResponses(txs []*ledgerv1.Transaction) []TransactionResponse {
	result := make([]TransactionResponse, 0, len(txs))
	for _, tx := range txs {
		result = append(result, NewTransactionResponse(tx))
	}
	return result
}

// NewBudgetResponse преобразует бюджет из ответа Ledger в DTO.
func NewBudgetResponse(b *ledgerv1.Budget) BudgetResponse {
	return BudgetResponse{Category: b.GetCategory(), Limit: b.GetLimit()}
}

// ReportSummaryResponse — ответ GET /api/reports/summary.
type ReportSummaryResponse struct {
	From       string                    `json:"from"`
	To         string                    `json:"to"`
	Total      float64                   `json:"total"`
	Categories []CategorySummaryResponse `json:"categories"`

	BudgetLimit       float64 `json:"budget_limit"`        // сумма лимитов всех бюджетов
	BudgetSpent       float64 `json:"budget_spent"`        // потрачено за период в категориях с бюджетом
	BudgetUsedPercent float64 `json:"budget_used_percent"` // budget_spent / budget_limit * 100
}

// CategorySummaryResponse — итог по категории в отчёте. Limit и BudgetUsedPercent
// есть, только если у категории задан бюджет.
type CategorySummaryResponse struct {
	Category          string   `json:"category"`
	Total             float64  `json:"total"`
	Count             int      `json:"count"`
	Limit             *float64 `json:"limit,omitempty"`
	BudgetUsedPercent *float64 `json:"budget_used_percent,omitempty"`
}

// NewReportSummaryResponse преобразует отчёт Ledger (категории без данных дают []).
// Порядок категорий и количество берутся из categories; totals — та же информация
// в виде карты, в HTTP-ответе она не нужна.
func NewReportSummaryResponse(r *ledgerv1.ReportSummaryResponse) ReportSummaryResponse {
	resp := ReportSummaryResponse{
		From:       r.GetFrom(),
		To:         r.GetTo(),
		Total:      r.GetTotal(),
		Categories: make([]CategorySummaryResponse, 0, len(r.GetCategories())),

		BudgetLimit:       r.GetBudgetLimit(),
		BudgetSpent:       r.GetBudgetSpent(),
		BudgetUsedPercent: r.GetBudgetUsedPercent(),
	}
	for _, c := range r.GetCategories() {
		cs := CategorySummaryResponse{Category: c.GetCategory(), Total: c.GetTotal(), Count: int(c.GetCount())}
		if c.GetLimit() > 0 {
			limit, pct := c.GetLimit(), c.GetBudgetUsedPercent()
			cs.Limit, cs.BudgetUsedPercent = &limit, &pct
		}
		resp.Categories = append(resp.Categories, cs)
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
func NewBudgetResponses(bs []*ledgerv1.Budget) []BudgetResponse {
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
	Line  int    `json:"line,omitempty"` // номер строки CSV-файла (заголовок — 1); только для импорта CSV
	Index int    `json:"index"`          // индекс элемента массива (для CSV — строки данных), с нуля
	Error string `json:"error"`
}

// NewBulkImportResponse преобразует сводку импорта из ответа Ledger.
// Индексы ошибок — индексы элементов массива запроса; errors всегда массив.
func NewBulkImportResponse(r *ledgerv1.ImportTransactionsResponse) BulkImportResponse {
	resp := BulkImportResponse{
		Total:    int(r.GetTotal()),
		Accepted: r.GetAccepted(),
		Rejected: r.GetRejected(),
		Errors:   make([]BulkImportError, 0, len(r.GetErrors())),
	}
	for _, e := range r.GetErrors() {
		resp.Errors = append(resp.Errors, BulkImportError{Line: int(e.GetLine()), Index: int(e.GetIndex()), Error: e.GetError()})
	}
	return resp
}
