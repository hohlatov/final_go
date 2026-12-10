// Package service — бизнес-логика Ledger.
//
// Service — интерфейс приложения, которым пользуется внешний слой (Gateway).
// Реализация получает репозитории через конструктор New и обращается к
// данным только через доменные интерфейсы. Конкретные хранилища (PostgreSQL,
// память, Redis) пакету неизвестны: их выбирает и собирает internal/app.
//
// Здесь сосредоточена вся логика: валидация сущностей, нормализация
// (категория, дата, копейки), правило бюджета, построение отчёта.
//
// Файлы пакета:
//   - service.go — интерфейс Service и операции с бюджетами и транзакциями;
//   - rules.go   — бизнес-правило бюджета и преобразования данных;
//   - report.go  — отчёт за период: параллельный расчёт по категориям, heartbeat, кеш;
//   - options.go — необязательные настройки (логгер, интервал heartbeat);
//   - loader.go  — загрузка бюджетов из JSON;
//   - import.go  — пакетный импорт транзакций: каналы jobs/results, пул воркеров, коллектор.
package service

import (
	"context"
	"fmt"
	"io"
	"log"
	"time"

	"ledger/internal/domain"
)

// Service — операции Ledger, доступные внешнему слою.
type Service interface {
	// SetBudget валидирует бюджет и добавляет его или обновляет лимит.
	// Возвращает бюджет в том виде, в каком он сохранён (категория нормализована).
	SetBudget(ctx context.Context, b domain.Budget) (domain.Budget, error)
	// GetBudget возвращает бюджет категории; ok == false, если его нет.
	GetBudget(ctx context.Context, category string) (b domain.Budget, ok bool, err error)
	// ListBudgets возвращает все бюджеты, отсортированные по категории.
	ListBudgets(ctx context.Context) ([]domain.Budget, error)
	// LoadBudgets читает JSON-массив бюджетов из r и сохраняет их.
	LoadBudgets(ctx context.Context, r io.Reader) error

	// AddTransaction валидирует транзакцию, проверяет бюджет категории и сохраняет её.
	// Возвращает сохранённую транзакцию с ID. Ошибки: *domain.ValidationError —
	// данные некорректны; обёртка domain.ErrBudgetExceeded — превышен бюджет.
	AddTransaction(ctx context.Context, tx domain.Transaction) (domain.Transaction, error)
	// ListTransactions возвращает все транзакции, новые первыми.
	ListTransactions(ctx context.Context) ([]domain.Transaction, error)
	// ListTransactionsInPeriod возвращает транзакции за период [from, to], новые первыми.
	// Нулевая граница означает «без ограничения». Ошибка domain.ErrInvalidPeriod —
	// обе границы заданы и from позже to. Нужен для выгрузки в CSV.
	ListTransactionsInPeriod(ctx context.Context, from, to time.Time) ([]domain.Transaction, error)
	// SpentByCategory возвращает сумму транзакций категории.
	SpentByCategory(ctx context.Context, category string) (float64, error)

	// ImportTransactions импортирует пакет транзакций конкурентно: workers воркеров
	// читают задания из канала, и каждое проходит те же проверки, что AddTransaction
	// (валидация, бюджет). Отклонённые элементы не прерывают импорт: они попадают
	// в ImportSummary.Errors с индексом. workers ≤ 0 — DefaultImportWorkers,
	// больше MaxImportWorkers — MaxImportWorkers. При отмене ctx возвращает
	// частичную сводку и ошибку, оборачивающую ctx.Err(); уже принятые
	// транзакции остаются сохранёнными.
	ImportTransactions(ctx context.Context, txs []domain.Transaction, workers int) (domain.ImportSummary, error)

	// GetReportSummary возвращает расходы по категориям за период [from, to].
	// Суммы категорий считаются параллельно. Ошибка domain.ErrInvalidPeriod —
	// from позже to; при отмене ctx возвращается ошибка, оборачивающая ctx.Err().
	GetReportSummary(ctx context.Context, from, to time.Time) (domain.ReportSummary, error)
}

// ledger — реализация Service.
type ledger struct {
	budgets  domain.BudgetRepository
	expenses domain.ExpenseRepository
	tx       domain.TxManager
	reports  domain.ReportCache // nil — без кеша отчётов
	now      func() time.Time

	log       *log.Logger
	heartbeat time.Duration // интервал сообщений «идёт расчёт» во время отчёта
}

