package grpcserver

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"

	"ledger/internal/app"
	ledgerv1 "ledger/ledger/v1"
)

func TestImportTransactionsCSV(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())
	if _, err := c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: "кафе", Limit: 1000}); err != nil {
		t.Fatal(err)
	}

	// Банковская выгрузка: точка с запятой, русские колонки, минус у списаний.
	file := "Дата;Сумма;Категория;Описание\n" +
		"01.09.2025;-500,00;Еда;Продукты\n" + // строка 2: принята
		"02.09.2025;abc;Еда;\n" + // строка 3: сумма не число (csvio)
		"03.09.2025;-900;Кафе;Ужин\n" + // строка 4: принята
		"04.09.2025;-200;Кафе;Обед\n" + // строка 5: 900 + 200 > 1000 — бюджет
		"05.09.2025;-10;;Без категории\n" // строка 6: пустая категория (домен)

	resp, err := c.ImportTransactionsCSV(ctx, &ledgerv1.ImportTransactionsCSVRequest{Content: []byte(file), Workers: 1})
	if err != nil {
		t.Fatalf("ImportTransactionsCSV: %v", err)
	}
	if resp.GetTotal() != 5 || resp.GetAccepted() != 2 || resp.GetRejected() != 3 {
		t.Fatalf("сводка total=%d accepted=%d rejected=%d, ожидалось 5/2/3", resp.GetTotal(), resp.GetAccepted(), resp.GetRejected())
	}
	want := []struct {
		line, index int32
		substr      string
	}{
		{3, 1, `сумма "abc" не является числом`},
		{5, 3, "budget exceeded"},
		{6, 4, "категория не может быть пустой"},
	}
	if len(resp.GetErrors()) != len(want) {
		t.Fatalf("ошибки %v", resp.GetErrors())
	}
	for i, w := range want {
		e := resp.GetErrors()[i]
		if e.GetLine() != w.line || e.GetIndex() != w.index || !strings.Contains(e.GetError(), w.substr) {
			t.Errorf("ошибка %d: line=%d index=%d %q; ожидалось line=%d index=%d с %q",
				i, e.GetLine(), e.GetIndex(), e.GetError(), w.line, w.index, w.substr)
		}
	}

	list, _ := c.ListTransactions(ctx, nil)
	if len(list.GetTransactions()) != 2 {
		t.Errorf("в хранилище %d транзакций, ожидалось 2", len(list.GetTransactions()))
	}
}

func TestImportTransactionsCSVBadFile(t *testing.T) {
	c := newClient(t, app.NewInMemory())
	for name, file := range map[string]string{
		"пустой":           "",
		"нет колонок":      "foo,bar\n1,2\n",
		"только заголовок": "date,amount,category\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.ImportTransactionsCSV(context.Background(), &ledgerv1.ImportTransactionsCSVRequest{Content: []byte(file)})
			expectCode(t, err, codes.InvalidArgument, "некорректный CSV-файл")
		})
	}
}

func TestExportTransactionsCSV(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())
	for _, tx := range []*ledgerv1.CreateTransactionRequest{
		{Amount: 100, Category: "еда", Description: "август", Date: "2025-08-31"},
		{Amount: 250.5, Category: "еда", Description: "сентябрь, обед", Date: "2025-09-01"},
		{Amount: 40, Category: "такси", Date: "2025-09-30"},
	} {
		if _, err := c.AddTransaction(ctx, tx); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("весь период", func(t *testing.T) {
		f, err := c.ExportTransactionsCSV(ctx, &ledgerv1.ExportTransactionsRequest{})
		if err != nil || f.GetRows() != 3 {
			t.Fatalf("строк %d, ошибка %v", f.GetRows(), err)
		}
	})

	t.Run("сентябрь", func(t *testing.T) {
		f, err := c.ExportTransactionsCSV(ctx, &ledgerv1.ExportTransactionsRequest{From: "2025-09-01", To: "2025-09-30"})
		if err != nil {
			t.Fatal(err)
		}
		want := "id,date,amount,category,description\n" +
			"3,2025-09-30,40.00,такси,\n" +
			"2,2025-09-01,250.50,еда,\"сентябрь, обед\"\n"
		if string(f.GetContent()) != want || f.GetRows() != 2 {
			t.Errorf("получено (%d строк):\n%s\nожидалось:\n%s", f.GetRows(), f.GetContent(), want)
		}
	})

	t.Run("ошибки периода", func(t *testing.T) {
		_, err := c.ExportTransactionsCSV(ctx, &ledgerv1.ExportTransactionsRequest{From: "01.09.2025"})
		expectCode(t, err, codes.InvalidArgument, "ГГГГ-ММ-ДД")
		_, err = c.ExportTransactionsCSV(ctx, &ledgerv1.ExportTransactionsRequest{From: "2025-10-01", To: "2025-09-01"})
		expectCode(t, err, codes.InvalidArgument, "начало периода")
	})
}

func TestReportSummaryBudgets(t *testing.T) {
	ctx := context.Background()
	c := newClient(t, app.NewInMemory())
	_, _ = c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: "еда", Limit: 1000})
	_, _ = c.SetBudget(ctx, &ledgerv1.CreateBudgetRequest{Category: "кино", Limit: 500})
	_, _ = c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 250, Category: "еда", Date: "2025-09-10"})
	_, _ = c.AddTransaction(ctx, &ledgerv1.CreateTransactionRequest{Amount: 70, Category: "такси", Date: "2025-09-11"})

	r, err := c.GetReportSummary(ctx, &ledgerv1.ReportSummaryRequest{From: "2025-09-01", To: "2025-09-30"})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetTotal() != 320 || r.GetBudgetLimit() != 1500 || r.GetBudgetSpent() != 250 || r.GetBudgetUsedPercent() != 16.67 {
		t.Errorf("итоги: total=%v limit=%v spent=%v percent=%v", r.GetTotal(), r.GetBudgetLimit(), r.GetBudgetSpent(), r.GetBudgetUsedPercent())
	}
	cats := r.GetCategories()
	if len(cats) != 3 {
		t.Fatalf("категории %v", cats)
	}
	if c := cats[0]; c.GetCategory() != "еда" || c.GetLimit() != 1000 || c.GetBudgetUsedPercent() != 25 {
		t.Errorf("еда: %v", c)
	}
	if c := cats[1]; c.GetCategory() != "кино" || c.GetTotal() != 0 || c.GetLimit() != 500 || c.GetBudgetUsedPercent() != 0 {
		t.Errorf("кино (бюджет без расходов): %v", c)
	}
	if c := cats[2]; c.GetCategory() != "такси" || c.GetLimit() != 0 {
		t.Errorf("такси (без бюджета): %v", c)
	}
}

// Пользователь приходит метаданными x-user-id: у каждого свои данные.
func TestUserMetadata(t *testing.T) {
	c := newClient(t, app.NewInMemory())
	as := func(id string) context.Context {
		return metadata.AppendToOutgoingContext(context.Background(), UserMetadataKey, id)
	}
	if _, err := c.AddTransaction(as("1"), &ledgerv1.CreateTransactionRequest{Amount: 10, Category: "еда", Date: "2025-09-01"}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"1": 1, "2": 0} {
		list, err := c.ListTransactions(as(id), nil)
		if err != nil || len(list.GetTransactions()) != want {
			t.Errorf("пользователь %s: %d транзакций (%v), ожидалось %d", id, len(list.GetTransactions()), err, want)
		}
	}
	_, err := c.ListTransactions(as("abc"), nil)
	expectCode(t, err, codes.InvalidArgument, "x-user-id")
}
