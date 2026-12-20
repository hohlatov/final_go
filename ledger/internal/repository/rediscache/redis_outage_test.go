package rediscache_test

// Сценарии отказа настоящего Redis (Testcontainers). Между клиентом и Redis
// стоит toxiproxy: он «останавливает» Redis (отклоняет соединения), «подвешивает»
// его (соединение есть, ответов нет) и возвращает обратно.
//
// Нужен Docker; без него и с флагом -short тест пропускается.

import (
	"context"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	toxiproxy "github.com/Shopify/toxiproxy/v2/client"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	tctoxiproxy "github.com/testcontainers/testcontainers-go/modules/toxiproxy"
	"github.com/testcontainers/testcontainers-go/network"

	"ledger/internal/cache"
	"ledger/internal/domain"
	"ledger/internal/repository/memory"
	"ledger/internal/repository/rediscache"
	"ledger/internal/service"
)

// startRedis поднимает Redis и toxiproxy перед ним; возвращает адрес прокси и управление им.
func startRedis(t *testing.T) (string, *toxiproxy.Proxy) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: тест с контейнерами пропущен")
	}
	// Docker Desktop на Windows: клиент ходит в named pipe, а служебному контейнеру
	// Testcontainers (Ryuk) нужно монтировать Linux-сокет.
	if runtime.GOOS == "windows" && os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", "/var/run/docker.sock")
	}
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx := context.Background()

	nw, err := network.New(ctx)
	if err != nil {
		t.Fatalf("сеть: %v", err)
	}
	t.Cleanup(func() { _ = nw.Remove(context.Background()) })

	redisC, err := tcredis.Run(ctx, "redis:7-alpine", network.WithNetwork([]string{"redis"}, nw))
	testcontainers.CleanupContainer(t, redisC)
	if err != nil {
		t.Fatalf("Redis: %v", err)
	}
	proxyC, err := tctoxiproxy.Run(ctx, "ghcr.io/shopify/toxiproxy:2.12.0",
		tctoxiproxy.WithProxy("redis", "redis:6379"), network.WithNetwork([]string{"toxiproxy"}, nw))
	testcontainers.CleanupContainer(t, proxyC)
	if err != nil {
		t.Fatalf("toxiproxy: %v", err)
	}

	host, port, err := proxyC.ProxiedEndpoint(8666)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := proxyC.URI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := toxiproxy.NewClient(uri).Proxy("redis")
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort(host, port), proxy
}

// within выполняет op и требует, чтобы она уложилась в limit.
func within(t *testing.T, name string, limit time.Duration, op func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // REQUEST_TIMEOUT Gateway
	defer cancel()
	start := time.Now()
	if err := op(ctx); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	took := time.Since(start)
	t.Logf("%s: %s", name, took.Round(time.Millisecond))
	if took > limit {
		t.Errorf("%s заняла %s, допустимо %s", name, took, limit)
	}
}

func TestRedisOutage(t *testing.T) {
	addr, proxy := startRedis(t)

	// Redis недоступен уже при старте: клиент всё равно создаётся.
	if err := proxy.Disable(); err != nil {
		t.Fatal(err)
	}
	c := cache.Open(cache.Config{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	versions := memory.NewVersions()
	svc := service.New(
		rediscache.NewBudgetRepository(memory.NewBudgetRepository(versions), c, versions, rediscache.DefaultTTL),
		memory.NewExpenseRepository(versions), memory.NewTxManager(),
		rediscache.NewReportCache(c, versions, rediscache.DefaultTTL))

	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	nextPeriod := 0

	// works: записи и отчёт выполняются быстро, пока Redis не отвечает.
	works := func(stage string) {
		t.Helper()
		// Запись не обращается к Redis: версия данных меняется в самом хранилище.
		within(t, stage+": SetBudget", cache.OpTimeout, func(ctx context.Context) error {
			_, err := svc.SetBudget(ctx, domain.Budget{Category: "еда", Limit: 1000})
			return err
		})
		within(t, stage+": AddTransaction", cache.OpTimeout, func(ctx context.Context) error {
			_, err := svc.AddTransaction(ctx, domain.Transaction{Amount: 1, Category: "еда", Date: day})
			return err
		})
		skippedReport := testutil.ToFloat64(cache.Requests(cache.KindReport, cache.ResultSkipped))
		skippedBudgets := testutil.ToFloat64(cache.Requests(cache.KindBudgets, cache.ResultSkipped))
		// Отчёт: по одному неудачному чтению отчёта и бюджетов, без повторного ожидания на запись.
		within(t, stage+": GetReportSummary", 3*cache.OpTimeout, func(ctx context.Context) error {
			r, err := svc.GetReportSummary(ctx, day, day)
			if err == nil && r.FromCache {
				t.Errorf("%s: отчёт не мог прийти из кеша", stage)
			}
			return err
		})
		if got := testutil.ToFloat64(cache.Requests(cache.KindReport, cache.ResultSkipped)) - skippedReport; got != 1 {
			t.Errorf("%s: skipped{report} вырос на %v, ожидалось 1", stage, got)
		}
		if got := testutil.ToFloat64(cache.Requests(cache.KindBudgets, cache.ResultSkipped)) - skippedBudgets; got != 1 {
			t.Errorf("%s: skipped{budgets} вырос на %v, ожидалось 1", stage, got)
		}
	}

	// cacheBack: после возврата Redis кеш снова работает без перезапуска.
	cacheBack := func(stage string) {
		t.Helper()
		nextPeriod++ // новый период: в кеше не могло остаться старого отчёта за него
		from := day.AddDate(0, 0, -nextPeriod)
		deadline := time.Now().Add(10 * time.Second)
		for {
			r, err := svc.GetReportSummary(context.Background(), from, day)
			if err != nil {
				t.Fatalf("%s: %v", stage, err)
			}
			if r.FromCache {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: кеш не заработал за 10 секунд", stage)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	works("Redis выключен при старте")
	if err := proxy.Enable(); err != nil {
		t.Fatal(err)
	}
	cacheBack("Redis появился после старта")

	// Завис: соединение открыто, данные не проходят.
	if _, err := proxy.AddToxic("hang", "timeout", "upstream", 1, toxiproxy.Attributes{"timeout": 0}); err != nil {
		t.Fatal(err)
	}
	works("Redis завис")
	if err := proxy.RemoveToxic("hang"); err != nil {
		t.Fatal(err)
	}
	cacheBack("Redis отвис")

	// Остановлен во время работы: соединения обрываются и отклоняются.
	if err := proxy.Disable(); err != nil {
		t.Fatal(err)
	}
	works("Redis остановлен")
	if err := proxy.Enable(); err != nil {
		t.Fatal(err)
	}
	cacheBack("Redis запущен снова")
}
