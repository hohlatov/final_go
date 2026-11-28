package service

// Тесты пакетного импорта (ДЗ 10): конвейер jobs → воркеры → results → collector.
// Запускайте с -race: тесты гоняют несколько воркеров одновременно.

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ledger/internal/domain"
	"ledger/internal/repository/memory"
)

func TestImportTransactions(t *testing.T) {
	ts := setup(t)
	ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 1000})

	input := []domain.Transaction{
		{Amount: 400, Category: "Еда", Description: "продукты", Date: someDate}, // 0 ok
		{Amount: -5, Category: "кино", Date: someDate},                          // 1 валидация
		{Amount: 300, Category: "транспорт", Date: someDate},                    // 2 ok, без бюджета
		{Amount: 0, Category: "", Date: someDate},                               // 3 валидация (две проблемы)
		{Amount: 1.005, Category: "кино", Date: someDate},                       // 4 валидация (копейки)
		{Amount: 100, Category: "еда"},                                          // 5 ok, дата по умолчанию
	}
	// Один воркер — порядок обработки как во входном массиве.
	summary, err := ts.svc.ImportTransactions(ts.ctx, input, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 6 || summary.Accepted != 3 || summary.Rejected != 3 || summary.NotProcessed() != 0 {
		t.Errorf("сводка %+v", summary)
	}
	var idx []int
	for _, e := range summary.Errors {
		idx = append(idx, e.Index)
		var ve *domain.ValidationError
		if !errors.As(e.Err, &ve) {
			t.Errorf("элемент %d: ожидалась ошибка валидации, получено %v", e.Index, e.Err)
		}
	}
	if len(idx) != 3 || idx[0] != 1 || idx[1] != 3 || idx[2] != 4 {
		t.Errorf("индексы ошибок %v, ожидались [1 3 4]", idx)
	}
	if n := len(ts.listTx(t)); n != 3 {
		t.Errorf("в хранилище %d транзакций, ожидалось 3", n)
	}
	if got := ts.spent(t, "еда"); got != 500 {
		t.Errorf("потрачено на еду %v, ожидалось 500 (категория нормализована)", got)
	}
}

// Правило бюджета соблюдается и при параллельных воркерах: 50 × 50 при лимите 1000
// дают ровно 20 принятых, остальные — budget exceeded. С PostgreSQL проверка идёт
// через SELECT … FOR UPDATE, в памяти — через TxManager.
func TestImportRespectsBudgetConcurrently(t *testing.T) {
	ts := setup(t)
	ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 1000})

	input := make([]domain.Transaction, 50)
	for i := range input {
		input[i] = domain.Transaction{Amount: 50, Category: "еда", Date: someDate}
	}
	summary, err := ts.svc.ImportTransactions(ts.ctx, input, 8)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Accepted != 20 || summary.Rejected != 30 || len(summary.Errors) != 30 {
		t.Fatalf("сводка: принято %d, отклонено %d, ошибок %d; ожидалось 20/30/30",
			summary.Accepted, summary.Rejected, len(summary.Errors))
	}
	seen := map[int]bool{}
	for i, e := range summary.Errors {
		if !errors.Is(e.Err, domain.ErrBudgetExceeded) {
			t.Errorf("элемент %d: %v", e.Index, e.Err)
		}
		if seen[e.Index] || e.Index < 0 || e.Index >= 50 || (i > 0 && summary.Errors[i-1].Index > e.Index) {
			t.Errorf("индексы ошибок должны быть уникальными и по возрастанию: %d", e.Index)
		}
		seen[e.Index] = true
	}
	if got := ts.spent(t, "еда"); got != 1000 {
		t.Errorf("потрачено %v, ожидалось ровно 1000", got)
	}
}

func TestImportEmpty(t *testing.T) {
	ts := setup(t)
	summary, err := ts.svc.ImportTransactions(ts.ctx, nil, 4)
	if err != nil || summary.Total != 0 || summary.Accepted != 0 || summary.Errors == nil || len(summary.Errors) != 0 {
		t.Errorf("пустой импорт: %+v, %v (Errors должен быть пустым срезом, не nil)", summary, err)
	}
}

func TestImportWorkers(t *testing.T) {
	t.Parallel()
	cases := []struct{ workers, jobs, want int }{
		{0, 100, DefaultImportWorkers},
		{-3, 100, DefaultImportWorkers},
		{8, 100, 8},
		{100, 100, MaxImportWorkers},
		{8, 3, 3}, // воркеров не больше, чем заданий
		{4, 0, 1},
	}
	for _, c := range cases {
		if got := importWorkers(c.workers, c.jobs); got != c.want {
			t.Errorf("importWorkers(%d, %d) = %d, ожидалось %d", c.workers, c.jobs, got, c.want)
		}
	}
}

// --- воркеры работают параллельно и останавливаются по ctx ---

// slowAdd — хранилище расходов в памяти с медленной записью; считает,
// сколько записей идёт одновременно.
type slowAdd struct {
	*memory.ExpenseRepository
	delay                     time.Duration
	active, maxActive, called atomic.Int32
}

func (s *slowAdd) Add(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	s.called.Add(1)
	n := s.active.Add(1)
	defer s.active.Add(-1)
	for {
		m := s.maxActive.Load()
		if n <= m || s.maxActive.CompareAndSwap(m, n) {
			break
		}
	}
	select {
	case <-time.After(s.delay):
		return s.ExpenseRepository.Add(ctx, tx)
	case <-ctx.Done(): // как запрос к БД: обрывается по отмене
		return domain.Transaction{}, ctx.Err()
	}
}

// parallelTx не сериализует блоки WithinTx (в отличие от memory.TxManager),
// чтобы было видно, сколько воркеров пишут одновременно. Бюджетов в этих тестах нет.
type parallelTx struct{}

