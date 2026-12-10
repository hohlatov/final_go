// Package csvio — формат CSV для транзакций Ledger: разбор файла импорта
// (например, выгрузки из банковского приложения) и запись выгрузки.
//
// Пакет — адаптер формата: он переводит строки CSV в доменные транзакции и
// обратно, но не проверяет бизнес-правила (сумма, категория, бюджет) — это
// делает сервис при импорте. Здесь отсекаются только строки, которые нельзя
// прочитать: нет обязательного поля, сумма или дата не разбираются.
//
// Формат импорта:
//
//		date,amount,category,description
//		2025-09-01,1500.50,Еда,Продукты
//
//	  - первая строка — заголовок; порядок колонок любой, регистр не важен;
//	    обязательны date, amount, category, необязательна description;
//	    по-русски: дата (или «дата операции»), сумма (или «сумма операции»),
//	    категория, описание (или «комментарий»);
//	  - разделитель — запятая или точка с запятой (определяется по заголовку);
//	  - дата — ГГГГ-ММ-ДД, ДД.ММ.ГГГГ или ДД.ММ.ГГГГ ЧЧ:ММ[:СС];
//	  - сумма — «1500.50», «1500,50», «1 500,50»; знак минус (так банки
//	    обозначают списание) отбрасывается: файл описывает расходы;
//	  - BOM UTF-8 в начале файла и пустые строки пропускаются.
package csvio

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"ledger/internal/domain"
)

// MaxRows — сколько строк данных можно импортировать из одного файла.
const MaxRows = 10000

// ErrFormat — файл целиком не подходит для импорта (пустой, нет заголовка
// или обязательных колонок, слишком много строк).
var ErrFormat = errors.New("некорректный CSV-файл")

// Row — строка данных, которую удалось разобрать.
type Row struct {
	Line int // номер строки в файле, с единицы (заголовок — строка 1)
	Tx   domain.Transaction
}

// RowError — строка данных, которую разобрать не удалось.
type RowError struct {
	Line int
	Err  string
}

// Колонки и их названия в заголовке (после приведения к нижнему регистру).
const (
	colDate        = "date"
	colAmount      = "amount"
	colCategory    = "category"
	colDescription = "description"
)

var headerAliases = map[string]string{
	"date": colDate, "дата": colDate, "дата операции": colDate, "дата платежа": colDate,
	"amount": colAmount, "сумма": colAmount, "сумма операции": colAmount, "сумма платежа": colAmount,
	"category": colCategory, "категория": colCategory,
	"description": colDescription, "описание": colDescription, "комментарий": colDescription, "назначение": colDescription,
}

var dateLayouts = []string{
	domain.DateLayout,
	"02.01.2006",
	"02.01.2006 15:04",
	"02.01.2006 15:04:05",
	"2006-01-02 15:04:05",
	time.RFC3339,
}

// ReadTransactions читает CSV-файл импорта.
//
// Возвращает разобранные строки и ошибки по строкам (обе — в порядке файла).
// Ошибка, оборачивающая ErrFormat, означает, что файл не подходит целиком.
func ReadTransactions(r io.Reader) ([]Row, []RowError, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, nil, err
	}
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")) // BOM UTF-8 (Excel)
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil, fmt.Errorf("%w: файл пустой", ErrFormat)
	}

	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = detectDelimiter(data)
	cr.FieldsPerRecord = -1 // число полей проверяем сами, с понятной ошибкой
	cr.TrimLeadingSpace = true

	header, err := cr.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: не удалось прочитать заголовок: %v", ErrFormat, err)
	}
	cols, err := mapHeader(header)
	if err != nil {
		return nil, nil, err
	}

	var rows []Row
	var rowErrs []RowError
	for {
		record, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if !errors.As(err, &pe) {
				return nil, nil, err
			}
			rowErrs = append(rowErrs, RowError{Line: pe.StartLine, Err: "строка не разбирается как CSV: " + pe.Err.Error()})
			continue
		}
		line, _ := cr.FieldPos(0) // после успешного Read в записи есть хотя бы одно поле
		if isBlank(record) {
			continue
		}
		if len(rows)+len(rowErrs) >= MaxRows {
			return nil, nil, fmt.Errorf("%w: в файле больше %d строк данных", ErrFormat, MaxRows)
		}
		tx, err := parseRecord(record, cols)
		if err != nil {
			rowErrs = append(rowErrs, RowError{Line: line, Err: err.Error()})
			continue
		}
		rows = append(rows, Row{Line: line, Tx: tx})
	}
	if len(rows)+len(rowErrs) == 0 {
		return nil, nil, fmt.Errorf("%w: в файле нет строк данных, только заголовок", ErrFormat)
	}
	return rows, rowErrs, nil
}

