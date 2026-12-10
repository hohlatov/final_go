package api

// Тесты через настоящий транспорт gRPC (bufconn): HTTP → обработчик →
// клиент ledgerclient → protobuf по сети → подменный сервер Ledger.
// Проверяют то, что не видно с подменным клиентом: дедлайн запроса доходит
// до сервера, а статусы сервера приходят клиенту с теми же кодами.

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"

	"gateway/internal/ledgerclient"
	ledgerv1 "gateway/ledger/v1"
)

// ledgerServer — подменный сервер Ledger. Незаданные методы отвечают UNIMPLEMENTED.
type ledgerServer struct {
	ledgerv1.UnimplementedLedgerServiceServer
	gotDeadline chan time.Duration
}

// ListBudgets ждёт дедлайна клиента, как долгий запрос к БД.
func (s *ledgerServer) ListBudgets(ctx context.Context, _ *emptypb.Empty) (*ledgerv1.ListBudgetsResponse, error) {
	d, ok := ctx.Deadline()
	if !ok {
		s.gotDeadline <- 0
		return nil, status.Error(codes.Internal, "у вызова нет дедлайна")
	}
	s.gotDeadline <- time.Until(d)
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func (s *ledgerServer) AddTransaction(context.Context, *ledgerv1.CreateTransactionRequest) (*ledgerv1.Transaction, error) {
	return nil, status.Error(codes.FailedPrecondition, `budget exceeded: категория "еда", лимит 5000.00`)
}

func (s *ledgerServer) SetBudget(_ context.Context, in *ledgerv1.CreateBudgetRequest) (*ledgerv1.Budget, error) {
	return &ledgerv1.Budget{Category: "еда", Limit: in.GetLimit()}, nil
}

// newGRPCRouter поднимает сервер на bufconn и роутер Gateway с настоящим клиентом.
func newGRPCRouter(t *testing.T, srv ledgerv1.LedgerServiceServer, timeout time.Duration) http.Handler {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	ledgerv1.RegisterLedgerServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	client, err := ledgerclient.New("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return NewRouter(NewHandler(client, &fakeAuth{}, testVerifier), nil, timeout)
}

func TestOverRealGRPC(t *testing.T) {
	srv := &ledgerServer{gotDeadline: make(chan time.Duration, 1)}
	s := &testServer{router: newGRPCRouter(t, srv, 200*time.Millisecond)}

	t.Run("ok", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/budgets", `{"category":"Еда","limit":5000}`)
		expectStatus(t, rec.Code, http.StatusCreated, rec.Body.String())
		expectBody(t, rec, `{"category":"еда","limit":5000}`)
	})

	// Таймаут middleware уходит в Ledger дедлайном gRPC; сервер прерывается, клиент получает 504.
	t.Run("deadline_propagated_504", func(t *testing.T) {
		start := time.Now()
		rec := s.do(t, http.MethodGet, "/api/budgets", "")
		expectError(t, rec, http.StatusGatewayTimeout, "превышено время обработки запроса (таймаут 200ms)")
		if left := <-srv.gotDeadline; left <= 0 || left > 200*time.Millisecond {
			t.Errorf("на сервере до дедлайна оставалось %s, ожидалось (0; 200ms]", left)
		}
		if time.Since(start) > 2*time.Second {
			t.Errorf("ответ через %s", time.Since(start))
		}
	})

	t.Run("failed_precondition_409", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/api/transactions", `{"amount":4600,"category":"еда"}`)
		expectStatus(t, rec.Code, http.StatusConflict, rec.Body.String())
		expectBody(t, rec, `{"error":"budget exceeded"}`)
	})

	t.Run("unimplemented_500", func(t *testing.T) {
		expectError(t, s.do(t, http.MethodGet, "/api/transactions", ""), http.StatusInternalServerError, "internal server error")
	})
}

// Ledger не запущен: вызов падает с UNAVAILABLE → 500, Gateway при этом жив.
func TestLedgerUnavailable(t *testing.T) {
	client, err := ledgerclient.New("127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s := &testServer{router: NewRouter(NewHandler(client, &fakeAuth{}, testVerifier), NewReadiness(client.Ready), DefaultRequestTimeout)}

	expectError(t, s.do(t, http.MethodGet, "/api/transactions", ""), http.StatusInternalServerError, "internal server error")
	expectError(t, s.do(t, http.MethodGet, "/ready", ""), http.StatusServiceUnavailable, "Ledger 127.0.0.1:1 недоступен")
	expectStatus(t, s.do(t, http.MethodGet, "/ping", "").Code, http.StatusOK, "")
}
