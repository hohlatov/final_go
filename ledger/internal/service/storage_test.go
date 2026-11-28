package service

// Тесты правил хранения (ДЗ 7). Как и остальные тесты пакета, выполняются
// против хранилища в памяти, а при заданной TEST_DATABASE_URL — против PostgreSQL.
// Тесты с префиксом TestPostgres работают только с PostgreSQL.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"ledger/internal/domain"
)

func TestCategoryNormalization(t *testing.T) {
	ts := setup(t)

	ts.mustSetBudget(t, domain.Budget{Category: "  Еда ", Limit: 100})
	ts.mustSetBudget(t, domain.Budget{Category: "ЕДА", Limit: 200}) // тот же бюджет, UPSERT

	bs := ts.listBudgets(t)
	if len(bs) != 1 || bs[0] != (domain.Budget{Category: "еда", Limit: 200}) {
		t.Fatalf("ожидался один бюджет {еда 200}, получено %+v", bs)
	}

	tx, err := ts.svc.AddTransaction(ts.ctx, domain.Transaction{Amount: 50, Category: " Еда", Date: someDate})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Category != "еда" {
		t.Errorf("категория транзакции %q, ожидалась «еда»", tx.Category)
	}
	if got := ts.spent(t, "ЕДА"); got != 50 {
		t.Errorf("потрачено %v, ожидалось 50", got)
	}
}

func TestListOrder(t *testing.T) {
	ts := setup(t)

	for _, tx := range []domain.Transaction{
		{Amount: 1, Category: "a", Date: date("2025-09-10")},
		{Amount: 2, Category: "a", Date: date("2025-09-12")},
		{Amount: 3, Category: "a", Date: date("2025-09-10")},
		{Amount: 4, Category: "a", Date: date("2025-09-11")},
	} {
		if err := ts.add(tx); err != nil {
			t.Fatal(err)
		}
	}
	// ORDER BY date DESC, id DESC.
	var got []float64
	for _, tx := range ts.listTx(t) {
		got = append(got, tx.Amount)
	}
	if want := []float64{2, 4, 3, 1}; !equalFloats(got, want) {
		t.Errorf("порядок сумм %v, ожидался %v", got, want)
	}

	ts.mustSetBudget(t, domain.Budget{Category: "транспорт", Limit: 1})
	ts.mustSetBudget(t, domain.Budget{Category: "еда", Limit: 1})
	ts.mustSetBudget(t, domain.Budget{Category: "жильё", Limit: 1})
	var cats []string
	for _, b := range ts.listBudgets(t) {
		cats = append(cats, b.Category)
	}
	if got := strings.Join(cats, ","); got != "еда,жильё,транспорт" {
		t.Errorf("порядок бюджетов %s", got)
	}
}

func TestDateStoredWithoutTime(t *testing.T) {
	ts := setup(t)
	evening := time.Date(2025, 9, 10, 23, 30, 0, 0, time.FixedZone("MSK", 3*3600))

	tx, err := ts.svc.AddTransaction(ts.ctx, domain.Transaction{Amount: 1, Category: "еда", Date: evening})
	if err != nil {
		t.Fatal(err)
	}
	want := date("2025-09-10")
	if !tx.Date.Equal(want) {
		t.Errorf("CreateTransaction: дата %v, ожидалась %v", tx.Date, want)
	}
	if got := ts.listTx(t)[0].Date; !got.Equal(want) {
		t.Errorf("ListTransactions: дата %v, ожидалась %v", got, want)
	}
}

func TestDescriptionRoundTrip(t *testing.T) {
	ts := setup(t)
	_ = ts.add(domain.Transaction{Amount: 1, Category: "еда", Description: "", Date: someDate})
	_ = ts.add(domain.Transaction{Amount: 2, Category: "еда", Description: "ланч «у дома»", Date: someDate})

	list := ts.listTx(t)
	if list[0].Description != "ланч «у дома»" || list[1].Description != "" {
		t.Errorf("описания %q и %q", list[0].Description, list[1].Description)
	}
}

func TestMoneyLimits(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    domain.Validatable
		want error // nil — валидно
	}{
		{"max_amount", domain.Transaction{Amount: domain.MaxMoney, Category: "еда", Date: someDate}, nil},
		{"too_large_amount", domain.Transaction{Amount: 1e12, Category: "еда", Date: someDate}, domain.ErrTooLarge},
		{"too_precise_amount", domain.Transaction{Amount: 0.001, Category: "еда", Date: someDate}, domain.ErrTooPrecise},
		{"float_noise_is_ok", domain.Transaction{Amount: 0.1 + 0.2, Category: "еда", Date: someDate}, nil},
		{"too_precise_limit", domain.Budget{Category: "еда", Limit: 10.555}, domain.ErrTooPrecise},
		{"too_large_limit", domain.Budget{Category: "еда", Limit: 5e12}, domain.ErrTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := c.v.Validate()
			if c.want == nil && err != nil {
				t.Fatalf("ожидался nil, получено %v", err)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("ожидалась %v, получено %v", c.want, err)
			}
		})
	}
}

// Крайние значения NUMERIC(14,2) проходят через хранилище без потерь.
func TestMoneyRoundTrip(t *testing.T) {
	ts := setup(t)

	for _, amount := range []float64{0.01, 0.1, 1250.5, domain.MaxMoney} {
		tx, err := ts.svc.AddTransaction(ts.ctx, domain.Transaction{Amount: amount, Category: "x", Date: someDate})
		if err != nil {
			t.Fatalf("сумма %v: %v", amount, err)
		}
		if tx.Amount != amount {
			t.Errorf("сумма %v сохранилась как %v", amount, tx.Amount)
		}
	}
	got := ts.listTx(t)
	if got[0].Amount != domain.MaxMoney || got[3].Amount != 0.01 {
		t.Errorf("суммы из хранилища: %+v", got)
	}
}

func equalFloats(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
