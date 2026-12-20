package domain

import (
	"context"
	"time"
)

// Контракты доступа к данным. Они описывают, что нужно бизнес-логике,
// а не то, как данные хранятся: в интерфейсах нет SQL, таблиц и ключей Redis.
//
// Все методы принимают ctx и должны прекращать работу при его отмене:
// так отмена HTTP-запроса или таймаут прерывают и обращения к хранилищу.
//
// Реализации получают уже провалидированные и нормализованные сущности
// (категория в нижнем регистре, дата без времени, суммы с точностью до копеек):
// это делает сервис.

// BudgetRepository — хранилище бюджетов.
type BudgetRepository interface {
	// Upsert добавляет бюджет или обновляет лимит, если бюджет категории уже есть.
	Upsert(ctx context.Context, b Budget) error

	// GetByCategory возвращает бюджет категории; ok == false, если его нет.
	// Внутри TxManager.WithinTx бюджет блокируется до конца транзакции,
	// чтобы параллельные проверки лимита одной категории шли по очереди.
	GetByCategory(ctx context.Context, category string) (b Budget, ok bool, err error)

	// List возвращает все бюджеты, отсортированные по категории.
	List(ctx context.Context) ([]Budget, error)
}

// ExpenseRepository — хранилище расходов (транзакций).
type ExpenseRepository interface {
	// Add сохраняет транзакцию и возвращает её с присвоенным ID.
	Add(ctx context.Context, tx Transaction) (Transaction, error)

	// List возвращает все транзакции, новые первыми (по дате, затем по ID).
	List(ctx context.Context) ([]Transaction, error)

	// SumByCategory возвращает сумму всех транзакций категории (0, если их нет).
	SumByCategory(ctx context.Context, category string) (float64, error)

	// CategoriesInPeriod возвращает категории, по которым есть расходы за период
	// [from, to] включительно, по алфавиту. Пустой период — пустой срез, не nil.
	CategoriesInPeriod(ctx context.Context, from, to time.Time) ([]string, error)

	// SumByCategoryInPeriod возвращает сумму и количество расходов категории
	// за период [from, to] включительно.
	SumByCategoryInPeriod(ctx context.Context, category string, from, to time.Time) (CategorySummary, error)
}

// TxManager выполняет несколько обращений к репозиториям атомарно.
//
// Все вызовы репозиториев внутри fn с переданным ему ctx идут в одной
// транзакции хранилища. Если fn возвращает ошибку, изменения отменяются.
type TxManager interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// DataVersions — версия данных пользователя из ctx. Репозитории увеличивают её
// вместе с каждой записью (в той же транзакции), а кеш включает в ключи: после
// записи прежние значения больше не читаются, и удалять их не нужно.
type DataVersions interface {
	Version(ctx context.Context) (int64, error)
}

// ReportCache — кеш готовых отчётов за период.
// Ошибка кеша не должна ломать отчёт: сервис тогда считает его в хранилище.
type ReportCache interface {
	// GetReport возвращает отчёт за период; ok == false при промахе (cache miss).
	// version — версия данных на момент чтения: при промахе её передают в
	// SetReport. После ошибки сервис не вызывает SetReport в этом запросе.
	GetReport(ctx context.Context, from, to time.Time) (r ReportSummary, version int64, ok bool, err error)

	// SetReport сохраняет отчёт, посчитанный по данным версии не старше version.
	// Если во время расчёта данные изменились, версия уже другая, и такой отчёт
	// никто не прочитает.
	SetReport(ctx context.Context, version int64, from, to time.Time, r ReportSummary) error

	// SkipReport сообщает, что отчёт намеренно не записан: кеш не отвечает.
	SkipReport()
}
