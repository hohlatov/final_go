package main

// Тесты консольной демонстрации: run должна проходить все сценарии из main
// и возвращать понятные ошибки, если файл бюджетов недоступен или некорректен.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ledger/pkg/ledger"
)

func TestRun(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		ledger.Reset()
		t.Cleanup(ledger.Reset)

		var out bytes.Buffer
		if err := run(&out, "budgets.json"); err != nil {
			t.Fatalf("run: %v\n%s", err, out.String())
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
			err := run(&bytes.Buffer{}, path)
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
