package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// defaultMetricsPort — порт HTTP-сервера метрик (METRICS_PORT).
const defaultMetricsPort = "9090"

// startMetrics отдаёт метрики Prometheus на GET /metrics по адресу addr.
// Возвращает фактический адрес и функцию остановки.
func startMetrics(addr string) (net.Addr, func(), error) {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(lis); !errors.Is(err, http.ErrServerClosed) {
			log.Printf("ledger: сервер метрик остановился: %v", err)
		}
	}()
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	return lis.Addr(), stop, nil
}

func metricsAddr() string {
	port := strings.TrimSpace(os.Getenv("METRICS_PORT"))
	if port == "" {
		port = defaultMetricsPort
	}
	return "0.0.0.0:" + port
}
