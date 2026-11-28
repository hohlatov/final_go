// Package ledger — публичный вход в Ledger для других модулей (Gateway).
//
// Go запрещает импортировать пакеты internal/ из другого модуля, поэтому
// Gateway не может напрямую взять ledger/internal/service и ledger/internal/app.
// Этот пакет открывает ровно то, что нужно внешнему слою:
//
//   - интерфейс сервиса Service;
//   - фабрику New, которая возвращает готовый сервис и функцию закрытия;
//   - доменные типы и ошибки из сигнатур Service (это псевдонимы, а не копии,
//     поэтому errors.Is и errors.As работают как с оригиналами).
//
// Репозитории, database/sql, pgx и Redis отсюда не видны: они остаются в internal/.
package ledger

import (
	"context"

	"ledger/internal/app"
	"ledger/internal/domain"
	"ledger/internal/service"
)

// Service — интерфейс приложения Ledger (см. ledger/internal/service).
type Service = service.Service

// Доменные типы, которые встречаются в методах Service.
type (
	Transaction     = domain.Transaction
	Budget          = domain.Budget
	ReportSummary   = domain.ReportSummary
	CategorySummary = domain.CategorySummary
	ValidationError = domain.ValidationError
	ImportSummary   = domain.ImportSummary
	ImportError     = domain.ImportError
)

// Ограничения пакетного импорта (Service.ImportTransactions).
const (
	DefaultImportWorkers = service.DefaultImportWorkers
	MaxImportWorkers     = service.MaxImportWorkers
)

// Ошибки, которые внешний слой различает через errors.Is.
var (
	ErrBudgetExceeded = domain.ErrBudgetExceeded
	ErrInvalidPeriod  = domain.ErrInvalidPeriod
)

// New — фабрика Ledger. Читает конфигурацию из окружения (DATABASE_URL или
// DB_*, REDIS_*), подключается к PostgreSQL с Ping через ctx, подключает Redis,
// если он доступен, и собирает сервис.
//
// Возвращает сервис и функцию close для освобождения ресурсов. При ошибке
// подключения возвращает err. Миграции не запускает.
func New(ctx context.Context) (Service, func() error, error) {
	return app.New(ctx)
}

// NewInMemory возвращает сервис с хранилищем в памяти, без БД и кеша.
// Для тестов внешнего слоя.
func NewInMemory() Service {
	return app.NewInMemory()
}
