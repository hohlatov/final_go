package csvio

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"ledger/internal/domain"
)

func date(s string) time.Time {
	d, err := time.Parse(domain.DateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestReadTransactions(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantRows []Row
		wantErrs []RowError
	}{
		{
			name: "английский заголовок, запятая",
			in:   "date,amount,category,description\n2025-09-01,1500.50,Еда,Продукты\n",
			wantRows: []Row{{Line: 2, Tx: domain.Transaction{
				Date: date("2025-09-01"), Amount: 1500.50, Category: "Еда", Description: "Продукты"}}},
		},
		{
			name: "банковская выгрузка: ; русские колонки, ДД.ММ.ГГГГ, 1 234,56, минус, лишние колонки",
			in: "\xEF\xBB\xBFДата операции;Номер карты;Сумма операции;Категория;Описание\n" +
				"05.09.2025 14:30;*1234;-1 234,56;Транспорт;Такси\n" +
				"06.09.2025;*1234;-99,90;Кафе;\n",
			wantRows: []Row{
				{Line: 2, Tx: domain.Transaction{Date: date("2025-09-05"), Amount: 1234.56, Category: "Транспорт", Description: "Такси"}},
				{Line: 3, Tx: domain.Transaction{Date: date("2025-09-06"), Amount: 99.90, Category: "Кафе"}},
			},
		},
		{
			name: "порядок колонок другой, без описания, пустые строки пропускаются",
			in:   "Category,Amount,Date\n\nfood,10,2025-01-31\n,,\n",
			wantRows: []Row{{Line: 3, Tx: domain.Transaction{
				Date: date("2025-01-31"), Amount: 10, Category: "food"}}},
		},
		{
			name: "ошибки по строкам не прерывают разбор",
			in: "date,amount,category\n" +
				"2025-13-01,10,food\n" + // нет 13-го месяца
				"2025-09-01,abc,food\n" +
				"2025-09-01,,food\n" +
				",10,food\n" +
				"2025-09-02,\"1,500.00\",food\n" + // сумма в кавычках с разделителем тысяч
				"2025-09-03,20,taxi\n",
			wantRows: []Row{
				{Line: 6, Tx: domain.Transaction{Date: date("2025-09-02"), Amount: 1500, Category: "food"}},
				{Line: 7, Tx: domain.Transaction{Date: date("2025-09-03"), Amount: 20, Category: "taxi"}},
			},
			wantErrs: []RowError{
				{Line: 2, Err: `дата "2025-13-01" не распознана: ожидается ГГГГ-ММ-ДД или ДД.ММ.ГГГГ`},
				{Line: 3, Err: `сумма "abc" не является числом`},
				{Line: 4, Err: "не заполнена сумма"},
				{Line: 5, Err: "не заполнена дата"},
			},
		},
		{
			name: "сломанные кавычки — ошибка строки",
			in:   "date,amount,category\n2025-09-01,10,\"food\n",
			wantErrs: []RowError{
				{Line: 2, Err: "строка не разбирается как CSV: extraneous or missing \" in quoted-field"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, errs, err := ReadTransactions(strings.NewReader(tt.in))
			if err != nil {
				t.Fatalf("неожиданная ошибка файла: %v", err)
			}
			if len(rows) != len(tt.wantRows) {
				t.Fatalf("строк %d, ожидалось %d: %+v", len(rows), len(tt.wantRows), rows)
			}
			for i := range rows {
				got, want := rows[i], tt.wantRows[i]
				if got.Line != want.Line || !got.Tx.Date.Equal(want.Tx.Date) || got.Tx.Amount != want.Tx.Amount ||
					got.Tx.Category != want.Tx.Category || got.Tx.Description != want.Tx.Description {
					t.Errorf("строка %d:\n  получено %+v\n  ожидалось %+v", i, got, want)
				}
			}
			if len(errs) != len(tt.wantErrs) {
				t.Fatalf("ошибок %d, ожидалось %d: %+v", len(errs), len(tt.wantErrs), errs)
			}
			for i := range errs {
				if errs[i] != tt.wantErrs[i] {
					t.Errorf("ошибка %d: %+v, ожидалась %+v", i, errs[i], tt.wantErrs[i])
				}
			}
		})
	}
}

func TestReadTransactionsFormatErrors(t *testing.T) {
	tests := []struct {
		name, in, wantSubstr string
	}{
		{"пустой файл", "", "файл пустой"},
		{"только BOM и пробелы", "\xEF\xBB\xBF \n", "файл пустой"},
		{"нет обязательных колонок", "date,sum\n2025-09-01,10\n", "нет обязательных колонок amount, category"},
		{"колонка дважды", "date,amount,category,сумма\n", "встречается в заголовке дважды"},
		{"только заголовок", "date,amount,category\n", "нет строк данных"},
		{"слишком много строк", "date,amount,category\n" + strings.Repeat("2025-09-01,1,a\n", MaxRows+1), "больше 10000 строк"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := ReadTransactions(strings.NewReader(tt.in))
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("ожидалась ErrFormat, получено %v", err)
			}
			if !strings.Contains(err.Error(), tt.wantSubstr) {
				t.Errorf("ошибка %q не содержит %q", err, tt.wantSubstr)
			}
		})
	}
}

func TestParseAmount(t *testing.T) {
	tests := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"1500.50", 1500.50, true},
		{"1500,50", 1500.50, true},
		{"1 500,50", 1500.50, true},
		{"1\u00a0500,50", 1500.50, true},
		{"1,500.50", 1500.50, true},
		{"-99,90", 99.90, true},
		{"250₽", 250, true},
		{"abc", 0, false},
		{"NaN", 0, false},
		{"Inf", 0, false},
	}
	for _, tt := range tests {
		got, err := parseAmount(tt.in)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("parseAmount(%q) = %v, %v; ожидалось %v, ok=%v", tt.in, got, err, tt.want, tt.ok)
		}
	}
}

func TestWriteTransactions(t *testing.T) {
	var buf bytes.Buffer
	err := WriteTransactions(&buf, []domain.Transaction{
		{ID: 2, Date: date("2025-09-02"), Amount: 1500.5, Category: "еда", Description: `Ужин, "кафе"`},
		{ID: 1, Date: date("2025-09-01"), Amount: 10, Category: "такси"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "id,date,amount,category,description\n" +
		"2,2025-09-02,1500.50,еда,\"Ужин, \"\"кафе\"\"\"\n" +
		"1,2025-09-01,10.00,такси,\n"
	if buf.String() != want {
		t.Errorf("получено:\n%s\nожидалось:\n%s", buf.String(), want)
	}

	// Выгрузку можно загрузить обратно (колонка id игнорируется).
	rows, errs, err := ReadTransactions(&buf)
	if err != nil || len(errs) != 0 || len(rows) != 2 || rows[0].Tx.Description != `Ужин, "кафе"` {
		t.Errorf("повторный импорт выгрузки: %+v, %+v, %v", rows, errs, err)
	}
}
