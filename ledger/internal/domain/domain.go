// Package domain — ядро Ledger: сущности, их валидация, доменные ошибки и
// контракты доступа к данным.
//
// Пакет не зависит ни от одного другого пакета проекта: ни от БД, ни от Redis,
// ни от HTTP. Остальные слои зависят от него:
//
//	service ──► domain ◄── repository/pg, repository/memory, repository/rediscache
//
// Файлы пакета:
//   - transaction.go — сущность Transaction и её Validate;
//   - budget.go      — сущность Budget и её Validate;
//   - report.go      — отчёт за период (ReportSummary, CategorySummary);
//   - import.go      — итог пакетного импорта (ImportSummary, ImportError);
//   - validation.go  — интерфейс Validatable, CheckValid, ошибки валидации;
//   - repository.go  — интерфейсы репозиториев, транзакций хранилища и кеша отчётов;
//   - domain.go      — доменные ошибки (этот файл).
package domain

import "errors"

// DateLayout — формат даты (ГГГГ-ММ-ДД), в котором дата транзакции хранится
// и передаётся между слоями: в БД это тип DATE.
const DateLayout = "2006-01-02"

// Ошибки бизнес-правил.
var (
	// ErrBudgetExceeded — транзакция нарушает бюджет категории.
	ErrBudgetExceeded = errors.New("budget exceeded")

	// ErrInvalidPeriod — начало периода отчёта позже конца.
	ErrInvalidPeriod = errors.New("начало периода не может быть позже конца")
)
