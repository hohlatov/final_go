package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMetricsEndpoint(t *testing.T) {
	addr, stop, err := startMetrics("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	resp, err := http.Get("http://" + addr.String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	// Счётчики кеша есть с нуля: пакет cache подключён через internal/app.
	for _, want := range []string{
		`cashcraft_cache_requests_total{cache="report",result="hit"} 0`,
		`cashcraft_cache_requests_total{cache="budgets",result="skipped"} 0`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("в /metrics нет %q", want)
		}
	}
}

func TestMetricsAddr(t *testing.T) {
	t.Setenv("METRICS_PORT", "")
	if got := metricsAddr(); got != "0.0.0.0:9090" {
		t.Errorf("по умолчанию %q", got)
	}
	t.Setenv("METRICS_PORT", "9999")
	if got := metricsAddr(); got != "0.0.0.0:9999" {
		t.Errorf("из METRICS_PORT %q", got)
	}
}
