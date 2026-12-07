package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gateway/internal/api"
	"gateway/internal/ledgerclient"
)

// Значения по умолчанию для настроек из окружения.
const (
	defaultHTTPPort        = "8080"
	defaultLedgerAddr      = "localhost:50051"
	defaultShutdownTimeout = 10 * time.Second
)

func main() {
	// SIGTERM присылает docker stop / docker compose down, SIGINT — Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := start(ctx); err != nil {
		log.Fatalf("Gateway не запущен: %v", err)
	}
}

// config — настройки Gateway. Все берутся из переменных окружения.
type config struct {
	Addr            string        // ":" + HTTP_PORT, по умолчанию :8080
	LedgerAddr      string        // LEDGER_ADDR, по умолчанию localhost:50051 (в compose — ledger:50051)
	RequestTimeout  time.Duration // REQUEST_TIMEOUT, по умолчанию 2s
	ShutdownTimeout time.Duration // SHUTDOWN_TIMEOUT, по умолчанию 10s
}

// configFromEnv читает HTTP_PORT, LEDGER_ADDR, REQUEST_TIMEOUT и SHUTDOWN_TIMEOUT.
func configFromEnv() (config, error) {
	cfg := config{
		Addr:            ":" + defaultHTTPPort,
		LedgerAddr:      defaultLedgerAddr,
		ShutdownTimeout: defaultShutdownTimeout,
	}

	if v := strings.TrimSpace(os.Getenv("HTTP_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 65535 {
			return config{}, fmt.Errorf("HTTP_PORT должна быть номером порта 0–65535, получено %q", v)
		}
		cfg.Addr = ":" + v
	}
	if v := strings.TrimSpace(os.Getenv("LEDGER_ADDR")); v != "" {
		cfg.LedgerAddr = v
	}

	timeout, err := api.RequestTimeoutFromEnv()
	if err != nil {
		return config{}, err
	}
	cfg.RequestTimeout = timeout

	if v := strings.TrimSpace(os.Getenv("SHUTDOWN_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return config{}, fmt.Errorf("SHUTDOWN_TIMEOUT должна быть положительной длительностью, например 10s, получено %q", v)
		}
		cfg.ShutdownTimeout = d
	}
	return cfg, nil
}

// start читает конфигурацию, создаёт gRPC-клиент Ledger, собирает HTTP-обработчики
// и запускает сервер. Gateway не знает ни про БД, ни про Redis: всё это — в Ledger.
func start(ctx context.Context) error {
	cfg, err := configFromEnv()
	if err != nil {
		return err
	}

	client, err := ledgerclient.New(cfg.LedgerAddr)
	if err != nil {
		return err
	}
	defer func() {
		if err := client.Close(); err != nil {
			log.Printf("ошибка при закрытии подключения к Ledger: %v", err)
		} else {
			log.Println("Gateway: подключение к Ledger закрыто")
		}
	}()
	log.Printf("Gateway: Ledger по gRPC — LEDGER_ADDR=%s; таймаут запроса %s, таймаут остановки %s",
		cfg.LedgerAddr, cfg.RequestTimeout, cfg.ShutdownTimeout)

	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go client.WatchConnection(watchCtx)

	ready := api.NewReadiness(client.Ready)
	router := api.NewRouter(api.NewHandler(client), ready, cfg.RequestTimeout)
	return run(ctx, cfg.Addr, router, ready, cfg.ShutdownTimeout, nil)
}

// run запускает HTTP-сервер с обработчиком handler на addr и работает, пока не отменён ctx.
//
// Корректное завершение по отмене ctx (SIGINT/SIGTERM):
//  1. /ready начинает отвечать 503 — новые запросы на этот экземпляр больше не направляются;
//  2. srv.Shutdown: сервер перестаёт принимать соединения и ждёт активные запросы
//     не дольше shutdownTimeout;
//  3. если не дождался — закрывает оставшиеся соединения принудительно.
//
// onReady (если не nil) вызывается с фактическим адресом после начала
// прослушивания. Это нужно тестам, которые запускают сервер на порту :0.
func run(ctx context.Context, addr string, handler http.Handler, ready *api.Readiness,
	shutdownTimeout time.Duration, onReady func(net.Addr)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:           handler,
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

	log.Printf("Gateway shutting down: /ready → 503, ждём активные запросы (до %s)...", shutdownTimeout)
	if ready != nil {
		ready.SetShuttingDown()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Gateway: запросы не завершились за %s (%v), соединения закрыты принудительно", shutdownTimeout, err)
		return srv.Close()
	}
	log.Println("Gateway stopped")
	return nil
}
