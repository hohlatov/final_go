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
	"gateway/internal/authclient"
	"gateway/internal/jwtauth"
	"gateway/internal/ledgerclient"
)

// Значения по умолчанию для настроек из окружения.
const (
	defaultHTTPPort        = "8080"
	defaultLedgerAddr      = "localhost:50051"
	defaultAuthAddr        = "localhost:50052"
	defaultShutdownTimeout = 10 * time.Second
	defaultImportTimeout   = 30 * time.Second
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
	AuthAddr        string        // AUTH_ADDR, по умолчанию localhost:50052 (в compose — auth:50052)
	RequestTimeout  time.Duration // REQUEST_TIMEOUT, по умолчанию 2s
	ImportTimeout   time.Duration // IMPORT_TIMEOUT, по умолчанию 30s: импорт CSV и bulk
	ShutdownTimeout time.Duration // SHUTDOWN_TIMEOUT, по умолчанию 10s
}

// configFromEnv читает HTTP_PORT, LEDGER_ADDR, AUTH_ADDR, REQUEST_TIMEOUT,
// IMPORT_TIMEOUT и SHUTDOWN_TIMEOUT. Секрет JWT читает jwtauth.ConfigFromEnv.
func configFromEnv() (config, error) {
	cfg := config{
		Addr:            ":" + defaultHTTPPort,
		LedgerAddr:      defaultLedgerAddr,
		AuthAddr:        defaultAuthAddr,
		ImportTimeout:   defaultImportTimeout,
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
	if v := strings.TrimSpace(os.Getenv("AUTH_ADDR")); v != "" {
		cfg.AuthAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("IMPORT_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return config{}, fmt.Errorf("IMPORT_TIMEOUT должна быть положительной длительностью, например 30s, получено %q", v)
		}
		cfg.ImportTimeout = d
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

// start читает конфигурацию, создаёт gRPC-клиенты Ledger и Auth, проверку JWT,
// собирает HTTP-обработчики и запускает сервер. Gateway не знает ни про БД, ни
// про Redis: всё это — в Ledger и Auth.
func start(ctx context.Context) error {
	cfg, err := configFromEnv()
	if err != nil {
		return err
	}
	jwtCfg, err := jwtauth.ConfigFromEnv()
	if err != nil {
		return err
	}
	verifier, err := jwtauth.New(jwtCfg, nil)
	if err != nil {
		return err
	}

	ledger, err := ledgerclient.New(cfg.LedgerAddr)
	if err != nil {
		return err
	}
	defer closeClient("Ledger", ledger.Close)

	auth, err := authclient.New(cfg.AuthAddr)
	if err != nil {
		return err
	}
	defer closeClient("Auth", auth.Close)

	log.Printf("Gateway: Ledger по gRPC — LEDGER_ADDR=%s, Auth — AUTH_ADDR=%s; JWT HS256 (iss %q); таймаут запроса %s, импорта %s, остановки %s",
		cfg.LedgerAddr, cfg.AuthAddr, jwtCfg.Issuer, cfg.RequestTimeout, cfg.ImportTimeout, cfg.ShutdownTimeout)

	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go ledger.WatchConnection(watchCtx)

	ready := api.NewReadiness(func(ctx context.Context) error {
		if err := ledger.Ready(ctx); err != nil {
			return err
		}
		return auth.Ready(ctx)
	})
	router := api.NewRouter(api.NewHandler(ledger, auth, verifier), ready, cfg.RequestTimeout,
		api.WithImportTimeout(cfg.ImportTimeout))
	return run(ctx, cfg.Addr, router, ready, cfg.ShutdownTimeout, nil, cfg.ImportTimeout)
}

func closeClient(name string, closeFn func() error) {
	if err := closeFn(); err != nil {
		log.Printf("ошибка при закрытии подключения к %s: %v", name, err)
	} else {
		log.Printf("Gateway: подключение к %s закрыто", name)
	}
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
//
// longest — самый длинный таймаут обработчика (импорт): WriteTimeout сервера
// должен быть больше него, иначе ответ на долгий импорт оборвётся.
func run(ctx context.Context, addr string, handler http.Handler, ready *api.Readiness,
	shutdownTimeout time.Duration, onReady func(net.Addr), longest ...time.Duration) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	writeTimeout := 10 * time.Second
	for _, d := range longest {
		writeTimeout = max(writeTimeout, d+5*time.Second)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second, // загрузка CSV до 2 МБ по медленной сети
		WriteTimeout:      writeTimeout,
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
