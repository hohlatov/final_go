package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"gateway/internal/api"
	"ledger/pkg/ledger"
)

func main() {
	addr := flag.String("addr", ":8080", "адрес HTTP-сервера")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Gateway импортирует ledger как пакет, поэтому подключение к PostgreSQL
	// и Redis живёт в этом процессе. Настройки — из DATABASE_URL / REDIS_*.
	if err := ledger.Connect(ctx); err != nil {
		log.Fatalf("Gateway не запущен: %v", err)
	}

	err := run(ctx, *addr, nil)
	if cerr := ledger.Close(); cerr != nil {
		log.Printf("ошибка при закрытии подключений: %v", cerr)
	}
	if err != nil {
		log.Fatalf("gateway failed: %v", err)
	}
}

// run запускает HTTP-сервер на addr и работает, пока не отменён ctx.
// После отмены даёт активным запросам до 5 секунд на завершение.
// onReady (если не nil) вызывается с фактическим адресом после начала
// прослушивания. Это нужно тестам, которые запускают сервер на порту :0.
func run(ctx context.Context, addr string, onReady func(net.Addr)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:           api.NewRouter(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	log.Printf("Gateway listening on %s", ln.Addr())
	if onReady != nil {
		onReady(ln.Addr())
	}

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	log.Println("Gateway shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	log.Println("Gateway stopped")
	return nil
}
