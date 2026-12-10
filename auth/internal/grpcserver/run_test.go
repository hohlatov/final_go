package grpcserver

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"auth/internal/password"
	"auth/internal/repository/memory"
	"auth/internal/service"
	"auth/internal/token"
)

// Run обслуживает вызовы, отвечает SERVING на health-проверку и корректно
// останавливается по отмене ctx.
func TestRunAndProbe(t *testing.T) {
	issuer, _ := token.NewIssuer(token.Config{Secret: []byte("0123456789abcdef0123456789abcdef")})
	svc, err := service.New(memory.NewUsers(), password.Bcrypt{Cost: bcrypt.MinCost}, issuer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	addrCh := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, "127.0.0.1:0", svc, time.Second, func(a net.Addr) { addrCh <- a }) }()

	addr := (<-addrCh).String()
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer probeCancel()
	if err := Probe(probeCtx, addr); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run не остановился после отмены ctx")
	}
	if err := Probe(probeCtx, addr); err == nil {
		t.Error("после остановки Probe должен возвращать ошибку")
	}
}

func TestRunBadAddress(t *testing.T) {
	if err := Run(context.Background(), "not-an-address", nil, time.Second, nil); err == nil {
		t.Error("ожидалась ошибка адреса")
	}
}
