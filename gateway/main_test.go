package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gateway/internal/api"
	"ledger/pkg/ledger"
)

func testRouter() http.Handler {
	return api.NewRouter(api.NewHandler(ledger.NewInMemory()), api.DefaultRequestTimeout)
}

// TestRun запускает настоящий сервер на свободном порту, делает запрос
// и проверяет корректную остановку по отмене контекста.
func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, "127.0.0.1:0", testRouter(), func(a net.Addr) { ready <- a }) }()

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
	if err := run(context.Background(), "not-a-valid-address", testRouter(), nil); err == nil {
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

	if err := run(context.Background(), ln.Addr().String(), testRouter(), nil); err == nil {
		t.Error("ожидалась ошибка: порт уже занят")
	}
}

// TestStartDBUnavailable: если фабрика Ledger не подключилась к БД, start
// возвращает ошибку (main логирует её и завершается), сервер не запускается.
func TestStartDBUnavailable(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:secret@127.0.0.1:1/cashapp?sslmode=disable&connect_timeout=2")
	err := start(context.Background(), "127.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), "PostgreSQL") || strings.Contains(err.Error(), "secret") {
		t.Errorf("ожидалась ошибка подключения без пароля, получено %v", err)
	}
}

// TestStartWithPostgres проходит весь путь main: фабрика → сервис → обработчики → сервер.
// Нужна TEST_DATABASE_URL; данные не меняются.
func TestStartWithPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL не задана")
	}
	t.Setenv("DATABASE_URL", dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Порт :0 — свободный; ctx отменится по таймауту, и start корректно остановит сервер.
	if err := start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("start: %v", err)
	}
}

func TestStartBadTimeout(t *testing.T) {
	t.Setenv("REQUEST_TIMEOUT", "быстро")
	if err := start(context.Background(), "127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "REQUEST_TIMEOUT") {
		t.Errorf("ожидалась ошибка REQUEST_TIMEOUT, получено %v", err)
	}
}
