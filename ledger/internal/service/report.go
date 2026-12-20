package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"ledger/internal/domain"
)

// GetReportSummary возвращает сумму расходов по категориям за период.
//
// Сначала отчёт ищется в кеше (cache hit — сразу ответ). При промахе отчёт
// считается конкурентно (см. calculateReport), сохраняется в кеш и возвращается.
// Если кеш недоступен или не подключён, отчёт просто считается в хранилище.
func (s *ledger) GetReportSummary(ctx context.Context, from, to time.Time) (domain.ReportSummary, error) {
	from, to = toDate(from), toDate(to)
	period := from.Format(domain.DateLayout) + " — " + to.Format(domain.DateLayout)
	if from.After(to) {
		return domain.ReportSummary{}, fmt.Errorf("%w: %s", domain.ErrInvalidPeriod, period)
	}
	if user := domain.UserFrom(ctx); user != 0 { // для логов
		period += fmt.Sprintf(" (пользователь %d)", user)
	}

	readFailed := false // кеш не ответил — после расчёта не пишем в него
	var version int64   // версия данных до расчёта: под ней отчёт и сохраняется
	if s.reports != nil {
		cached, v, hit, err := s.reports.GetReport(ctx, from, to)
		version = v
		switch {
		case err != nil && ctx.Err() != nil:
			return domain.ReportSummary{}, fmt.Errorf("отчёт за %s прерван: %w", period, ctx.Err())
		case err != nil:
			readFailed = true
			s.log.Printf("ledger: ошибка чтения кеша отчёта %s, считаем в БД: %v", period, err)
		case hit:
			s.log.Printf("ledger: отчёт за %s: cache hit", period)
			cached.FromCache = true
			return cached, nil
		}
	}

	report, err := s.calculateReport(ctx, from, to, period)
	if err != nil {
		return domain.ReportSummary{}, err
	}

	switch {
	case s.reports == nil:
	case readFailed:
		s.reports.SkipReport()
	default:
		if err := s.reports.SetReport(ctx, version, from, to, report); err != nil {
			s.log.Printf("ledger: не удалось записать кеш отчёта %s: %v", period, err)
		} else {
			s.log.Printf("ledger: отчёт за %s: cache miss, посчитан в БД и сохранён в кеш", period)
		}
	}
	return report, nil
}

// calculateReport считает отчёт конкурентно:
//
//  1. получает список категорий за период (SELECT DISTINCT);
//  2. для каждой категории запускает горутину, которая считает её сумму за период;
//     завершение координирует sync.WaitGroup;
//  3. пока горутины работают, фоновая горутина с time.Ticker пишет heartbeat в лог;
//  4. после ожидания результаты собираются в одном месте.
//
// Гонок по общей структуре нет: каждая горутина пишет только в свой элемент
// заранее выделенных срезов results[i] и errs[i], а читаются они после wg.Wait().
//
// Все обращения к хранилищу получают ctx. При его отмене запросы к БД
// прерываются драйвером, горутины, которые ещё не начали запрос, выходят сразу,
// а метод дожидается их всех и останавливает heartbeat — после возврата
// никаких горутин отчёта не остаётся.
func (s *ledger) calculateReport(ctx context.Context, from, to time.Time, period string) (domain.ReportSummary, error) {
	start := time.Now()

	categories, err := s.expenses.CategoriesInPeriod(ctx, from, to)
	if err != nil {
		return domain.ReportSummary{}, s.reportError(ctx, period, err)
	}
	s.log.Printf("ledger: отчёт за %s: расчёт по %d категориям, по горутине на категорию", period, len(categories))

	stopHeartbeat := s.startHeartbeat(ctx, "ledger: отчёт за "+period, func() string { return "идёт расчёт…" })

	results := make([]domain.CategorySummary, len(categories))
	errs := make([]error, len(categories))
	var wg sync.WaitGroup
	for i, category := range categories {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ctx.Err(); err != nil { // отменено до начала — не идём в БД
				errs[i] = err
				return
			}
			results[i], errs[i] = s.expenses.SumByCategoryInPeriod(ctx, category, from, to)
		}()
	}
	wg.Wait()
	stopHeartbeat()

	// Отмена важнее отдельных ошибок: при таймауте горутины вернут ошибки
	// драйвера, но причина одна — ctx.Done().
	if ctx.Err() != nil {
		return domain.ReportSummary{}, s.reportError(ctx, period, ctx.Err())
	}
	for _, err := range errs {
		if err != nil {
			return domain.ReportSummary{}, s.reportError(ctx, period, err)
		}
	}

	report := domain.ReportSummary{
		From:       from.Format(domain.DateLayout),
		To:         to.Format(domain.DateLayout),
		Categories: make([]domain.CategorySummary, 0, len(results)),
	}
	for _, r := range results {
		report.Categories = append(report.Categories, r)
		report.Total += r.Total
	}
	report.Total = roundCents(report.Total)

	// Процент выполнения бюджета: List идёт через кеш budgets:all, если он подключён.
	budgets, err := s.budgets.List(ctx)
	if err != nil {
		return domain.ReportSummary{}, s.reportError(ctx, period, err)
	}
	report = applyBudgets(report, budgets)
	s.log.Printf("ledger: отчёт за %s: готов за %s", period, time.Since(start).Round(time.Microsecond))
	return report, nil
}

// startHeartbeat запускает фоновую горутину, которая раз в s.heartbeat пишет
// в лог «<prefix>: <progress()> (<прошло>)». Горутина завершается при отмене ctx
// или по вызову возвращённой функции stop; stop ждёт её завершения, поэтому
// после stop() тикер гарантированно остановлен.
//
// progress вызывается из горутины heartbeat, поэтому данные, которые он читает,
// должны быть потокобезопасными (например, атомарные счётчики импорта).
func (s *ledger) startHeartbeat(ctx context.Context, prefix string, progress func() string) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	start := time.Now()

	go func() {
		defer close(finished)
		ticker := time.NewTicker(s.heartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.log.Printf("%s: %s (%s)", prefix, progress(), time.Since(start).Round(time.Millisecond))
			case <-ctx.Done():
				s.log.Printf("%s: heartbeat остановлен — контекст отменён (%v)", prefix, ctx.Err())
				return
			case <-done:
				// Расчёт мог закончиться из-за отмены ctx раньше, чем select
				// увидел ctx.Done(): сообщение об остановке должно быть и тогда.
				if ctx.Err() != nil {
					s.log.Printf("%s: heartbeat остановлен — контекст отменён (%v)", prefix, ctx.Err())
				}
				return
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		<-finished
	}
}

// reportError оформляет ошибку расчёта. Для отмены контекста пишет в лог,
// что расчёт оборван по ctx.Done() и горутины завершены, и оборачивает
// ctx.Err(), чтобы вызывающий код мог проверить errors.Is(err, context.DeadlineExceeded).
func (s *ledger) reportError(ctx context.Context, period string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		s.log.Printf("ledger: отчёт за %s: расчёт прерван по ctx.Done() (%v), все горутины завершены", period, ctxErr)
		return fmt.Errorf("отчёт за %s прерван: %w", period, ctxErr)
	}
	return err
}
