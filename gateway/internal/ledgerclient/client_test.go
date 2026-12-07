package ledgerclient

import (
	"bytes"
	"context"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// startHealth поднимает gRPC-сервер с health-сервисом на свободном порту.
func startHealth(t *testing.T) (string, *health.Server, *grpc.Server) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	hs := health.NewServer()
	healthpb.RegisterHealthServer(gs, hs)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return lis.Addr().String(), hs, gs
}

func TestReady(t *testing.T) {
	addr, hs, _ := startHealth(t)
	c, err := New(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	hs.SetServingStatus(ServiceName, healthpb.HealthCheckResponse_SERVING)
	if err := c.Ready(ctx); err != nil {
		t.Errorf("SERVING: %v", err)
	}

	hs.SetServingStatus(ServiceName, healthpb.HealthCheckResponse_NOT_SERVING)
	if err := c.Ready(ctx); err == nil || !strings.Contains(err.Error(), "NOT_SERVING") {
		t.Errorf("ожидалось «не готов: NOT_SERVING», получено %v", err)
	}
}

func TestReadyUnavailable(t *testing.T) {
	c, err := New("127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Addr() != "127.0.0.1:1" {
		t.Errorf("Addr() = %s", c.Addr())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Ready(ctx); err == nil || !strings.Contains(err.Error(), "Ledger 127.0.0.1:1 недоступен") {
		t.Errorf("ожидалась ошибка недоступности, получено %v", err)
	}
}

// syncBuffer — буфер для лога, который пишут из другой горутины.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// WatchConnection пишет в лог «подключено», а при остановке Ledger — «недоступен».
func TestWatchConnectionLogs(t *testing.T) {
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	addr, _, gs := startHealth(t)
	c, err := New(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.WatchConnection(ctx); close(done) }()

	waitLog := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(buf.String(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("в логе нет %q:\n%s", want, buf.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitLog("Gateway: подключено к Ledger " + addr + " (gRPC)")
	gs.Stop()
	waitLog("Gateway: Ledger " + addr + " недоступен, gRPC переподключается")

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WatchConnection не завершился после отмены ctx")
	}
}
