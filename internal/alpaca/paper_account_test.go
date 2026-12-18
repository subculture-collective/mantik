package alpaca

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func paperAccountFixture(t *testing.T, replies map[string]string) *PaperAccountReader {
	t.Helper()
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("account view sent %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("wrong credential mode")
		}
		body, ok := replies[r.URL.Path]
		if !ok {
			http.Error(w, "private provider text", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(body))
	})))
	t.Cleanup(s.Close)
	r, err := NewPaperAccountReader(PaperCredentials{OAuthToken: "test-only"}, "account-1")
	if err != nil {
		t.Fatal(err)
	}
	if r.origin != "https://paper-api.alpaca.markets" {
		t.Fatal("account view must use the paper endpoint", r.origin)
	}
	r.origin = s.URL
	return r
}

func paperAccountReplies() map[string]string {
	return map[string]string{
		"/v2/account":   `{"id":"account-1","status":"ACTIVE","equity":"100.50","last_equity":"99","cash":"75.25","buying_power":"301","non_marginable_buying_power":"75.25","effective_buying_power":"75.25"}`,
		"/v2/clock":     `{"is_open":true,"next_open":"2026-01-06T09:30:00-05:00","next_close":"2026-01-05T16:00:00-05:00"}`,
		"/v2/positions": `[{"symbol":"TEST","qty":"0.5","current_price":null,"market_value":"25.25","unrealized_pl":"-0.1"}]`,
		"/v2/orders":    `[{"symbol":"TEST","side":"buy","qty":"0.5","filled_qty":"0","filled_avg_price":null,"status":"new","submitted_at":"2026-01-05T15:00:00Z"}]`,
	}
}

func TestPaperAccountReader(t *testing.T) {
	s, err := paperAccountFixture(t, paperAccountReplies()).PaperAccount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Equity != "100.50" || s.Cash != "75.25" || s.NonMarginableBuyingPower != "75.25" || s.EffectiveBuyingPower == nil || *s.EffectiveBuyingPower != "75.25" || !s.MarketOpen || s.Blocked || s.ReadAt.IsZero() ||
		len(s.Positions) != 1 || s.Positions[0].CurrentPrice != "" || s.Positions[0].Qty != "0.5" ||
		len(s.Orders) != 1 || s.Orders[0].Status != "new" || s.Orders[0].FilledAvgPrice != "" {
		t.Fatalf("%+v", s)
	}
}

func TestPaperAccountReaderRefusals(t *testing.T) {
	for name, change := range map[string]func(map[string]string){
		"other account":  func(m map[string]string) { m["/v2/account"] = `{"id":"account-2","status":"ACTIVE"}` },
		"failed read":    func(m map[string]string) { delete(m, "/v2/positions") },
		"malformed":      func(m map[string]string) { m["/v2/orders"] = "not-json" },
		"terminal codes": func(m map[string]string) { m["/v2/positions"] = `[{"symbol":"\u001b[2J"}]` },
	} {
		t.Run(name, func(t *testing.T) {
			m := paperAccountReplies()
			change(m)
			if _, err := paperAccountFixture(t, m).PaperAccount(context.Background()); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
		})
	}
	for _, c := range []PaperCredentials{{}, {Key: "k", Secret: "s", OAuthToken: "t"}} {
		if _, err := NewPaperAccountReader(c, "account-1"); err == nil {
			t.Fatal("ambiguous credentials accepted")
		}
	}
	if _, err := NewPaperAccountReader(PaperCredentials{OAuthToken: "t"}, ""); err == nil {
		t.Fatal("missing account ID accepted")
	}
}

func TestPaperAccountEquity(t *testing.T) {
	equity, raw, err := paperAccountFixture(t, paperAccountReplies()).AccountEquity(context.Background())
	if err != nil || equity != "100.50" || string(raw) != paperAccountReplies()["/v2/account"] {
		t.Fatal(equity, string(raw), err)
	}
	for name, body := range map[string]string{
		"other account": `{"id":"account-2","status":"ACTIVE","equity":"1"}`,
		"inactive":      `{"id":"account-1","status":"ACCOUNT_CLOSED","equity":"1"}`,
		"blocked":       `{"id":"account-1","status":"ACTIVE","trading_blocked":true,"equity":"1"}`,
		"no equity":     `{"id":"account-1","status":"ACTIVE","buying_power":"400"}`,
		"bad equity":    `{"id":"account-1","status":"ACTIVE","equity":"1e9"}`,
	} {
		t.Run(name, func(t *testing.T) {
			m := paperAccountReplies()
			m["/v2/account"] = body
			if _, raw, err := paperAccountFixture(t, m).AccountEquity(context.Background()); err == nil || raw != nil {
				t.Fatal("refused account read accepted")
			}
		})
	}
}
