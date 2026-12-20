package cache

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"
)

// Значения метки cache.
const (
	KindReport  = "report"
	KindBudgets = "budgets"
)

// Значения метки result.
const (
	ResultHit     = "hit"     // значение взято из кеша
	ResultMiss    = "miss"    // ключа нет
	ResultError   = "error"   // Redis не ответил или значение повреждено
	ResultSkipped = "skipped" // запись в кеш не делали: чтение перед ней закончилось ошибкой
)

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "cashcraft_cache_requests_total",
		Help: "Обращения к кешу по результату.",
	}, []string{"cache", "result"})

	duration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "cashcraft_redis_operation_duration_seconds",
		Help:    "Длительность операций с Redis.",
		Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1},
	}, []string{"operation", "status"})
)

func init() {
	// Счётчики видны в /metrics с нуля, а не после первого события.
	for _, kind := range []string{KindReport, KindBudgets} {
		for _, result := range []string{ResultHit, ResultMiss, ResultError, ResultSkipped} {
			requests.WithLabelValues(kind, result)
		}
	}
}

// Count увеличивает счётчик обращений к кешу.
func Count(kind, result string) { requests.WithLabelValues(kind, result).Inc() }

// Requests — счётчик для тестов.
func Requests(kind, result string) prometheus.Counter { return requests.WithLabelValues(kind, result) }

// durationHook измеряет время каждой команды Redis.
type durationHook struct{}

func (durationHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (durationHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmd)
		observe(cmd.Name(), start, err)
		return err
	}
}

func (durationHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmds)
		observe("pipeline", start, err)
		return err
	}
}

func observe(operation string, start time.Time, err error) {
	status := "ok"
	if err != nil && !errors.Is(err, redis.Nil) {
		status = "error"
	}
	duration.WithLabelValues(operation, status).Observe(time.Since(start).Seconds())
}
