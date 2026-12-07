package grpcserver

// Тесты gRPC-сервера через настоящий транспорт gRPC в памяти (bufconn):
// клиент → сериализация protobuf → сервер → сервис Ledger в памяти.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"

	"ledger/internal/app"
	"ledger/internal/domain"
	"ledger/internal/service"
	ledgerv1 "ledger/ledger/v1"
)

// newClient поднимает gRPC-сервер поверх svc на bufconn и возвращает клиента.
func newClient(t *testing.T, svc service.Service) ledgerv1.LedgerServiceClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv, _ := NewGRPCServer(svc)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return ledgerv1.NewLedgerServiceClient(conn)
}

// expectCode проверяет код статуса gRPC и фрагмент сообщения.
func expectCode(t *testing.T, err error, code codes.Code, wantSubstr string) {
	t.Helper()
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("ожидался статус gRPC, получено %T: %v", err, err)
	}
	if st.Code() != code || !strings.Contains(st.Message(), wantSubstr) {
		t.Fatalf("статус %s %q, ожидался %s с %q", st.Code(), st.Message(), code, wantSubstr)
	}
}

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard) // логи вызовов и сервиса не нужны в выводе тестов
	m.Run()
}

func TestTransactionsAndBudgets(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())

	b, err := c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: " Еда ", Limit: 5000})
	if err != nil || b.GetCategory() != "еда" || b.GetLimit() != 5000 {
		t.Fatalf("SetBudget: %v, %v", b, err)
	}

	tx, err := c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 450, Category: "еда", Description: "ланч", Date: "2025-09-10"})
	if err != nil {
		t.Fatalf("AddTransaction: %v", err)
	}
	if tx.GetId() != 1 || tx.GetAmount() != 450 || tx.GetCategory() != "еда" || tx.GetDescription() != "ланч" || tx.GetDate() != "2025-09-10" {
		t.Errorf("сохранена %v", tx)
	}

	_, err = c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 4600, Category: "еда", Date: "2025-09-11"})
	expectCode(t, err, codes.FailedPrecondition, "budget exceeded")

	list, err := c.ListTransactions(ctx, &emptypb.Empty{})
	if err != nil || len(list.GetTransactions()) != 1 || list.GetTransactions()[0].GetId() != 1 {
		t.Errorf("ListTransactions: %v, %v (транзакция сверх бюджета не должна сохраниться)", list, err)
	}

	budgets, err := c.ListBudgets(ctx, &emptypb.Empty{})
	if err != nil || len(budgets.GetBudgets()) != 1 || budgets.GetBudgets()[0].GetCategory() != "еда" {
		t.Errorf("ListBudgets: %v, %v", budgets, err)
	}

	today, err := c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 1, Category: "кино"})
	if err != nil || today.GetDate() != time.Now().Format(domain.DateLayout) {
		t.Errorf("пустая дата должна стать сегодняшней: %v, %v", today, err)
	}
}

