package grpcserver

// Тесты жизненного цикла сервера: настройка из env, health-статус,
// корректная остановка с ожиданием активных вызовов.

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	"ledger/internal/app"
	"ledger/internal/domain"
	"ledger/internal/service"
	ledgerv1 "ledger/ledger/v1"
)

func TestConfigFromEnv(t *testing.T) {
	cases := []struct {
		port, shutdown string
		want           Config
		wantErr        string
	}{
		{"", "", Config{Port: "50051", ShutdownTimeout: 10 * time.Second, ReadyInterval: DefaultReadyInterval}, ""},
		{"6000", "3s", Config{Port: "6000", ShutdownTimeout: 3 * time.Second, ReadyInterval: DefaultReadyInterval}, ""},
		{"порт", "", Config{}, "GRPC_PORT"},
		{"70000", "", Config{}, "GRPC_PORT"},
		{"", "0s", Config{}, "SHUTDOWN_TIMEOUT"},
		{"", "скоро", Config{}, "SHUTDOWN_TIMEOUT"},
	}
	for _, c := range cases {
		t.Run(c.port+"_"+c.shutdown, func(t *testing.T) {
			t.Setenv("GRPC_PORT", c.port)
			t.Setenv("SHUTDOWN_TIMEOUT", c.shutdown)
			got, err := ConfigFromEnv()
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("ожидалась ошибка %s, получено %v", c.wantErr, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Errorf("получено %+v, %v; ожидалось %+v", got, err, c.want)
			}
		})
	}
	if addr := (Config{Port: "50051"}).Addr(); addr != "0.0.0.0:50051" {
		t.Errorf("Addr() = %s", addr)
	}
}

// startRun запускает Run на свободном порту и возвращает адрес, отмену и канал результата.
func startRun(t *testing.T, cfg Config, svc service.Service, ping func(context.Context) error) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	cfg.Port = "0"
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, svc, ping, func(a net.Addr) { ready <- a }) }()

	select {
	case a := <-ready:
		_, port, _ := net.SplitHostPort(a.String())
		t.Cleanup(cancel)
		return "127.0.0.1:" + port, cancel, done // IP: без запросов в DNS
	case err := <-done:
		t.Fatalf("сервер не запустился: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не запустился за 5 секунд")
	}
	return "", nil, nil
}

func dial(t *testing.T, addr string) ledgerv1.LedgerServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return ledgerv1.NewLedgerServiceClient(conn)
}

func probe(addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return Probe(ctx, addr)
}

func TestRunServesAndStops(t *testing.T) {
	addr, cancel, done := startRun(t, Config{}, app.NewInMemory(), func(context.Context) error { return nil })

	if err := probe(addr); err != nil {
		t.Fatalf("health: %v", err)
	}
	if _, err := dial(t, addr).SetBudget(context.Background(), &ledgerv1.CreateBudgetRequest{Category: "еда", Limit: 1}); err != nil {
		t.Fatalf("SetBudget по сети: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("остановка с ошибкой: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не остановился за 5 секунд")
	}
	if err := probe(addr); err == nil {
		t.Error("после остановки health-проверка должна падать")
	}
}

func TestRunPortBusy(t *testing.T) {
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	err = Run(context.Background(), Config{Port: port}, app.NewInMemory(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "не может слушать") {
		t.Errorf("ожидалась ошибка занятого порта, получено %v", err)
	}
}

// Если БД перестала отвечать, health → NOT_SERVING; когда вернулась — снова SERVING.
func TestRunReadinessFollowsDB(t *testing.T) {
	dbUp := make(chan bool, 1)
	dbUp <- true
	ping := func(context.Context) error {
		up := <-dbUp
		dbUp <- up
		if !up {
			return errors.New("connection refused")
		}
		return nil
	}
	addr, _, _ := startRun(t, Config{ReadyInterval: 10 * time.Millisecond}, app.NewInMemory(), ping)

	waitProbe := func(wantOK bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			err := probe(addr)
			if (err == nil) == wantOK {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("health не стал %v: %v", wantOK, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitProbe(true)
	<-dbUp
	dbUp <- false
	waitProbe(false)
	if err := probe(addr); err == nil || !strings.Contains(err.Error(), "NOT_SERVING") {
		t.Errorf("ожидался NOT_SERVING, получено %v", err)
	}
	<-dbUp
	dbUp <- true
	waitProbe(true)
}

// slowService держит ListTransactions, пока не закроют release или не отменят ctx.
type slowService struct {
	service.Service
	started chan struct{}
	release chan struct{}
}

func (s slowService) ListTransactions(ctx context.Context) ([]domain.Transaction, error) {
	close(s.started)
	select {
	case <-s.release:
		return []domain.Transaction{{ID: 1, Amount: 1, Category: "еда", Date: time.Now()}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Корректная остановка: активный вызов дорабатывает, и только потом Run возвращается.
func TestRunGracefulStopWaitsForCalls(t *testing.T) {
	svc := slowService{started: make(chan struct{}), release: make(chan struct{})}
	addr, cancel, done := startRun(t, Config{ShutdownTimeout: 5 * time.Second}, svc, nil)

	callErr := make(chan error, 1)
	go func() {
		_, err := dial(t, addr).ListTransactions(context.Background(), &emptypb.Empty{})
		callErr <- err
	}()
	<-svc.started

	cancel() // SIGTERM
	select {
	case err := <-done:
		t.Fatalf("Run вернулся (%v), не дождавшись активного вызова", err)
	case <-time.After(200 * time.Millisecond):
	}

	close(svc.release)
	if err := <-callErr; err != nil {
		t.Errorf("активный вызов должен завершиться успешно, получено %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}
}

// Если вызов не укладывается в SHUTDOWN_TIMEOUT, сервер обрывает его.
func TestRunShutdownTimeout(t *testing.T) {
	svc := slowService{started: make(chan struct{}), release: make(chan struct{})}
	addr, cancel, done := startRun(t, Config{ShutdownTimeout: 100 * time.Millisecond}, svc, nil)

	callErr := make(chan error, 1)
	go func() {
		_, err := dial(t, addr).ListTransactions(context.Background(), &emptypb.Empty{})
		callErr <- err
	}()
	<-svc.started

	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run не остановился принудительно")
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("остановка через %s — раньше SHUTDOWN_TIMEOUT", d)
	}
	if err := <-callErr; err == nil {
		t.Error("оборванный вызов должен вернуть ошибку")
	}
}
