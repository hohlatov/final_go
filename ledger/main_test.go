package main

// Тесты main: runDemo должна проходить все сценарии демонстрации,
// runStatus — выводить состояние; обе возвращают понятные ошибки для плохого файла бюджетов.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ledger/internal/app"
	"ledger/internal/domain"
)

func TestRunDemo(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		var out bytes.Buffer
		if err := runDemo(context.Background(), &out, app.NewInMemory(), "budgets.json"); err != nil {
			t.Fatalf("runDemo: %v\n%s", err, out.String())
		}
		for _, want := range []string{
			"Ledger service started",
			"✗ domain.Transaction   некорректная транзакция",
			"budget exceeded",
			"Проверка пройдена: в хранилище 7 транзакций",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("в выводе нет %q", want)
			}
		}
		if strings.Contains(out.String(), "НЕОЖИДАННО") {
			t.Errorf("есть сценарии с неожиданным результатом:\n%s", out.String())
		}
	})

	errCases := []struct{ name, content, wantSubstr string }{
		{"missing_file", "", "не удалось открыть файл бюджетов"},
		{"broken_json", `[{"category":"Еда","limit":}]`, "синтаксическая ошибка"},
		{"invalid_budget", `[{"category":"Еда","limit":-1}]`, "лимит должен быть больше 0"},
	}
	for _, c := range errCases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "budgets.json")
			if c.content != "" {
				if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := runDemo(context.Background(), &bytes.Buffer{}, app.NewInMemory(), path)
			if err == nil || !strings.Contains(err.Error(), c.wantSubstr) {
				t.Errorf("ожидалась ошибка с %q, получено %v", c.wantSubstr, err)
			}
		})
	}
}

func TestTxHelperPanicsOnBadDate(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("ожидалась паника на некорректной дате")
		}
	}()
	tx(1, "Еда", "", "31.12.2026")
}

// TestRunStatus проверяет вывод состояния на сервисе в памяти
// (main передаёт в runStatus сервис из фабрики app.New).
func TestRunStatus(t *testing.T) {
	ctx := context.Background()
	svc := app.NewInMemory()

	today := time.Now()
	if _, err := svc.AddTransaction(ctx, domain.Transaction{Amount: 450, Category: "Еда", Description: "ланч", Date: today}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runStatus(ctx, &out, svc, "budgets.json"); err != nil {
		t.Fatalf("runStatus: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"Бюджеты из budgets.json загружены.",
		"транспорт       2000.00       0.00    2000.00",
		"Транзакции: всего 1, последние 1",
		"ланч",
		"(посчитан в БД)",
		"еда                  450.00  (1 шт.)",
		"ИТОГО                450.00",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("в выводе нет %q:\n%s", want, out.String())
		}
	}

	t.Run("bad_budgets_file", func(t *testing.T) {
		if err := runStatus(ctx, &bytes.Buffer{}, svc, "missing.json"); err == nil {
			t.Error("ожидалась ошибка для отсутствующего файла")
		}
	})
}

// TestRunServiceDBUnavailable: если фабрика не подключилась к БД, ошибка
// понятная и пароль в неё не попадает.
func TestRunServiceDBUnavailable(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:secret@127.0.0.1:1/cashapp?sslmode=disable&connect_timeout=2")
	err := runService(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "Ledger не запущен") || strings.Contains(err.Error(), "secret") {
		t.Errorf("ожидалась понятная ошибка без пароля, получено %v", err)
	}
}

// TestServeConfigErrors: serve проверяет настройки из env до подключения к БД
// и не печатает пароль в ошибке подключения.
func TestServeConfigErrors(t *testing.T) {
	t.Run("bad_port", func(t *testing.T) {
		t.Setenv("GRPC_PORT", "порт")
		if err := serve(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "GRPC_PORT") {
			t.Errorf("ожидалась ошибка GRPC_PORT, получено %v", err)
		}
	})
	t.Run("db_unavailable", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://u:secret@127.0.0.1:1/cashapp?sslmode=disable&connect_timeout=2")
		err := serve(context.Background(), "")
		if err == nil || !strings.Contains(err.Error(), "PostgreSQL") || strings.Contains(err.Error(), "secret") {
			t.Errorf("ожидалась ошибка подключения без пароля, получено %v", err)
		}
	})
}

// TestHealthcheckNoServer: без запущенного сервера -healthcheck сообщает об ошибке.
func TestHealthcheckNoServer(t *testing.T) {
	t.Setenv("GRPC_PORT", "1")
	if err := runHealthcheck(); err == nil {
		t.Error("ожидалась ошибка: сервер не запущен")
	}
}
