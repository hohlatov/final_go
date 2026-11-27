package ledger

// Тесты правил хранения (ДЗ 7). Как и остальные тесты пакета, выполняются
// против хранилища в памяти, а при заданной TEST_DATABASE_URL — против PostgreSQL.
// Тесты с префиксом TestPostgres работают только с PostgreSQL.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func date(s string) time.Time {
	d, err := time.Parse(dateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestCategoryNormalization(t *testing.T) {
	isolate(t)

	mustSetBudget(t, Budget{Category: "  Еда ", Limit: 100})
	mustSetBudget(t, Budget{Category: "ЕДА", Limit: 200}) // тот же бюджет, UPSERT

	bs := listBudgets(t)
	if len(bs) != 1 || bs[0] != (Budget{Category: "еда", Limit: 200}) {
		t.Fatalf("ожидался один бюджет {еда 200}, получено %+v", bs)
	}

	tx, err := CreateTransaction(Transaction{Amount: 50, Category: " Еда", Date: someDate})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Category != "еда" {
		t.Errorf("категория транзакции %q, ожидалась «еда»", tx.Category)
	}
	if got := spent(t, "ЕДА"); got != 50 {
		t.Errorf("потрачено %v, ожидалось 50", got)
	}
}

func TestListOrder(t *testing.T) {
	isolate(t)

	for _, tx := range []Transaction{
		{Amount: 1, Category: "a", Date: date("2025-09-10")},
		{Amount: 2, Category: "a", Date: date("2025-09-12")},
		{Amount: 3, Category: "a", Date: date("2025-09-10")},
		{Amount: 4, Category: "a", Date: date("2025-09-11")},
	} {
		if err := AddTransaction(tx); err != nil {
			t.Fatal(err)
		}
	}
	// ORDER BY date DESC, id DESC.
	var got []float64
	for _, tx := range listTx(t) {
		got = append(got, tx.Amount)
	}
	if want := []float64{2, 4, 3, 1}; !equalFloats(got, want) {
		t.Errorf("порядок сумм %v, ожидался %v", got, want)
	}

	mustSetBudget(t, Budget{Category: "транспорт", Limit: 1})
	mustSetBudget(t, Budget{Category: "еда", Limit: 1})
	mustSetBudget(t, Budget{Category: "жильё", Limit: 1})
	var cats []string
	for _, b := range listBudgets(t) {
		cats = append(cats, b.Category)
	}
	if got := strings.Join(cats, ","); got != "еда,жильё,транспорт" {
		t.Errorf("порядок бюджетов %s", got)
	}
}

func TestDateStoredWithoutTime(t *testing.T) {
	isolate(t)
	evening := time.Date(2025, 9, 10, 23, 30, 0, 0, time.FixedZone("MSK", 3*3600))

	tx, err := CreateTransaction(Transaction{Amount: 1, Category: "еда", Date: evening})
	if err != nil {
		t.Fatal(err)
	}
	want := date("2025-09-10")
	if !tx.Date.Equal(want) {
		t.Errorf("CreateTransaction: дата %v, ожидалась %v", tx.Date, want)
	}
	if got := listTx(t)[0].Date; !got.Equal(want) {
		t.Errorf("ListTransactions: дата %v, ожидалась %v", got, want)
	}
}

func TestDescriptionRoundTrip(t *testing.T) {
	isolate(t)
	_ = AddTransaction(Transaction{Amount: 1, Category: "еда", Description: "", Date: someDate})
	_ = AddTransaction(Transaction{Amount: 2, Category: "еда", Description: "ланч «у дома»", Date: someDate})

	list := listTx(t)
	if list[0].Description != "ланч «у дома»" || list[1].Description != "" {
		t.Errorf("описания %q и %q", list[0].Description, list[1].Description)
	}
}

func TestMoneyLimits(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    Validatable
		want error // nil — валидно
	}{
		{"max_amount", Transaction{Amount: MaxMoney, Category: "еда", Date: someDate}, nil},
		{"too_large_amount", Transaction{Amount: 1e12, Category: "еда", Date: someDate}, ErrTooLarge},
		{"too_precise_amount", Transaction{Amount: 0.001, Category: "еда", Date: someDate}, ErrTooPrecise},
		{"float_noise_is_ok", Transaction{Amount: 0.1 + 0.2, Category: "еда", Date: someDate}, nil},
		{"too_precise_limit", Budget{Category: "еда", Limit: 10.555}, ErrTooPrecise},
		{"too_large_limit", Budget{Category: "еда", Limit: 5e12}, ErrTooLarge},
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
	isolate(t)

	for _, amount := range []float64{0.01, 0.1, 1250.5, MaxMoney} {
		tx, err := CreateTransaction(Transaction{Amount: amount, Category: "x", Date: someDate})
		if err != nil {
			t.Fatalf("сумма %v: %v", amount, err)
		}
		if tx.Amount != amount {
			t.Errorf("сумма %v сохранилась как %v", amount, tx.Amount)
		}
	}
	got := listTx(t)
	if got[0].Amount != MaxMoney || got[3].Amount != 0.01 {
		t.Errorf("суммы из хранилища: %+v", got)
	}
}

// --- только PostgreSQL ---

// Данные переживают «перезапуск»: новое подключение к той же базе видит их.
func TestPostgresPersistence(t *testing.T) {
	pg := requirePostgres(t)
	isolate(t)

	mustSetBudget(t, Budget{Category: "еда", Limit: 5000})
	saved, err := CreateTransaction(Transaction{Amount: 450, Category: "еда", Description: "ланч", Date: date("2025-09-10")})
	if err != nil {
		t.Fatal(err)
	}

	// Отдельный store поверх того же пула — как новый процесс поверх той же БД.
	fresh := newPostgresStore(pg.db)
	ctx := context.Background()
	txs, err := fresh.listTransactions(ctx)
	if err != nil || len(txs) != 1 || txs[0] != saved {
		t.Fatalf("после переподключения: %+v, %v; ожидалось [%+v]", txs, err, saved)
	}
	b, ok, err := fresh.getBudget(ctx, "еда")
	if err != nil || !ok || b.Limit != 5000 {
		t.Fatalf("бюджет после переподключения: %+v %v %v", b, ok, err)
	}
}

// Таблица защищает себя сама: CHECK-ограничения из миграций работают.
func TestPostgresConstraints(t *testing.T) {
	pg := requirePostgres(t)
	isolate(t)
	ctx := context.Background()

	if _, err := pg.db.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 0)`); err == nil {
		t.Error("CHECK (limit_amount > 0) не сработал")
	}
	if _, err := pg.db.ExecContext(ctx, `INSERT INTO expenses (amount, category, date) VALUES (0, 'еда', '2025-01-01')`); err == nil {
		t.Error("CHECK (amount <> 0) не сработал")
	}
	_, _ = pg.db.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 1)`)
	if _, err := pg.db.ExecContext(ctx, `INSERT INTO budgets (category, limit_amount) VALUES ('еда', 2)`); err == nil {
		t.Error("UNIQUE(category) не сработал")
	}
}

// FOR UPDATE в createTransaction не даёт параллельным запросам вместе превысить лимит.
func TestPostgresConcurrentBudget(t *testing.T) {
	requirePostgres(t)
	isolate(t)
	mustSetBudget(t, Budget{Category: "еда", Limit: 1000})

	var wg sync.WaitGroup
	var mu sync.Mutex
	errs := map[string]int{}
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := AddTransaction(Transaction{Amount: 50, Category: "еда", Date: someDate})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				errs["ok"]++
			case errors.Is(err, ErrBudgetExceeded):
				errs["exceeded"]++
			default:
				errs[err.Error()]++
			}
		}()
	}
	wg.Wait()

	if errs["ok"] != 20 || errs["exceeded"] != 30 || len(errs) != 2 {
		t.Errorf("результаты %v, ожидалось ok=20 exceeded=30", errs)
	}
	if got := spent(t, "еда"); got != 1000 {
		t.Errorf("потрачено %v, ожидалось ровно 1000", got)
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
