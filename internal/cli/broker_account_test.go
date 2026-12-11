package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

const brokerAccountReply = `{"account_id":"account-1","status":"ACTIVE","equity":"100234.5","last_equity":"100300","cash":"99000","buying_power":"396000","market_open":true,"next_close":"2026-01-05T21:00:00Z","positions":[{"symbol":"TEST","qty":"0.5","market_value":"1234.5","unrealized_pl":"-2"}],"orders":[{"symbol":"TEST","side":"buy","qty":"0.5","filled_qty":"0.5","filled_avg_price":"2469","status":"filled","submitted_at":"2026-01-05T15:00:00Z"}]}`

func brokerAccountServer(t *testing.T, status int, body string) string {
	t.Helper()
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/broker-account":
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case "/v1/status":
			_, _ = w.Write([]byte(`{"mode":"paper_fixture","state":{"case":{"id":"demo-case-v1","status":"waiting"}},"events":[]}`))
		case "/v1/operations":
			_, _ = w.Write([]byte(`{"readiness":{"capabilities":{"daily_bars":{"ready":true,"status":"ready"},"social_bluesky_intake":{"status":"degraded","code":"connector_unavailable"}}}}`))
		case "/v1/fixture-capital":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"fixture_capital_unbound","error":"fixture capital is unbound"}`))
		case "/v1/paper-accounts":
			_, _ = w.Write([]byte(`{"schema":"mantik-paper-account-catalog-v1","receiver_id":"receiver-00000000000000000000000000000000","accounts":[]}`))
		default:
			http.NotFound(w, r)
		}
	})))
	t.Cleanup(s.Close)
	return s.URL
}

func TestTUIShowsBrokerAccount(t *testing.T) {
	base := brokerAccountServer(t, 200, brokerAccountReply)
	for tab, want := range map[string][]string{
		"overview":  {"ALPACA PAPER ACCOUNT", "$100,234.50  (-$65.50 since the last close)", "$396,000.00", "open until", "TEST", "-$2.00", "buy 0.5 TEST filled at $2,469.00", "Daily stock bars  current", "Bluesky posts     degraded (connector unavailable)", "SEC filings       off"},
		"portfolio": {"ALPACA PAPER ACCOUNT", "$100,234.50", "No capped paper book configured"},
	} {
		lines, err := fetchTUITab(context.Background(), base, 10, 100, "", tab)
		if err != nil {
			t.Fatal(tab, err)
		}
		text := strings.Join(lines, "\n")
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s lacks %q:\n%s", tab, w, text)
			}
		}
		for _, demo := range []string{"demo-case", "paper_fixture", "SYNTHETIC"} {
			if strings.Contains(text, demo) {
				t.Errorf("%s shows the demo beside a real account:\n%s", tab, text)
			}
		}
	}
	side, err := fetchSidebar(context.Background(), base)
	if err != nil || !strings.Contains(strings.Join(side, "\n"), "EQUITY   $100,234.50") {
		t.Fatal(side, err)
	}
}

func TestTUIBrokerAccountUnavailableOrAbsent(t *testing.T) {
	lines, err := fetchTUITab(context.Background(), brokerAccountServer(t, 502, `{"error":"paper account could not be reached"}`), 10, 100, "", "overview")
	if text := strings.Join(lines, "\n"); err != nil || !strings.Contains(text, "UNAVAILABLE   paper account could not be reached") || !strings.Contains(text, "LIVE DATA") {
		t.Fatal(text, err)
	}
	for _, body := range []string{`{"code":"broker_account_not_configured","error":"no broker account is configured"}`, "404 page not found"} {
		lines, err = fetchTUITab(context.Background(), brokerAccountServer(t, 404, body), 10, 100, "", "overview")
		if text := strings.Join(lines, "\n"); err != nil || !strings.Contains(text, "demo-case-v1") {
			t.Fatal(text, err)
		}
	}
}

func TestServePaperAccountFlagsRequireBoth(t *testing.T) {
	for _, flag := range [][]string{{"--paper-account-id", "account-1"}, {"--paper-account-credentials-file", "/tmp/unused-credentials.json"}} {
		if err := Run(context.Background(), append([]string{"serve"}, flag...), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "together") {
			t.Fatal(flag, err)
		}
	}
}

func TestUSD(t *testing.T) {
	for in, want := range map[string]string{"": "-", "0": "$0.00", "999.999": "$1,000.00", "-1234567.891": "-$1,234,567.89", "12": "$12.00", "x": "-"} {
		if got := usd(in); got != want {
			t.Errorf("usd(%q) = %q, want %q", in, got, want)
		}
	}
}