func (parallelTx) WithinTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

func newSlowImport(delay time.Duration) (Service, *slowAdd, *syncBuffer) {
	exp := &slowAdd{ExpenseRepository: memory.NewExpenseRepository(), delay: delay}
	var logs syncBuffer
	svc := New(memory.NewBudgetRepository(), exp, parallelTx{}, nil,
		WithLogger(log.New(&logs, "", 0)), WithHeartbeatInterval(30*time.Millisecond))
	return svc, exp, &logs
}

func batch(n int) []domain.Transaction {
	txs := make([]domain.Transaction, n)
	for i := range txs {
		txs[i] = domain.Transaction{Amount: 1, Category: "еда", Date: someDate}
	}
	return txs
}

func TestImportWorkersRunInParallel(t *testing.T) {
	t.Parallel()
	svc, exp, logs := newSlowImport(100 * time.Millisecond)

	start := time.Now()
	summary, err := svc.ImportTransactions(context.Background(), batch(8), 4)
	elapsed := time.Since(start)
	if err != nil || summary.Accepted != 8 {
		t.Fatalf("сводка %+v, %v", summary, err)
	}
	// 8 записей по 100 мс на 4 воркерах ≈ 200 мс; последовательно было бы 800 мс.
	if elapsed > 600*time.Millisecond {
		t.Errorf("импорт занял %s — воркеры работают не параллельно", elapsed)
	}
	if got := exp.maxActive.Load(); got != 4 {
		t.Errorf("одновременно писали %d воркеров, ожидалось 4", got)
	}
	out := logs.String()
	for _, want := range []string{"воркеров: 4", "ledger: импорт: обработано", "импорт завершён", "принято 8, отклонено 0 из 8"} {
		if !strings.Contains(out, want) {
			t.Errorf("в логе нет %q:\n%s", want, out)
		}
	}
}

// Отмена: воркеры перестают брать задания, сводка частичная, ошибка оборачивает
// ctx.Err(), после возврата не работает ни одна горутина конвейера.
func TestImportCanceled(t *testing.T) {
	t.Parallel()
	svc, exp, logs := newSlowImport(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 170*time.Millisecond)
	defer cancel()
	start := time.Now()
	summary, err := svc.ImportTransactions(ctx, batch(40), 2)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ожидалась ошибка с context.DeadlineExceeded, получено %v", err)
	}
	if !strings.Contains(err.Error(), "импорт прерван: принято") {
		t.Errorf("ошибка должна описывать частичный результат: %v", err)
	}
	// 2 воркера × ~3 записи по 50 мс до таймаута.
	if summary.Accepted == 0 || summary.Accepted >= 40 || summary.NotProcessed() == 0 || summary.Total != 40 {
		t.Errorf("ожидалась частичная сводка, получено: принято %d, отклонено %d, не обработано %d",
			summary.Accepted, summary.Rejected, summary.NotProcessed())
	}
	if elapsed > time.Second {
		t.Errorf("импорт остановился через %s, ожидалось сразу после таймаута", elapsed)
	}
	if n := exp.active.Load(); n != 0 {
		t.Errorf("после возврата пишут %d воркеров", n)
	}
	// Воркеры не взяли новые задания после отмены: вызовов Add не больше,
	// чем успели начать до таймаута (принятые + оборванные, по одному на воркер).
	if called := exp.called.Load(); int64(called) > summary.Accepted+2 {
		t.Errorf("после отмены начато лишних записей: вызовов %d, принято %d", called, summary.Accepted)
	}
	if txs, _ := svc.ListTransactions(context.Background()); int64(len(txs)) != summary.Accepted {
		t.Errorf("сохранено %d, а в сводке принято %d", len(txs), summary.Accepted)
	}
	out := logs.String()
	for _, want := range []string{"импорт прерван по ctx.Done()", "все воркеры завершены", "heartbeat остановлен"} {
		if !strings.Contains(out, want) {
			t.Errorf("в логе нет %q:\n%s", want, out)
		}
	}
}

func TestImportAlreadyCanceled(t *testing.T) {
	t.Parallel()
	svc, exp, _ := newSlowImport(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	summary, err := svc.ImportTransactions(ctx, batch(10), 4)
	if !errors.Is(err, context.Canceled) || summary.Accepted != 0 || summary.Rejected != 0 || summary.NotProcessed() != 10 {
		t.Errorf("отменённый заранее импорт: %+v, %v", summary, err)
	}
	if n := exp.called.Load(); n != 0 {
		t.Errorf("при отменённом ctx запись не должна начинаться, вызовов %d", n)
	}
}

// Ошибка хранилища по одному элементу не останавливает импорт остальных.
func TestImportStorageErrorPerItem(t *testing.T) {
	t.Parallel()
	svc := New(memory.NewBudgetRepository(), &flakyExpenses{ExpenseRepository: memory.NewExpenseRepository()}, parallelTx{}, nil,
		WithLogger(log.New(&syncBuffer{}, "", 0)))
	txs := batch(5)
	txs[2].Description = "сбой"
	summary, err := svc.ImportTransactions(context.Background(), txs, 3)
	if err != nil || summary.Accepted != 4 || summary.Rejected != 1 || summary.Errors[0].Index != 2 || !errors.Is(summary.Errors[0].Err, errStorage) {
		t.Errorf("сводка %+v, %v", summary, err)
	}
}

type flakyExpenses struct{ *memory.ExpenseRepository }

func (f *flakyExpenses) Add(ctx context.Context, tx domain.Transaction) (domain.Transaction, error) {
	if tx.Description == "сбой" {
		return domain.Transaction{}, errStorage
	}
	return f.ExpenseRepository.Add(ctx, tx)
}
