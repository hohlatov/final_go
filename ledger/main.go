package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ledger/internal/app"
	"ledger/internal/domain"
	"ledger/internal/grpcserver"
	"ledger/internal/service"
)

func main() {
	budgetsPath := flag.String("budgets", "", "JSON-файл с бюджетами: загрузить в БД (с -status или перед запуском сервера)")
	status := flag.Bool("status", false, "вывести состояние БД (бюджеты, транзакции, отчёт) и выйти, без gRPC-сервера")
	demo := flag.Bool("demo", false, "консольная демонстрация ДЗ 3–4 в памяти, без БД (бюджеты из -budgets или budgets.json)")
	healthcheck := flag.Bool("healthcheck", false, "проверить health-статус запущенного сервера на localhost:$GRPC_PORT (для Docker)")
	flag.Parse()

	switch {
	case *healthcheck:
		if err := runHealthcheck(); err != nil {
			fmt.Fprintln(os.Stderr, "ledger не готов:", err)
			os.Exit(1)
		}
	case *demo:
		path := *budgetsPath
		if path == "" {
			path = "budgets.json"
		}
		// Демонстрация работает с хранилищем в памяти: результат не зависит от БД.
		if err := runDemo(context.Background(), os.Stdout, app.NewInMemory(), path); err != nil {
			log.Fatalf("ошибка: %v", err)
		}
	case *status:
		if err := runService(context.Background(), *budgetsPath); err != nil {
			log.Fatalf("ошибка: %v", err)
		}
	default:
		// SIGTERM присылает docker stop / docker compose down, SIGINT — Ctrl+C.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := serve(ctx, *budgetsPath); err != nil {
			log.Fatalf("Ledger не запущен: %v", err)
		}
	}
}

// serve — основной режим (ДЗ 12): подключение к PostgreSQL и Redis, сервис
// бизнес-логики, gRPC-сервер на 0.0.0.0:$GRPC_PORT. Работает до отмены ctx,
// затем корректно останавливает сервер и закрывает подключения.
func serve(ctx context.Context, budgetsPath string) error {
	cfg, err := grpcserver.ConfigFromEnv()
	if err != nil {
		return err
	}

	a, err := app.Open(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err := a.Close(); err != nil {
			log.Printf("ошибка при закрытии подключений: %v", err)
		} else {
			log.Println("Ledger: подключения к PostgreSQL и Redis закрыты")
		}
	}()

	if budgetsPath != "" {
		d := &demo{ctx: ctx, w: io.Discard, svc: a.Service}
		if err := d.loadBudgetsFromFile(budgetsPath); err != nil {
			return err
		}
		log.Printf("Ledger: бюджеты из %s загружены", budgetsPath)
	}

	// Метрики — вспомогательные: занятый порт не мешает работе сервиса.
	if addr, stop, err := startMetrics(metricsAddr()); err != nil {
		log.Printf("ledger: ВНИМАНИЕ: метрики недоступны: %v", err)
	} else {
		defer stop()
		log.Printf("ledger: метрики на http://%s/metrics", addr)
	}

	return grpcserver.Run(ctx, cfg, a.Service, a.Ping, nil)
}

// runHealthcheck опрашивает health-сервис своего же процесса в контейнере.
func runHealthcheck() error {
	cfg, err := grpcserver.ConfigFromEnv()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// IP, а не localhost: иначе gRPC-клиент идёт в DNS, и медленный
	// DNS в Docker делает здоровый сервис «unhealthy».
	return grpcserver.Probe(ctx, "127.0.0.1:"+cfg.Port)
}

// runService получает готовый сервис из фабрики и показывает состояние хранилища (-status).
func runService(ctx context.Context, budgetsPath string) error {
	svc, closeFn, err := app.New(ctx)
	if err != nil {
		return fmt.Errorf("Ledger не запущен: %w", err)
	}
	defer func() {
		if err := closeFn(); err != nil {
			log.Printf("ошибка при закрытии подключений: %v", err)
		}
	}()
	return runStatus(ctx, os.Stdout, svc, budgetsPath)
}

// runStatus показывает, что хранится в подключённом хранилище: бюджеты с
// исполнением, последние транзакции и отчёт за текущий месяц. Если задан
// budgetsPath, сначала загружает из него бюджеты (UPSERT).
func runStatus(ctx context.Context, w io.Writer, svc service.Service, budgetsPath string) error {
	d := &demo{ctx: ctx, w: w, svc: svc}

	if budgetsPath != "" {
		if err := d.loadBudgetsFromFile(budgetsPath); err != nil {
			return err
		}
		d.printf("Бюджеты из %s загружены.\n", budgetsPath)
	}

	d.section("Бюджеты")
	if err := d.printBudgets(); err != nil {
		return err
	}

	txs, err := svc.ListTransactions(ctx)
	if err != nil {
		return err
	}
	const lastN = 10
	d.section(fmt.Sprintf("Транзакции: всего %d, последние %d", len(txs), min(lastN, len(txs))))
	d.printTransactions(txs[:min(lastN, len(txs))])

	now := time.Now()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	report, err := svc.GetReportSummary(ctx, from, now)
	if err != nil {
		return err
	}
	source := "посчитан в БД"
	if report.FromCache {
		source = "из кеша Redis"
	}
	d.section(fmt.Sprintf("Отчёт %s — %s (%s)", report.From, report.To, source))
	for _, c := range report.Categories {
		d.printf("%-14s %12.2f  (%d шт.)\n", c.Category, c.Total, c.Count)
	}
	d.printf("%-14s %12.2f\n", "ИТОГО", report.Total)
	return nil
}

