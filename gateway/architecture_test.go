package main

// Архитектурный тест Gateway: он зависит только от интерфейса сервиса и
// фабрики Ledger (пакет ledger/pkg/ledger), но не от деталей хранения.

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestGatewayDependsOnlyOnServiceAPI(t *testing.T) {
	t.Parallel()

	forbidden := []string{"database/sql", "github.com/jackc/pgx", "github.com/redis", "ledger/internal"}
	for _, dir := range []string{".", "internal/api"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go")) // вместе с тестами: им тоже нельзя
		for _, f := range files {
			parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range parsed.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, bad := range forbidden {
					if strings.HasPrefix(p, bad) {
						t.Errorf("%s импортирует %s: Gateway должен работать только через ledger/pkg/ledger", f, p)
					}
				}
				if strings.HasPrefix(p, "ledger/") && p != "ledger/pkg/ledger" {
					t.Errorf("%s импортирует %s: из Ledger разрешён только ledger/pkg/ledger", f, p)
				}
			}
		}
	}
}
