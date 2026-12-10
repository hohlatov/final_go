package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gateway/internal/api"
)

func TestConfigFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    config
		wantErr string
	}{
		{"defaults", nil, config{Addr: ":8080", LedgerAddr: "localhost:50051", AuthAddr: "localhost:50052",
			RequestTimeout: 2 * time.Second, ImportTimeout: 30 * time.Second, ShutdownTimeout: 10 * time.Second}, ""},
		{"from_env", map[string]string{"HTTP_PORT": "9090", "LEDGER_ADDR": "ledger:50051", "AUTH_ADDR": "auth:50052",
			"REQUEST_TIMEOUT": "500ms", "IMPORT_TIMEOUT": "1m", "SHUTDOWN_TIMEOUT": "3s"},
			config{Addr: ":9090", LedgerAddr: "ledger:50051", AuthAddr: "auth:50052",
				RequestTimeout: 500 * time.Millisecond, ImportTimeout: time.Minute, ShutdownTimeout: 3 * time.Second}, ""},
		{"bad_import_timeout", map[string]string{"IMPORT_TIMEOUT": "-1s"}, config{}, "IMPORT_TIMEOUT"},
		{"bad_port", map[string]string{"HTTP_PORT": "восемь"}, config{}, "HTTP_PORT"},
		{"port_out_of_range", map[string]string{"HTTP_PORT": "70000"}, config{}, "HTTP_PORT"},
		{"bad_request_timeout", map[string]string{"REQUEST_TIMEOUT": "быстро"}, config{}, "REQUEST_TIMEOUT"},
		{"bad_shutdown_timeout", map[string]string{"SHUTDOWN_TIMEOUT": "0s"}, config{}, "SHUTDOWN_TIMEOUT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, k := range []string{"HTTP_PORT", "LEDGER_ADDR", "AUTH_ADDR", "REQUEST_TIMEOUT", "IMPORT_TIMEOUT", "SHUTDOWN_TIMEOUT"} {
				t.Setenv(k, c.env[k])
			}
			got, err := configFromEnv()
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
}

// startRun запускает run на свободном порту; возвращает базовый URL, отмену и канал результата.
func startRun(t *testing.T, handler http.Handler, ready *api.Readiness, shutdownTimeout time.Duration) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	addrCh := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, "127.0.0.1:0", handler, ready, shutdownTimeout, func(a net.Addr) { addrCh <- a })
	}()

	select {
	case a := <-addrCh:
		return "http://" + a.String(), cancel, done
	case err := <-done:
		t.Fatalf("сервер не запустился: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не запустился за 5 секунд")
	}
	return "", nil, nil
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// TestRun запускает настоящий сервер, делает запрос и проверяет остановку:
// после неё /ready отвечает 503.
func TestRun(t *testing.T) {
	ready := api.NewReadiness(nil)
	pong := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			ready.ServeHTTP(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"message":"pong"}`)
	})
	base, cancel, done := startRun(t, pong, ready, time.Second)

	if code, body := get(t, base+"/ping"); code != http.StatusOK || body != `{"message":"pong"}` {
		t.Errorf("ответ %d %q", code, body)
	}
	if code, _ := get(t, base+"/ready"); code != http.StatusOK {
		t.Errorf("/ready до остановки: %d", code)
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
	rec := &statusWriter{header: http.Header{}}
	ready.ServeHTTP(rec, &http.Request{})
	if rec.status != http.StatusServiceUnavailable {
		t.Errorf("/ready после остановки: %d, ожидался 503", rec.status)
	}
}

// Корректная остановка: активный запрос дорабатывает, и только потом run возвращается.
func TestRunGracefulShutdown(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	slow := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})
	base, cancel, done := startRun(t, slow, nil, 5*time.Second)

	result := make(chan string, 1)
	go func() { // t.Fatal нельзя вызывать из горутины, поэтому без get
		resp, err := http.Get(base + "/slow")
		if err != nil {
			result <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		result <- string(body)
	}()
	<-started

	cancel() // SIGTERM
	select {
	case err := <-done:
		t.Fatalf("run вернулся (%v), не дождавшись активного запроса", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if body := <-result; body != "done" {
		t.Errorf("активный запрос получил %q", body)
	}
	if err := <-done; err != nil {
		t.Errorf("run: %v", err)
	}
}

// Если запрос не укладывается в SHUTDOWN_TIMEOUT, соединения закрываются принудительно.
func TestRunShutdownTimeout(t *testing.T) {
	started := make(chan struct{})
	stuck := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})
	base, cancel, done := startRun(t, stuck, nil, 100*time.Millisecond)

	go func() {
		if resp, err := http.Get(base + "/stuck"); err == nil {
			resp.Body.Close()
		}
	}()
	<-started

	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("run не остановился по SHUTDOWN_TIMEOUT")
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("остановка через %s — раньше SHUTDOWN_TIMEOUT", d)
	}
}

func TestRunInvalidAddr(t *testing.T) {
	t.Parallel()
	if err := run(context.Background(), "not-a-valid-address", http.NotFoundHandler(), nil, time.Second, nil); err == nil {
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
	if err := run(context.Background(), ln.Addr().String(), http.NotFoundHandler(), nil, time.Second, nil); err == nil {
		t.Error("ожидалась ошибка: порт уже занят")
	}
}

// Gateway стартует, даже если Ledger ещё недоступен (это видно по /ready),
// и корректно останавливается по отмене ctx.
func TestStartWithoutLedger(t *testing.T) {
	t.Setenv("HTTP_PORT", "0")
	t.Setenv("LEDGER_ADDR", "127.0.0.1:1")
	t.Setenv("AUTH_ADDR", "127.0.0.1:1")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
}

func TestStartRequiresJWTSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", "")
	if err := start(context.Background()); err == nil || !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Errorf("без JWT_SECRET Gateway не должен запускаться, получено %v", err)
	}
}

func TestStartBadConfig(t *testing.T) {
	t.Setenv("REQUEST_TIMEOUT", "быстро")
	if err := start(context.Background()); err == nil || !strings.Contains(err.Error(), "REQUEST_TIMEOUT") {
		t.Errorf("ожидалась ошибка REQUEST_TIMEOUT, получено %v", err)
	}
}

// statusWriter — минимальный ResponseWriter для прямого вызова обработчика.
type statusWriter struct {
	header http.Header
	status int
}

func (w *statusWriter) Header() http.Header         { return w.header }
func (w *statusWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *statusWriter) WriteHeader(code int)        { w.status = code }
