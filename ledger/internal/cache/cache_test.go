package cache

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestConfigFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{"defaults", nil, Config{Addr: "localhost:6379"}, false},
		{"all_set", map[string]string{"REDIS_ADDR": "redis:6380", "REDIS_DB": "2", "REDIS_PASSWORD": "pw"},
			Config{Addr: "redis:6380", DB: 2, Password: "pw"}, false},
		{"bad_db", map[string]string{"REDIS_DB": "two"}, Config{}, true},
		{"negative_db", map[string]string{"REDIS_DB": "-1"}, Config{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, k := range []string{"REDIS_ADDR", "REDIS_DB", "REDIS_PASSWORD"} {
				t.Setenv(k, "")
				os.Unsetenv(k)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			got, err := ConfigFromEnv()
			if (err != nil) != c.wantErr {
				t.Fatalf("ошибка %v, ожидалась: %v", err, c.wantErr)
			}
			if !c.wantErr && got != c.want {
				t.Errorf("получено %+v, ожидалось %+v", got, c.want)
			}
		})
	}
}

func openTest(t *testing.T) (*Cache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	c, err := Open(context.Background(), Config{Addr: mr.Addr()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, mr
}

func TestJSONRoundTrip(t *testing.T) {
	t.Parallel()
	c, mr := openTest(t)
	ctx := context.Background()

	type report struct {
		Total float64  `json:"total"`
		Cats  []string `json:"cats"`
	}

	var got report
	if hit, err := c.GetJSON(ctx, "k", &got); hit || err != nil {
		t.Fatalf("пустой кеш: hit=%v err=%v", hit, err)
	}

	if err := c.SetJSON(ctx, "k", report{Total: 1.5, Cats: []string{"еда"}}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if raw, _ := mr.Get("k"); raw != `{"total":1.5,"cats":["еда"]}` {
		t.Errorf("в Redis хранится %q", raw)
	}
	if ttl, _ := c.TTL(ctx, "k"); ttl != 30*time.Second {
		t.Errorf("TTL = %v", ttl)
	}
	if hit, err := c.GetJSON(ctx, "k", &got); !hit || err != nil || got.Total != 1.5 || got.Cats[0] != "еда" {
		t.Errorf("hit=%v err=%v got=%+v", hit, err, got)
	}

	mr.FastForward(31 * time.Second)
	if hit, _ := c.GetJSON(ctx, "k", &got); hit {
		t.Error("ключ должен истечь после TTL")
	}

	mr.Set("bad", "{")
	if _, err := c.GetJSON(ctx, "bad", &got); err == nil || !strings.Contains(err.Error(), "повреждённое значение") {
		t.Errorf("ожидалась ошибка разбора, получено %v", err)
	}
	if err := c.SetJSON(ctx, "ch", make(chan int), time.Second); err == nil {
		t.Error("ожидалась ошибка сериализации")
	}
}

func TestDel(t *testing.T) {
	t.Parallel()
	c, mr := openTest(t)
	ctx := context.Background()
	for _, k := range []string{"report:summary:a", "report:summary:b", "budgets:all", "other"} {
		mr.Set(k, "1")
	}

	if err := c.DelPrefix(ctx, "report:summary:"); err != nil {
		t.Fatal(err)
	}
	if err := c.DelPrefix(ctx, "nothing:"); err != nil {
		t.Fatal(err)
	}
	if err := c.Del(ctx, "budgets:all"); err != nil {
		t.Fatal(err)
	}
	if keys := mr.Keys(); len(keys) != 1 || keys[0] != "other" {
		t.Errorf("остались ключи %v, ожидался только other", keys)
	}
}

func TestOpenUnreachable(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), Config{Addr: "127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "не отвечает") {
		t.Errorf("ожидалась ошибка подключения, получено %v", err)
	}
}

func TestOpenWrongPassword(t *testing.T) {
	t.Parallel()
	mr := miniredis.RunT(t)
	mr.RequireAuth("right")
	if _, err := Open(context.Background(), Config{Addr: mr.Addr(), Password: "wrong"}); err == nil {
		t.Error("ожидалась ошибка авторизации")
	}
	c, err := Open(context.Background(), Config{Addr: mr.Addr(), Password: "right"})
	if err != nil {
		t.Fatalf("с верным паролем: %v", err)
	}
	_ = c.Close()
}
