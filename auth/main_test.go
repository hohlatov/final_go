package main

import (
	"context"
	"strings"
	"testing"
)

func TestPortFromEnv(t *testing.T) {
	for _, c := range []struct {
		env, want string
		ok        bool
	}{{"", "50052", true}, {"6000", "6000", true}, {"порт", "", false}, {"70000", "", false}} {
		t.Setenv("GRPC_PORT", c.env)
		got, err := portFromEnv()
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("GRPC_PORT=%q: %q, %v", c.env, got, err)
		}
	}
}

// Без обязательных настроек Auth не запускается и объясняет, чего не хватает.
func TestServeConfigErrors(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		name, port, shutdown, secret, dsn, want string
	}{
		{"плохой порт", "x", "", secret, "postgres://x", "GRPC_PORT"},
		{"плохой SHUTDOWN_TIMEOUT", "", "никогда", secret, "postgres://x", "SHUTDOWN_TIMEOUT"},
		{"нет JWT_SECRET", "", "", "", "postgres://x", "JWT_SECRET"},
		{"нет DATABASE_URL", "", "", secret, "", "DATABASE_URL"},
		{"база недоступна", "", "", secret, "postgres://u:p@127.0.0.1:1/db?sslmode=disable&connect_timeout=1", "не отвечает"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("GRPC_PORT", c.port)
			t.Setenv("SHUTDOWN_TIMEOUT", c.shutdown)
			t.Setenv("JWT_SECRET", c.secret)
			t.Setenv("DATABASE_URL", c.dsn)
			err := serve(context.Background())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("ожидалась ошибка с %q, получено %v", c.want, err)
			}
		})
	}
}