// WriteTransactions пишет выгрузку: заголовок id,date,amount,category,description
// и по строке на транзакцию. Сумма — с двумя знаками, через точку.
func WriteTransactions(w io.Writer, txs []domain.Transaction) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"id", colDate, colAmount, colCategory, colDescription}); err != nil {
		return err
	}
	for _, tx := range txs {
		if err := cw.Write([]string{
			strconv.Itoa(tx.ID),
			tx.Date.Format(domain.DateLayout),
			strconv.FormatFloat(tx.Amount, 'f', 2, 64),
			tx.Category,
			tx.Description,
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// detectDelimiter выбирает ; или , по первой строке: российские банки и Excel
// с русской локалью пишут CSV через точку с запятой.
func detectDelimiter(data []byte) rune {
	first, _, _ := bytes.Cut(data, []byte("\n"))
	if bytes.Count(first, []byte(";")) > bytes.Count(first, []byte(",")) {
		return ';'
	}
	return ','
}

// mapHeader возвращает индекс каждой известной колонки.
func mapHeader(header []string) (map[string]int, error) {
	cols := make(map[string]int, 4)
	for i, h := range header {
		name := strings.ToLower(strings.Join(strings.Fields(h), " "))
		col, ok := headerAliases[name]
		if !ok {
			continue // лишние колонки банковской выгрузки игнорируются
		}
		if _, dup := cols[col]; dup {
			return nil, fmt.Errorf("%w: колонка %q встречается в заголовке дважды", ErrFormat, col)
		}
		cols[col] = i
	}
	var missing []string
	for _, c := range []string{colDate, colAmount, colCategory} {
		if _, ok := cols[c]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: в заголовке нет обязательных колонок %s (ожидается date,amount,category[,description] или дата;сумма;категория[;описание]), получено %q",
			ErrFormat, strings.Join(missing, ", "), strings.Join(header, string(',')))
	}
	return cols, nil
}

func parseRecord(record []string, cols map[string]int) (domain.Transaction, error) {
	field := func(col string) string {
		i, ok := cols[col]
		if !ok || i >= len(record) {
			return ""
		}
		return strings.TrimSpace(record[i])
	}

	var tx domain.Transaction
	rawDate := field(colDate)
	if rawDate == "" {
		return tx, errors.New("не заполнена дата")
	}
	d, err := parseDate(rawDate)
	if err != nil {
		return tx, err
	}
	rawAmount := field(colAmount)
	if rawAmount == "" {
		return tx, errors.New("не заполнена сумма")
	}
	amount, err := parseAmount(rawAmount)
	if err != nil {
		return tx, err
	}
	tx.Date = d
	tx.Amount = amount
	tx.Category = field(colCategory) // пустую категорию отклонит валидация домена
	tx.Description = field(colDescription)
	return tx, nil
}

func parseDate(v string) (time.Time, error) {
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, v); err == nil {
			y, m, d := t.Date()
			return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, fmt.Errorf("дата %q не распознана: ожидается ГГГГ-ММ-ДД или ДД.ММ.ГГГГ", v)
}

// parseAmount понимает «1500.50», «1500,50», «1 500,50», «-1500,50», «1,500.50».
func parseAmount(v string) (float64, error) {
	s := strings.Map(func(r rune) rune {
		switch r {
		case ' ', ' ', ' ', '\'': // пробелы-разделители тысяч
			return -1
		}
		return r
	}, v)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "₽"), "руб.")
	switch {
	case strings.Contains(s, ",") && strings.Contains(s, "."):
		s = strings.ReplaceAll(s, ",", "") // 1,500.50 — запятая разделяет тысячи
	case strings.Contains(s, ","):
		s = strings.Replace(s, ",", ".", 1) // 1500,50 — десятичная запятая
	}
	amount, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, fmt.Errorf("сумма %q не является числом", v)
	}
	return math.Abs(amount), nil
}

func isBlank(record []string) bool {
	for _, f := range record {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}
