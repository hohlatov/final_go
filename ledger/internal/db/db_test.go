package db

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestDSNFromEnv(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"defaults", nil, "postgres://postgres:postgres@localhost:5432/cashapp?sslmode=disable"},
		{"database_url_wins",
			map[string]string{"DATABASE_URL": "postgres://u:p@db:6543/x?sslmode=require", "DB_HOST": "ignored"},
			"postgres://u:p@db:6543/x?sslmode=require"},
		{"separate_vars",
			map[string]string{"DB_HOST": "pg", "DB_PORT": "5433", "DB_USER": "cash", "DB_PASS": "s3cr3t", "DB_NAME": "cashcraft"},
			"postgres://cash:s3cr3t@pg:5433/cashcraft?sslmode=disable"},
		{"special_chars_in_password",
			map[string]string{"DB_PASS": "p@ss:w/rd"},
			"postgres://postgres:p%40ss%3Aw%2Frd@localhost:5432/cashapp?sslmode=disable"},
		{"ipv6_host", map[string]string{"DB_HOST": "::1"}, "postgres://postgres:postgres@[::1]:5432/cashapp?sslmode=disable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, k := range []string{"DATABASE_URL", "DB_HOST", "DB_PORT", "DB_USER", "DB_PASS", "DB_NAME", "DB_SSLMODE"} {
				t.Setenv(k, "")
				os.Unsetenv(k)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := DSNFromEnv(); got != c.want {
				t.Errorf("DSN = %q, ожидался %q", got, c.want)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	t.Parallel()
	got := Redact("postgres://user:topsecret@localhost:5432/cashapp?sslmode=disable")
	if strings.Contains(got, "topsecret") || !strings.Contains(got, "user:xxxxx@localhost") {
		t.Errorf("Redact = %q", got)
	}
	if got := Redact("host=localhost password=topsecret"); strings.Contains(got, "topsecret") {
		t.Errorf("пароль в нестандартном DSN не скрыт: %q", got)
	}
}

func TestOpenUnreachable(t *testing.T) {
	t.Parallel()
	// Порт 1 заведомо закрыт: Open должна вернуть понятную ошибку, а не зависнуть.
	_, err := Open(context.Background(), "postgres://u:p@127.0.0.1:1/x?sslmode=disable&connect_timeout=2")
	if err == nil || !strings.Contains(err.Error(), "база данных не отвечает") {
		t.Errorf("ожидалась ошибка подключения, получено %v", err)
	}
}

func TestOpenPoolSettings(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL не задана")
	}
	conn, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := conn.Stats().MaxOpenConnections; got != MaxOpenConns {
		t.Errorf("MaxOpenConnections = %d, ожидалось %d", got, MaxOpenConns)
	}
}
