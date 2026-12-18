package alpaca

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestCheckSharedCash(t *testing.T) {
	valid := map[string]string{
		"/v2/account":   `{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"10.000001","buying_power":"10.000001","non_marginable_buying_power":"10.000001","effective_buying_power":"10.000001","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`,
		"/v2/positions": `[{"symbol":"QQQ","qty":"1","side":"long"}]`,
		"/v2/orders":    `[]`,
	}
	for name, change := range map[string]func(map[string]string){
		"exact cash boundary": func(m map[string]string) {},
		"cash below floor": func(m map[string]string) {
			m["/v2/account"] = `{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"10.0000009","buying_power":"10.000001","non_marginable_buying_power":"10.000001","effective_buying_power":"10.000001","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`
		},
		"wrong currency": func(m map[string]string) {
			m["/v2/account"] = `{"id":"account-1","status":"ACTIVE","currency":"CAD","cash":"10.000001","buying_power":"10.000001","non_marginable_buying_power":"10.000001","effective_buying_power":"10.000001","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`
		},
		"lower reported capacity": func(m map[string]string) {
			m["/v2/account"] = `{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"10.000001","buying_power":"10.000001","non_marginable_buying_power":"10.000000","effective_buying_power":"10.000001","multiplier":"2","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`
		},
		"candidate already held": func(m map[string]string) { m["/v2/positions"] = `[{"symbol":"SPY","qty":"1","side":"long"}]` },
		"short position":         func(m map[string]string) { m["/v2/positions"] = `[{"symbol":"QQQ","qty":"1","side":"short"}]` },
		"extra position": func(m map[string]string) {
			m["/v2/positions"] = `[{"symbol":"QQQ","qty":"1","side":"long"},{"symbol":"IWM","qty":"1","side":"long"}]`
		},
		"wrong quantity":      func(m map[string]string) { m["/v2/positions"] = `[{"symbol":"QQQ","qty":"2","side":"long"}]` },
		"open order":          func(m map[string]string) { m["/v2/orders"] = `[{}]` },
		"malformed positions": func(m map[string]string) { m["/v2/positions"] = `null` },
	} {
		t.Run(name, func(t *testing.T) {
			replies := make(map[string]string, len(valid))
			for path, body := range valid {
				replies[path] = body
			}
			change(replies)
			p, _ := paperFixture(t, func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				if path == "/v2/orders" && r.URL.RawQuery != "status=open&limit=500" {
					t.Error("wrong order filter", r.URL.RawQuery)
				}
				body, ok := replies[path]
				if !ok {
					t.Error("unexpected request", path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(body))
			})
			err := p.CheckSharedCash(context.Background(), "SPY", 10_000_001, 10_000_001, map[string]string{"QQQ": "1.0"})
			if name == "exact cash boundary" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "test-only") {
				t.Fatal(err)
			}
		})
	}
}

func TestCheckSharedCashRefusesBadAccount(t *testing.T) {
	for _, body := range []string{
		`{"id":"other","status":"ACTIVE","currency":"USD","cash":"1","buying_power":"1","non_marginable_buying_power":"1","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`,
		`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"1","buying_power":"1","non_marginable_buying_power":"1","multiplier":"1","trading_blocked":true,"account_blocked":false,"trade_suspended_by_user":false}`,
		`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"NaN","buying_power":"1","non_marginable_buying_power":"1","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`,
		`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"1.0000001","buying_power":"1","non_marginable_buying_power":"1","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`,
		`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"1","buying_power":"1","non_marginable_buying_power":"1","multiplier":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":true}`,
		`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"1","buying_power":"1","non_marginable_buying_power":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`,
	} {
		p, _ := paperFixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v2/account":
				_, _ = w.Write([]byte(body))
			default:
				t.Error("account rejection continued", r.URL.Path)
			}
		})
		if p.CheckSharedCash(context.Background(), "SPY", 1_000_000, 1_000_000, map[string]string{}) == nil {
			t.Fatal(body)
		}
	}
}

func TestInspectSharedCashFencesConcurrentCheck(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	p, _ := paperFixture(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		_, _ = w.Write([]byte(`{"id":"account-1","status":"ACTIVE","currency":"USD","cash":"1","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`))
	})
	done := make(chan error, 1)
	go func() { done <- p.InspectSharedCash(context.Background(), "SPY", 1, 1, map[string]string{}) }()
	<-started
	if err := p.InspectSharedCash(context.Background(), "SPY", 1, 1, map[string]string{}); !errors.Is(err, ErrBackpressure) {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("account response should not reach position request")
	}
}