// runDemo выполняет консольную демонстрацию ДЗ 3–4 и пишет её в w.
// main передаёт сервис в памяти (app.NewInMemory), поэтому результат всегда
// одинаковый и не зависит от данных в БД.
func runDemo(ctx context.Context, w io.Writer, svc service.Service, budgetsPath string) error {
	d := &demo{ctx: ctx, w: w, svc: svc}
	d.println("Ledger service started")

	// 1. Начальные бюджеты задаются через SetBudget.
	d.section("1. Начальные бюджеты (SetBudget)")
	for _, b := range []domain.Budget{
		{Category: "Еда", Limit: 5000},
		{Category: "Транспорт", Limit: 3000},
	} {
		if _, err := svc.SetBudget(ctx, b); err != nil {
			return fmt.Errorf("не удалось установить бюджет: %w", err)
		}
		d.printf("установлен бюджет: %-12s %10.2f\n", b.Category, b.Limit)
	}

	// 2. Загрузка бюджетов из файла (os.Open + bufio.NewReader).
	// Бюджет «Транспорт» из файла заменяет начальный.
	d.section("2. Загрузка бюджетов из " + budgetsPath)
	if err := d.loadBudgetsFromFile(budgetsPath); err != nil {
		return err
	}
	d.println("бюджеты загружены")
	if err := d.printBudgets(); err != nil {
		return err
	}

	// 3. Как обрабатываются некорректные входные данные.
	d.section("3. Ошибки загрузки бюджетов")
	if err := d.loadBudgetsFromFile("missing.json"); err != nil {
		d.println("ошибка:", err)
	}
	for _, bad := range []string{
		`[{"category": "Еда", "limit": 5000,}]`,
		`[{"category": "Еда", "limit": "много"}]`,
		`[{"category": "Еда", "limt": 5000}]`,
		`[{"category": "Еда", "limit": -100}]`,
		`{"category": "Еда", "limit": 5000}`,
	} {
		if err := svc.LoadBudgets(ctx, strings.NewReader(bad)); err != nil {
			d.printf("%-42s -> %v\n", bad, err)
		}
	}

	// 4. Полиморфизм: CheckValid принимает любой Validatable — и транзакцию, и бюджет.
	d.section("4. Проверка через интерфейс Validatable (CheckValid)")
	objects := []domain.Validatable{
		tx(1250.50, "Еда", "Корректная транзакция", "2026-11-02"),
		domain.Transaction{Amount: -300, Category: "", Description: "Всё неправильно"},
		domain.Budget{Category: "Еда", Limit: 5000},
		domain.Budget{Category: "Подписки", Limit: 0},
		&domain.Budget{Category: "   ", Limit: -10},
	}
	for _, obj := range objects {
		// Validate ничего не логирует, ошибку выводит вызывающий код.
		if err := domain.CheckValid(obj); err != nil {
			d.printf("✗ %-20T %v\n", obj, err)
		} else {
			d.printf("✓ %-20T корректно\n", obj)
		}
	}

	// 5. Сценарии добавления транзакций (Validate вызывается внутри Service.AddTransaction).
	d.section("5. Добавление транзакций")
	scenarios := []struct {
		tx      domain.Transaction
		wantErr error // nil — ожидается успех
	}{
		{tx(1250.50, "Еда", "Покупки в супермаркете", "2026-11-02"), nil},
		{tx(3200, "Еда", "Закупка на неделю", "2026-11-09"), nil},
		{tx(800, "Еда", "Ресторан (превышение бюджета)", "2026-11-12"), domain.ErrBudgetExceeded},
		{tx(549.50, "еда", "Ровно до лимита", "2026-11-14"), nil},
		{tx(350, "Транспорт", "Такси до университета", "2026-11-03"), nil},
		{tx(1800, "Транспорт", "Проездной (превышение бюджета)", "2026-11-05"), domain.ErrBudgetExceeded},
		{tx(4990, "Образование", "Подписка на курс по Go", "2026-11-10"), nil},
		{tx(10000, "Подарки", "Категория без бюджета", "2026-11-15"), nil},
		{tx(0, "Прочее", "Нулевая сумма", "2026-11-16"), domain.ErrInvalidAmount},
		{tx(-200, "Еда", "Отрицательная сумма", "2026-11-16"), domain.ErrInvalidAmount},
		{tx(150, "  ", "Пустая категория", "2026-11-16"), domain.ErrEmptyCategory},
	}
	for _, s := range scenarios {
		d.addAndReport(s.tx, s.wantErr)
	}

	// 6. Увеличиваем лимит через SetBudget и повторяем отклонённую транзакцию.
	d.section("6. Обновление бюджета и повторная попытка")
	if _, err := svc.SetBudget(ctx, domain.Budget{Category: "Транспорт", Limit: 2500}); err != nil {
		return fmt.Errorf("не удалось обновить бюджет: %w", err)
	}
	d.println("лимит «Транспорт» увеличен до 2500.00")
	d.addAndReport(tx(1800, "Транспорт", "Проездной (после увеличения лимита)", "2026-11-05"), nil)

	// 7. Итог.
	d.section("7. Сохранённые транзакции (новые первыми)")
	list, err := svc.ListTransactions(ctx)
	if err != nil {
		return err
	}
	d.printTransactions(list)

	d.section("8. Исполнение бюджетов")
	if err := d.printBudgets(); err != nil {
		return err
	}

	d.println()
	if d.unexpected > 0 {
		return fmt.Errorf("сценариев с неожиданным результатом: %d", d.unexpected)
	}
	if len(list) != d.accepted {
		return fmt.Errorf("принято %d транзакций, а в хранилище %d", d.accepted, len(list))
	}
	d.printf("Проверка пройдена: в хранилище %d транзакций, все отклонённые отсутствуют.\n", len(list))
	return nil
}

