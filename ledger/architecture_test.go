package main

// Архитектурный тест: зависимости между слоями направлены внутрь, к домену.
// Импорты читаются из исходников (без _test.go), поэтому тест падает сразу,
// как только кто-то добавит запрещённый импорт.

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// imports возвращает импорты пакета в каталоге dir (только не тестовые файлы).
func imports(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("в %s нет Go-файлов: %v", dir, err)
	}
	var result []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			result = append(result, p)
		}
	}
	return result
}

func TestLayerDependencies(t *testing.T) {
	t.Parallel()

	// Для каждого слоя — что ему разрешено импортировать из проекта и сторонних пакетов.
	// Всё, что начинается с "ledger/" или содержит точку в первом элементе пути
	// (github.com/...), должно быть в списке; стандартная библиотека разрешена,
	// кроме явно запрещённых пакетов.
	rules := []struct {
		dir       string
		allowed   []string
		forbidden []string // пакеты стандартной библиотеки, которые слою нельзя
	}{
		{"internal/domain", nil, []string{"database/sql", "net/http"}},
		{"internal/service", []string{"ledger/internal/domain"}, []string{"database/sql", "net/http"}},
		{"internal/repository/pg", []string{"ledger/internal/domain"}, []string{"net/http"}},
		{"internal/repository/memory", []string{"ledger/internal/domain"}, []string{"database/sql", "net/http"}},
		{"internal/repository/rediscache", []string{"ledger/internal/domain", "ledger/internal/cache"}, []string{"database/sql", "net/http"}},
		// Формат CSV — адаптер: переводит строки файла в доменные транзакции и обратно.
		{"internal/csvio", []string{"ledger/internal/domain"}, []string{"database/sql", "net/http"}},
		// Транспорт gRPC (ДЗ 12) знает только сервис, домен, формат CSV и сгенерированный контракт.
		{"internal/grpcserver", []string{
			"ledger/internal/domain", "ledger/internal/service", "ledger/internal/csvio", "ledger/ledger/v1",
			"google.golang.org/grpc", "google.golang.org/grpc/codes", "google.golang.org/grpc/status", "google.golang.org/grpc/metadata",
			"google.golang.org/grpc/credentials/insecure", "google.golang.org/grpc/health",
			"google.golang.org/grpc/health/grpc_health_v1", "google.golang.org/grpc/reflection",
			"google.golang.org/protobuf/types/known/emptypb",
		}, []string{"database/sql", "net/http"}},
	}
	for _, r := range rules {
		t.Run(r.dir, func(t *testing.T) {
			t.Parallel()
			for _, imp := range imports(t, r.dir) {
				first, _, _ := strings.Cut(imp, "/")
				external := first == "ledger" || strings.Contains(first, ".")
				if external && !contains(r.allowed, imp) {
					t.Errorf("%s импортирует %s — нарушение направления зависимостей", r.dir, imp)
				}
				if contains(r.forbidden, imp) {
					t.Errorf("%s импортирует %s — слою это запрещено", r.dir, imp)
				}
			}
		})
	}
}

// Ни один слой, кроме сборки (app) и тестовых помощников, не знает про репозитории.
func TestOnlyAppKnowsRepositories(t *testing.T) {
	t.Parallel()
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == "migrations" {
			return err
		}
		path = filepath.ToSlash(path) // в Windows разделитель — обратная косая черта
		if path == "internal/app" || path == "internal/testdb" || strings.HasPrefix(path, "internal/repository") {
			return nil
		}
		if matches, _ := filepath.Glob(filepath.Join(path, "*.go")); len(matches) == 0 {
			return nil
		}
		for _, imp := range imports(t, path) {
			if strings.HasPrefix(imp, "ledger/internal/repository") {
				t.Errorf("%s импортирует %s: реализации хранения знает только internal/app", path, imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