func TestInvalidArgument(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())

	cases := []struct {
		name string
		call func() error
		want string
	}{
		{"negative_amount", func() error {
			_, err := c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: -1, Category: ""})
			return err
		}, "некорректная транзакция: сумма должна быть больше 0 (получено -1); категория не может быть пустой"},
		{"bad_date", func() error {
			_, err := c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 1, Category: "еда", Date: "10.09.2025"})
			return err
		}, `поле "date": ожидается дата в формате ГГГГ-ММ-ДД, получено "10.09.2025"`},
		{"bad_budget", func() error {
			_, err := c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: "еда", Limit: 0})
			return err
		}, "лимит должен быть больше 0"},
		{"bad_period", func() error {
			_, err := c.GetReportSummary(ctx, &ledgerv1.ReportSummaryRequest{From: "2025-09-30", To: "2025-09-01"})
			return err
		}, "начало периода не может быть позже конца"},
		{"bad_from", func() error {
			_, err := c.GetReportSummary(ctx, &ledgerv1.ReportSummaryRequest{From: "вчера"})
			return err
		}, `параметр "from"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expectCode(t, tc.call(), codes.InvalidArgument, tc.want)
		})
	}

	if list, _ := c.ListTransactions(ctx, &emptypb.Empty{}); len(list.GetTransactions()) != 0 {
		t.Errorf("невалидные транзакции сохранились: %v", list)
	}
}

func TestReportSummary(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())
	for _, r := range []*ledgerv1.CreateTransactionRequest{
		{Amount: 450, Category: "еда", Date: "2025-09-10"},
		{Amount: 550.5, Category: "Еда", Date: "2025-09-20"},
		{Amount: 300, Category: "транспорт", Date: "2025-09-15"},
		{Amount: 999, Category: "еда", Date: "2025-10-01"},
	} {
		if _, err := c.AddTransaction(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	r, err := c.GetReportSummary(ctx, &ledgerv1.ReportSummaryRequest{From: "2025-09-01", To: "2025-09-30"})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetFrom() != "2025-09-01" || r.GetTo() != "2025-09-30" || r.GetTotal() != 1300.5 || r.GetFromCache() {
		t.Errorf("отчёт %v", r)
	}
	if len(r.GetTotals()) != 2 || r.GetTotals()["еда"] != 1000.5 || r.GetTotals()["транспорт"] != 300 {
		t.Errorf("totals %v", r.GetTotals())
	}
	cats := r.GetCategories()
	if len(cats) != 2 || cats[0].GetCategory() != "еда" || cats[0].GetCount() != 2 || cats[1].GetCategory() != "транспорт" {
		t.Errorf("categories %v", cats)
	}

	// Пустые границы — текущий месяц.
	def, err := c.GetReportSummary(ctx, &ledgerv1.ReportSummaryRequest{})
	now := time.Now()
	if err != nil || def.GetFrom() != now.Format("2006-01")+"-01" || def.GetTo() != now.Format(domain.DateLayout) {
		t.Errorf("период по умолчанию: %v, %v", def, err)
	}
}

func TestImportTransactions(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())
	if _, err := c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: "еда", Limit: 1000}); err != nil {
		t.Fatal(err)
	}

	// Один воркер — элементы обрабатываются по порядку, результат детерминирован.
	resp, err := c.ImportTransactions(ctx, &ledgerv1.ImportTransactionsRequest{Workers: 1, Transactions: []*ledgerv1.CreateTransactionRequest{
		{Amount: 400, Category: "Еда", Date: "2025-09-10"},
		{Amount: -5, Category: "кино", Date: "2025-09-10"},
		{Amount: 300, Category: "транспорт", Date: "10.09.2025"},
		{Amount: 700, Category: "еда", Date: "2025-09-11"},
		{Amount: 500, Category: "еда", Date: "2025-09-12"},
		{Amount: 1, Category: ""},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("total=%d accepted=%d rejected=%d", resp.GetTotal(), resp.GetAccepted(), resp.GetRejected())
	for _, e := range resp.GetErrors() {
		got += fmt.Sprintf("\n%d: %s", e.GetIndex(), e.GetError())
	}
	want := "total=6 accepted=2 rejected=4" +
		"\n1: некорректная транзакция: сумма должна быть больше 0 (получено -5)" +
		"\n2: поле \"date\": ожидается дата в формате ГГГГ-ММ-ДД, получено \"10.09.2025\"" +
		"\n3: budget exceeded" +
		"\n5: некорректная транзакция: категория не может быть пустой"
	if got != want {
		t.Errorf("ответ\n%s\nожидался\n%s", got, want)
	}

	empty, err := c.ImportTransactions(ctx, &ledgerv1.ImportTransactionsRequest{})
	if err != nil || empty.GetTotal() != 0 || len(empty.GetErrors()) != 0 {
		t.Errorf("пустой пакет: %v, %v", empty, err)
	}
}

// stubService подменяет методы сервиса; незаданные паникуют через nil-интерфейс.
type stubService struct {
	service.Service
	err     error
	block   bool               // ждать ctx.Done(), как долгий запрос к БД
	gotDead chan time.Duration // сколько оставалось до дедлайна на стороне сервера
	panics  bool
}

func (s stubService) ListBudgets(ctx context.Context) ([]domain.Budget, error) {
	if s.panics {
		panic("что-то сломалось")
	}
	if s.block {
		if d, ok := ctx.Deadline(); ok && s.gotDead != nil {
			s.gotDead <- time.Until(d)
		}
		<-ctx.Done()
		return nil, fmt.Errorf("запрос к БД прерван: %w", ctx.Err())
	}
	return nil, s.err
}

func (s stubService) AddTransaction(context.Context, domain.Transaction) (domain.Transaction, error) {
	return domain.Transaction{}, s.err
}

func TestErrorMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("internal_hides_details", func(t *testing.T) {
		c := newClient(t, stubService{err: errors.New("pq: connection refused to 10.0.0.5")})
		_, err := c.ListBudgets(ctx, &emptypb.Empty{})
		expectCode(t, err, codes.Internal, "internal server error")
		if strings.Contains(err.Error(), "10.0.0.5") {
			t.Errorf("внутренние детали попали клиенту: %v", err)
		}
	})

	t.Run("budget_exceeded_wrapped", func(t *testing.T) {
		c := newClient(t, stubService{err: fmt.Errorf("%w: категория «еда»", domain.ErrBudgetExceeded)})
		_, err := c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 1, Category: "еда"})
		expectCode(t, err, codes.FailedPrecondition, "budget exceeded: категория «еда»")
	})

	// Дедлайн клиента (таймаут Gateway) доходит до сервиса, и сервис прерывается.
	t.Run("deadline_propagated", func(t *testing.T) {
		gotDead := make(chan time.Duration, 1)
		c := newClient(t, stubService{block: true, gotDead: gotDead})
		callCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := c.ListBudgets(callCtx, &emptypb.Empty{})
		expectCode(t, err, codes.DeadlineExceeded, "")
		if left := <-gotDead; left <= 0 || left > 100*time.Millisecond {
			t.Errorf("на сервере до дедлайна оставалось %s", left)
		}
		if time.Since(start) > time.Second {
			t.Errorf("ответ через %s", time.Since(start))
		}
	})

	t.Run("panic_is_internal", func(t *testing.T) {
		c := newClient(t, stubService{panics: true})
		_, err := c.ListBudgets(ctx, &emptypb.Empty{})
		expectCode(t, err, codes.Internal, "internal server error")
	})
}

func TestNewRequiresService(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New(nil) должен паниковать")
		}
	}()
	New(nil)
}
