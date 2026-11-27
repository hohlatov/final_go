package api

import (
	"fmt"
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
// проверяет доменный метод Validate, а не HTTP-слой.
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

// NewBudgetResponses преобразует список бюджетов (пустой список даёт []).
func NewBudgetResponses(bs []ledger.Budget) []BudgetResponse {
	result := make([]BudgetResponse, 0, len(bs))
	for _, b := range bs {
		result = append(result, NewBudgetResponse(b))
	}
	return result
}