// New собирает сервис из зависимостей.
//
// budgets, expenses и tx обязательны. reports может быть nil: тогда отчёты
// всегда считаются в хранилище. opts — необязательные настройки (см. options.go).
func New(budgets domain.BudgetRepository, expenses domain.ExpenseRepository,
	tx domain.TxManager, reports domain.ReportCache, opts ...Option) Service {
	if budgets == nil || expenses == nil || tx == nil {
		panic("service.New: budgets, expenses и tx обязательны")
	}
	s := &ledger{
		budgets: budgets, expenses: expenses, tx: tx, reports: reports, now: time.Now,
		log: log.Default(), heartbeat: DefaultHeartbeatInterval,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *ledger) SetBudget(ctx context.Context, b domain.Budget) (domain.Budget, error) {
	if err := b.Validate(); err != nil {
		return domain.Budget{}, err
	}
	b = normalizeBudget(b)
	if err := s.budgets.Upsert(ctx, b); err != nil {
		return domain.Budget{}, err
	}
	// В отчёте есть процент выполнения бюджета: старые отчёты больше не верны.
	s.invalidateReports(ctx, "изменён бюджет "+b.Category)
	return b, nil
}

func (s *ledger) GetBudget(ctx context.Context, category string) (domain.Budget, bool, error) {
	return s.budgets.GetByCategory(ctx, normalizeCategory(category))
}

func (s *ledger) ListBudgets(ctx context.Context) ([]domain.Budget, error) {
	return s.budgets.List(ctx)
}

// AddTransaction сохраняет транзакцию (см. addTransaction) и сбрасывает кеш
// отчётов: следующий отчёт за любой период учтёт новую трату.
func (s *ledger) AddTransaction(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	saved, err := s.addTransaction(ctx, tx)
	if err != nil {
		return domain.Transaction{}, err
	}
	s.invalidateReports(ctx, "новая транзакция")
	return saved, nil
}

// addTransaction: сначала валидация сущности, затем бизнес-правило бюджета
// «потрачено + новая сумма ≤ лимит», затем запись. Кеш отчётов не трогает:
// пакетный импорт сбрасывает его один раз в конце, а не на каждый элемент.
//
// Проверка и запись выполняются внутри TxManager.WithinTx: бюджет категории
// блокируется, поэтому параллельные запросы не могут вместе превысить лимит.
func (s *ledger) addTransaction(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	if tx.Date.IsZero() {
		tx.Date = s.now()
	}
	if err := tx.Validate(); err != nil {
		return domain.Transaction{}, err
	}
	tx = normalizeTransaction(tx)

	var saved domain.Transaction
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		budget, ok, err := s.budgets.GetByCategory(ctx, tx.Category)
		if err != nil {
			return err
		}
		if ok { // категория без бюджета не ограничена
			spent, err := s.expenses.SumByCategory(ctx, tx.Category)
			if err != nil {
				return err
			}
			if err := checkBudget(budget, spent, tx.Amount); err != nil {
				return err
			}
		}
		saved, err = s.expenses.Add(ctx, tx)
		return err
	})
	if err != nil {
		return domain.Transaction{}, err
	}
	return saved, nil
}

func (s *ledger) ListTransactions(ctx context.Context) ([]domain.Transaction, error) {
	return s.expenses.List(ctx)
}

func (s *ledger) ListTransactionsInPeriod(ctx context.Context, from, to time.Time) ([]domain.Transaction, error) {
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return nil, fmt.Errorf("%w: %s — %s", domain.ErrInvalidPeriod,
			from.Format(domain.DateLayout), to.Format(domain.DateLayout))
	}
	all, err := s.expenses.List(ctx)
	if err != nil {
		return nil, err
	}
	from, to = toDate(from), toDate(to)
	result := make([]domain.Transaction, 0, len(all))
	for _, tx := range all {
		if inPeriod(tx.Date, from, to) {
			result = append(result, tx)
		}
	}
	return result, nil
}

// invalidateReports удаляет готовые отчёты из кеша. Ошибка Redis не ломает
// запись: она уже сохранена, а устаревший отчёт истечёт по TTL.
// Сброс выполняется и после отмены ctx — данные к этому моменту уже в БД.
func (s *ledger) invalidateReports(ctx context.Context, reason string) {
	if s.reports == nil {
		return
	}
	if err := s.reports.InvalidateReports(context.WithoutCancel(ctx)); err != nil {
		s.log.Printf("ledger: не удалось сбросить кеш отчётов (%s): %v", reason, err)
		return
	}
	s.log.Printf("ledger: кеш отчётов сброшен: %s", reason)
}

func (s *ledger) SpentByCategory(ctx context.Context, category string) (float64, error) {
	return s.expenses.SumByCategory(ctx, normalizeCategory(category))
}
