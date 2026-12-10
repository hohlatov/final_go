package service

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"ledger/internal/domain"
)

const (
	// DefaultImportWorkers — число воркеров импорта, если вызывающий не указал своё.
	DefaultImportWorkers = 4
	// MaxImportWorkers — верхняя граница: пул БД всё равно ограничен 10 соединениями.
	MaxImportWorkers = 16
)

// importJob — задание для воркера: элемент входного массива и его индекс.
type importJob struct {
	index int
	tx    domain.Transaction
}

// importResult — итог обработки одного задания: err == nil — транзакция сохранена.
type importResult struct {
	index int
	err   error
}

// ImportTransactions — конвейер на каналах:
//
//	producer ──jobs──► N воркеров ──results──► collector ──► ImportSummary
//
// Этапы конвейера:
//   - producer по одному отправляет элементы массива в канал jobs и закрывает его,
//     когда задания кончились (или ctx отменён);
//   - каждый воркер читает jobs до закрытия, вызывает AddTransaction (валидация,
//     правило бюджета, запись в БД в одной транзакции хранилища) и отправляет итог
//     в results; перед каждым заданием проверяет ctx.Done();
//   - отдельная горутина ждёт воркеров через sync.WaitGroup и закрывает results;
//   - collector читает results до закрытия: считает accepted/rejected через
//     atomic.AddInt64 и собирает срез ошибок. Срез пополняет только collector,
//     поэтому гонок по нему нет; счётчики атомарные, потому что их одновременно
//     читает heartbeat, показывающий прогресс.
//
// Метод возвращается только после завершения всех горутин конвейера.
func (s *ledger) ImportTransactions(ctx context.Context, txs []domain.Transaction, workers int) (domain.ImportSummary, error) {
	workers = importWorkers(workers, len(txs))
	total := len(txs)
	start := time.Now()

	var accepted, rejected int64 // меняются только через atomic
	processed := func() int64 { return atomic.LoadInt64(&accepted) + atomic.LoadInt64(&rejected) }

	s.log.Printf("ledger: импорт: %d транзакций, воркеров: %d", total, workers)
	stopHeartbeat := s.startHeartbeat(ctx, "ledger: импорт", func() string {
		return fmt.Sprintf("обработано %d из %d", processed(), total)
	})

	jobs := make(chan importJob)
	results := make(chan importResult)

	// Producer: задания по одному; при отмене перестаёт отправлять.
	go func() {
		defer close(jobs)
		for i, tx := range txs {
			select {
			case jobs <- importJob{index: i, tx: tx}:
			case <-ctx.Done():
				return
			}
		}
	}()

	// Пул воркеров.
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.importWorker(ctx, jobs, results)
		}()
	}

	// results закрывается только после того, как все воркеры вышли.
	go func() {
		wg.Wait()
		close(results)
	}()

	// Collector: единственный, кто пишет в errs.
	var errs []domain.ImportError
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for r := range results {
			if r.err == nil {
				atomic.AddInt64(&accepted, 1)
				continue
			}
			atomic.AddInt64(&rejected, 1)
			errs = append(errs, domain.ImportError{Index: r.index, Err: r.err})
		}
	}()

	<-collected // после этого все горутины конвейера завершены, errs читать безопасно
	stopHeartbeat()

	sort.Slice(errs, func(i, j int) bool { return errs[i].Index < errs[j].Index })
	summary := domain.ImportSummary{
		Total:    total,
		Accepted: atomic.LoadInt64(&accepted),
		Rejected: atomic.LoadInt64(&rejected),
		Errors:   errs,
	}
	if summary.Errors == nil {
		summary.Errors = []domain.ImportError{}
	}
	if summary.Accepted > 0 { // и при отмене: принятые транзакции уже сохранены
		s.invalidateReports(ctx, fmt.Sprintf("импортировано транзакций: %d", summary.Accepted))
	}

	if err := ctx.Err(); err != nil {
		s.log.Printf("ledger: импорт прерван по ctx.Done() (%v): принято %d, отклонено %d, не обработано %d из %d; все воркеры завершены",
			err, summary.Accepted, summary.Rejected, summary.NotProcessed(), total)
		return summary, fmt.Errorf("импорт прерван: принято %d, отклонено %d, не обработано %d из %d: %w",
			summary.Accepted, summary.Rejected, summary.NotProcessed(), total, err)
	}
	s.log.Printf("ledger: импорт завершён за %s: принято %d, отклонено %d из %d",
		time.Since(start).Round(time.Microsecond), summary.Accepted, summary.Rejected, total)
	return summary, nil
}

// importWorker обрабатывает задания, пока канал jobs не закрыт или ctx не отменён.
func (s *ledger) importWorker(ctx context.Context, jobs <-chan importJob, results chan<- importResult) {
	for job := range jobs {
		select {
		case <-ctx.Done():
			return // запрос отменён или истёк таймаут — оставшиеся задания не берём
		default:
		}

		_, err := s.addTransaction(ctx, job.tx)
		if err != nil && ctx.Err() != nil {
			// Запись оборвана отменой (транзакция БД откатилась): элемент не
			// отклонён по своей вине, а просто не обработан.
			return
		}
		// collector читает results до закрытия канала, поэтому отправка не зависнет.
		results <- importResult{index: job.index, err: err}
	}
}

// importWorkers приводит число воркеров к допустимому: не меньше 1, не больше
// MaxImportWorkers и не больше числа заданий (лишние воркеры не нужны).
func importWorkers(workers, jobs int) int {
	if workers <= 0 {
		workers = DefaultImportWorkers
	}
	workers = min(workers, MaxImportWorkers, max(jobs, 1))
	return workers
}
