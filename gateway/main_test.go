package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// TestRun запускает настоящий сервер на свободном порту, делает запрос
// и проверяет корректную остановку по отмене контекста.
func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, "127.0.0.1:0", func(a net.Addr) { ready <- a }) }()

	var addr net.Addr
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatalf("сервер не запустился: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не запустился за 5 секунд")
	}

	resp, err := http.Get("http://" + addr.String() + "/ping")
	if err != nil {
		t.Fatalf("GET /ping: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "{\"message\":\"pong\"}\n" {
		t.Errorf("ответ %d %q", resp.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("остановка завершилась ошибкой: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не остановился за 5 секунд")
	}
}

func TestRunInvalidAddr(t *testing.T) {
	t.Parallel()
	if err := run(context.Background(), "not-a-valid-address", nil); err == nil {
		t.Error("ожидалась ошибка для некорректного адреса")
	}
}

func TestRunPortBusy(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	if err := run(context.Background(), ln.Addr().String(), nil); err == nil {
		t.Error("ожидалась ошибка: порт уже занят")
	}
}
