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

	"ledger/pkg/ledger"
)

func TestRunDemo(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		ledger.Reset()
		t.Cleanup(ledger.Reset)

		var out bytes.Buffer
		if err := runDemo(&out, "budgets.json"); err != nil {
			t.Fatalf("runDemo: %v\n%s", err, out.String())
		}
		for _, want := range []string{
			"Ledger service started",
			"✗ ledger.Transaction   некорректная транзакция",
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
			ledger.Reset()
			t.Cleanup(ledger.Reset)

			path := filepath.Join(t.TempDir(), "budgets.json")
			if c.content != "" {
				if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := runDemo(&bytes.Buffer{}, path)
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

// TestRunStatus проверяет вывод состояния на хранилище в памяти
// (main вызывает runStatus после ledger.Connect, здесь Connect не нужен).
func TestRunStatus(t *testing.T) {
	ledger.Reset()
	t.Cleanup(ledger.Reset)

	today := time.Now()
	if err := ledger.AddTransaction(ledger.Transaction{Amount: 450, Category: "Еда", Description: "ланч", Date: today}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runStatus(context.Background(), &out, "budgets.json"); err != nil {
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
		if err := runStatus(context.Background(), &bytes.Buffer{}, "missing.json"); err == nil {
			t.Error("ожидалась ошибка для отсутствующего файла")
		}
	})
}
