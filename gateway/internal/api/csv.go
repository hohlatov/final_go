package api

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/status"

	ledgerv1 "gateway/ledger/v1"
)

// MaxCSVBytes — максимальный размер CSV-файла импорта.
const MaxCSVBytes = 2 << 20 // 2 МБ

const contentTypeCSV = "text/csv; charset=utf-8"

// exportTransactionsCSV — GET /api/transactions/export.csv?from=&to= → LedgerService.ExportTransactionsCSV.
// Без параметров — все транзакции. Ответ — файл CSV (id,date,amount,category,description).
func (h *Handler) exportTransactionsCSV(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseOptionalPeriod(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	file, err := h.ledger.ExportTransactionsCSV(r.Context(), &ledgerv1.ExportTransactionsRequest{From: from, To: to})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	name := "transactions"
	if from != "" || to != "" {
		name += "_" + orAll(from) + "_" + orAll(to)
	}
	w.Header().Set("X-Rows", strconv.Itoa(int(file.GetRows())))
	writeCSV(w, name+".csv", file.GetContent())
}

// exportReportCSV — GET /api/reports/summary/export.csv?from=&to= — тот же отчёт,
// что GET /api/reports/summary, в CSV: строка на категорию и итоговая строка.
func (h *Handler) exportReportCSV(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseReportPeriod(r.URL.Query(), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	report, err := h.ledger.GetReportSummary(r.Context(), &ledgerv1.ReportSummaryRequest{
		From: from.Format(dateLayout), To: to.Format(dateLayout),
	})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	setCacheHeader(w, report)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	money := func(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) }
	_ = cw.Write([]string{"category", "total", "count", "limit", "budget_used_percent"})
	var count int64
	for _, c := range report.GetCategories() {
		limit, pct := "", ""
		if c.GetLimit() > 0 {
			limit, pct = money(c.GetLimit()), money(c.GetBudgetUsedPercent())
		}
		_ = cw.Write([]string{c.GetCategory(), money(c.GetTotal()), strconv.FormatInt(c.GetCount(), 10), limit, pct})
		count += c.GetCount()
	}
	totalLimit, totalPct := "", ""
	if report.GetBudgetLimit() > 0 {
		totalLimit, totalPct = money(report.GetBudgetLimit()), money(report.GetBudgetUsedPercent())
	}
	_ = cw.Write([]string{"TOTAL", money(report.GetTotal()), strconv.FormatInt(count, 10), totalLimit, totalPct})
	cw.Flush()
	writeCSV(w, fmt.Sprintf("report_%s_%s.csv", report.GetFrom(), report.GetTo()), buf.Bytes())
}

// importTransactionsCSV — POST /api/transactions/import?workers=N → LedgerService.ImportTransactionsCSV.
//
// Файл передаётся телом запроса (Content-Type: text/csv) или формой
// multipart/form-data в поле file (curl -F file=@bank.csv). Разбор и
// проверка строк — в Ledger; ответ 200 со сводкой
// {total, accepted, rejected, errors:[{line, index, error}]}. Файл, который
// нельзя импортировать целиком (пустой, без нужных колонок), — 400.
func (h *Handler) importTransactionsCSV(w http.ResponseWriter, r *http.Request) {
	workers, err := parseWorkers(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	content, reqErr := readCSVUpload(w, r)
	if reqErr != nil {
		writeError(w, reqErr.status, reqErr.msg)
		return
	}

	resp, err := h.ledger.ImportTransactionsCSV(r.Context(), &ledgerv1.ImportTransactionsCSVRequest{
		Content: content, Workers: int32(workers),
	})
	if err != nil {
		if isTimeout(r, status.Convert(err)) {
			log.Printf("импорт CSV прерван: %v", err)
			writeError(w, StatusTimeout, timeoutMessage(r)+
				"; импорт прерван, уже принятые транзакции сохранены (проверьте GET /api/transactions)")
			return
		}
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, NewBulkImportResponse(resp))
}

// readCSVUpload читает CSV из тела запроса или из поля file формы multipart.
func readCSVUpload(w http.ResponseWriter, r *http.Request) ([]byte, *requestError) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxCSVBytes+64<<10) // запас на заголовки multipart
	tooLarge := &requestError{status: http.StatusRequestEntityTooLarge, msg: fmt.Sprintf("файл больше %d байт", MaxCSVBytes)}

	var src io.Reader = r.Body
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		if err := r.ParseMultipartForm(MaxCSVBytes); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return nil, tooLarge
			}
			return nil, badRequest("не удалось прочитать форму multipart: %v", err)
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			return nil, badRequest("в форме нет файла в поле \"file\" (curl -F file=@transactions.csv)")
		}
		defer f.Close()
		src = f
	}

	data, err := io.ReadAll(io.LimitReader(src, MaxCSVBytes+1))
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr), len(data) > MaxCSVBytes:
		return nil, tooLarge
	case err != nil:
		return nil, badRequest("не удалось прочитать тело запроса: %v", err)
	case len(bytes.TrimSpace(data)) == 0:
		return nil, badRequest("файл пустой: передайте CSV телом запроса (Content-Type: text/csv) или формой в поле file")
	}
	return data, nil
}

// parseOptionalPeriod читает необязательные from и to (ГГГГ-ММ-ДД) для выгрузки.
func parseOptionalPeriod(r *http.Request) (from, to string, err error) {
	q := r.URL.Query()
	for _, p := range []struct {
		name string
		dst  *string
	}{{"from", &from}, {"to", &to}} {
		v := strings.TrimSpace(q.Get(p.name))
		if v == "" {
			continue
		}
		if _, err := time.Parse(dateLayout, v); err != nil {
			return "", "", fmt.Errorf("параметр %q: ожидается дата в формате ГГГГ-ММ-ДД, получено %q", p.name, v)
		}
		*p.dst = v
	}
	return from, to, nil
}

func orAll(d string) string {
	if d == "" {
		return "all"
	}
	return d
}

// writeCSV отдаёт файл CSV: Content-Disposition attachment, чтобы браузер его сохранил.
func writeCSV(w http.ResponseWriter, filename string, content []byte) {
	w.Header().Set("Content-Type", contentTypeCSV)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}
