package service

// Тесты конкурентного расчёта отчёта (ДЗ 9): параллельность, heartbeat,
// отмена по ctx и отсутствие «висящих» горутин. Хранилище подменяется
// медленной заглушкой, чтобы расчёт длился заметное время.

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"ledger/internal/domain"
	"ledger/internal/repository/memory"
)

// slowExpenses отвечает на SumByCategoryInPeriod через delay (или раньше, если
// ctx отменён) и считает, сколько вызовов выполняется одновременно.
type slowExpenses struct {
	domain.ExpenseRepository
	categories []string
	delay      time.Duration
	failOn     string // категория, для которой вернуть ошибку

	active, maxActive, started atomic.Int32
}

func (s *slowExpenses) CategoriesInPeriod(ctx context.Context, _, _ time.Time) ([]string, error) {
	return s.categories, ctx.Err()
}

func (s *slowExpenses) SumByCategoryInPeriod(ctx context.Context, category string, _, _ time.Time) (domain.CategorySummary, error) {
	s.started.Add(1)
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
	case <-ctx.Done(): // как драйвер БД: запрос обрывается по отмене
		return domain.CategorySummary{}, ctx.Err()
	}
	if category == s.failOn {
		return domain.CategorySummary{}, errors.New("ошибка запроса")
	}
	return domain.CategorySummary{Category: category, Total: float64(utf8.RuneCountInString(category)), Count: 1}, nil
}

// syncBuffer — буфер для логгера, безопасный для записи из нескольких горутин.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newSlowService(exp *slowExpenses, heartbeat time.Duration) (Service, *syncBuffer) {
	var logs syncBuffer
	svc := New(memory.NewBudgetRepository(), exp, memory.NewTxManager(), nil,
		WithLogger(log.New(&logs, "", 0)), WithHeartbeatInterval(heartbeat))
	return svc, &logs
}

func TestReportIsParallel(t *testing.T) {
	t.Parallel()
	exp := &slowExpenses{categories: []string{"а", "бб", "ввв", "гггг", "ддддд"}, delay: 200 * time.Millisecond}
	svc, logs := newSlowService(exp, 50*time.Millisecond)

	start := time.Now()
	r, err := svc.GetReportSummary(context.Background(), someDate, someDate)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}

	// 5 категорий по 200 мс: последовательно было бы ≥ 1 с.
	if elapsed > 700*time.Millisecond {
		t.Errorf("расчёт занял %s — категории считаются не параллельно", elapsed)
	}
	if got := exp.maxActive.Load(); got < 2 {
		t.Errorf("одновременно выполнялось %d запросов, ожидалось несколько", got)
	}
	// Результаты собраны в порядке категорий, итог посчитан.
	if len(r.Categories) != 5 || r.Categories[0].Category != "а" || r.Categories[4].Category != "ддддд" || r.Total != 15 {
		t.Errorf("отчёт %+v", r)
	}
	out := logs.String()
	if !strings.Contains(out, "идёт расчёт") {
		t.Errorf("за 200 мс расчёта heartbeat (50 мс) должен был сработать:\n%s", out)
	}
	if !strings.Contains(out, "расчёт по 5 категориям") || !strings.Contains(out, "готов за") {
		t.Errorf("в логе нет начала или конца расчёта:\n%s", out)
	}
}

func TestReportCanceledByContext(t *testing.T) {
	t.Parallel()
	exp := &slowExpenses{categories: []string{"еда", "кино", "транспорт"}, delay: 5 * time.Second}
	svc, logs := newSlowService(exp, 20*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := svc.GetReportSummary(ctx, someDate, someDate)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ожидалась ошибка с context.DeadlineExceeded, получено %v", err)
	}
	if elapsed > time.Second {
		t.Errorf("отмена должна обрывать расчёт сразу, а не через 5 с: прошло %s", elapsed)
	}
	// Метод дожидается всех горутин: после возврата ни одна не работает.
	if n := exp.active.Load(); n != 0 {
		t.Errorf("после возврата работают %d горутин", n)
	}
	out := logs.String()
	for _, want := range []string{"heartbeat остановлен — контекст отменён", "расчёт прерван по ctx.Done()", "все горутины завершены"} {
		if !strings.Contains(out, want) {
			t.Errorf("в логе нет %q:\n%s", want, out)
		}
	}
	// После возврата heartbeat больше не пишет.
	before := logs.String()
	time.Sleep(80 * time.Millisecond)
	if logs.String() != before {
		t.Errorf("после завершения расчёта в лог продолжают писать:\n%s", logs.String()[len(before):])
	}
}

func TestReportAlreadyCanceled(t *testing.T) {
	t.Parallel()
	exp := &slowExpenses{categories: []string{"еда"}, delay: time.Second}
	svc, _ := newSlowService(exp, time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.GetReportSummary(ctx, someDate, someDate); !errors.Is(err, context.Canceled) {
		t.Errorf("ожидалась context.Canceled, получено %v", err)
	}
	if n := exp.started.Load(); n != 0 {
		t.Errorf("при отменённом ctx запросы к хранилищу не должны начинаться, начато %d", n)
	}
}

func TestReportWorkerError(t *testing.T) {
	t.Parallel()
	exp := &slowExpenses{categories: []string{"еда", "кино"}, delay: 10 * time.Millisecond, failOn: "кино"}
	svc, _ := newSlowService(exp, time.Second)
	if _, err := svc.GetReportSummary(context.Background(), someDate, someDate); err == nil || !strings.Contains(err.Error(), "ошибка запроса") {
		t.Errorf("ошибка горутины должна вернуться вызывающему: %v", err)
	}
}

// Остановка heartbeat идемпотентна и ждёт завершения горутины.
func TestHeartbeatStop(t *testing.T) {
	t.Parallel()
	var logs syncBuffer
	s := New(memory.NewBudgetRepository(), memory.NewExpenseRepository(), memory.NewTxManager(), nil,
		WithLogger(log.New(&logs, "", 0)), WithHeartbeatInterval(10*time.Millisecond)).(*ledger)

	stop := s.startHeartbeat(context.Background(), "период", func() string { return "идёт расчёт…" })
	time.Sleep(35 * time.Millisecond)
	stop()
	stop()
	n := strings.Count(logs.String(), "идёт расчёт")
	if n < 2 {
		t.Errorf("за 35 мс ожидалось ≥ 2 сообщений heartbeat, получено %d", n)
	}
	time.Sleep(30 * time.Millisecond)
	if m := strings.Count(logs.String(), "идёт расчёт"); m != n {
		t.Errorf("после stop() heartbeat продолжает писать: было %d, стало %d", n, m)
	}
}

func TestOptions(t *testing.T) {
	t.Parallel()
	s := New(memory.NewBudgetRepository(), memory.NewExpenseRepository(), memory.NewTxManager(), nil,
		WithLogger(nil), WithHeartbeatInterval(0)).(*ledger)
	if s.log == nil || s.heartbeat != DefaultHeartbeatInterval {
		t.Errorf("некорректные опции должны игнорироваться: log=%v heartbeat=%v", s.log, s.heartbeat)
	}
}