// loadBudgetsFromFile открывает файл и передаёт буферизованный reader в Service.LoadBudgets.
func (d *demo) loadBudgetsFromFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("не удалось открыть файл бюджетов %q: %w", path, err)
	}
	defer f.Close()

	if err := d.svc.LoadBudgets(d.ctx, bufio.NewReader(f)); err != nil {
		return fmt.Errorf("файл %q: %w", path, err)
	}
	return nil
}

// demo печатает ход демонстрации и считает результаты сценариев.
// Сервис передаётся извне: demo не знает, где хранятся данные.
type demo struct {
	ctx        context.Context
	svc        service.Service
	w          io.Writer
	accepted   int // сколько транзакций сохранено
	unexpected int // сколько сценариев дали не тот результат, что ожидался
}

func (d *demo) printf(format string, args ...any) { fmt.Fprintf(d.w, format, args...) }
func (d *demo) println(args ...any)               { fmt.Fprintln(d.w, args...) }
func (d *demo) section(title string)              { d.printf("\n=== %s ===\n", title) }

// addAndReport добавляет транзакцию, печатает результат и сверяет его с ожидаемым.
func (d *demo) addAndReport(t domain.Transaction, wantErr error) {
	_, err := d.svc.AddTransaction(d.ctx, t)

	status := "✓"
	if (wantErr == nil) != (err == nil) || (wantErr != nil && !errors.Is(err, wantErr)) {
		status = "✗ НЕОЖИДАННО"
		d.unexpected++
	}

	if err != nil {
		d.printf("%s ОТКАЗ   %-12s %9.2f  %s\n           причина: %v\n",
			status, t.Category, t.Amount, t.Description, err)
		return
	}
	d.accepted++
	d.printf("%s ПРИНЯТО %-12s %9.2f  %s\n", status, t.Category, t.Amount, t.Description)
}

func (d *demo) printBudgets() error {
	budgets, err := d.svc.ListBudgets(d.ctx)
	if err != nil {
		return err
	}
	d.printf("%-12s %10s %10s %10s\n", "Категория", "Лимит", "Потрачено", "Остаток")
	for _, b := range budgets {
		spent, err := d.svc.SpentByCategory(d.ctx, b.Category)
		if err != nil {
			return err
		}
		d.printf("%-12s %10.2f %10.2f %10.2f\n", b.Category, b.Limit, spent, b.Limit-spent)
	}
	return nil
}

func (d *demo) printTransactions(txs []domain.Transaction) {
	d.printf("%-4s %-12s %-12s %10s  %s\n", "ID", "Дата", "Категория", "Сумма", "Описание")
	for _, t := range txs {
		d.printf("%-4d %-12s %-12s %10.2f  %s\n",
			t.ID, t.Date.Format("2006-01-02"), t.Category, t.Amount, t.Description)
	}
}

// tx — короткий конструктор транзакции для демонстрации.
// Даты задаются литералами в коде, поэтому ошибка разбора — ошибка программиста.
func tx(amount float64, category, description, date string) domain.Transaction {
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		panic(fmt.Sprintf("некорректная дата %q: %v", date, err))
	}
	return domain.Transaction{Amount: amount, Category: category, Description: description, Date: d}
}
