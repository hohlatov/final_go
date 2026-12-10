package main

// Архитектурный тест Gateway (ДЗ 12): Gateway не содержит кода Ledger и не
// импортирует модуль ledger. Бизнес-логика вызывается только по gRPC через
// локально сгенерированный пакет gateway/ledger/v1.

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestGatewayTalksToLedgerOnlyViaGRPC(t *testing.T) {
	t.Parallel()

	forbidden := []string{"database/sql", "github.com/jackc/pgx", "github.com/redis", "ledger/", "auth/"}
	for _, dir := range []string{".", "internal/api", "internal/ledgerclient", "internal/authclient", "internal/jwtauth"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go")) // вместе с тестами: им тоже нельзя
		if len(files) == 0 {
			t.Fatalf("в %s нет Go-файлов", dir)
		}
		for _, f := range files {
			parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range parsed.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, bad := range forbidden {
					if strings.HasPrefix(p, bad) {
						t.Errorf("%s импортирует %s: Gateway работает с Ledger только по gRPC (gateway/ledger/v1)", f, p)
					}
				}
			}
		}
	}
}
