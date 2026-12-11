package alpaca

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func marketViewFixture(t *testing.T, h http.HandlerFunc) *MarketView {
	t.Helper()
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("market view sent %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("wrong credential mode")
		}
		h(w, r)
	})))
	t.Cleanup(s.Close)
	v, err := NewMarketView(PaperCredentials{OAuthToken: "test-only"})
	if err != nil {
		t.Fatal(err)
	}
	if v.data != "https://data.alpaca.markets" || v.paper != "https://paper-api.alpaca.markets" {
		t.Fatal("market view must use the data and paper endpoints", v.data, v.paper)
	}
	v.data, v.paper = s.URL, s.URL
	return v
}

func TestMarketViewReads(t *testing.T) {
	var queries []string
	v := marketViewFixture(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.String())
		body := ""
		switch r.URL.Path {
		case "/v2/stocks/snapshots":
			body = `{"TEST":{"latestTrade":{"p":10.5,"t":"2026-01-05T15:00:00Z"},"latestQuote":{"bp":10.4,"ap":10.6},"dailyBar":{"o":10,"h":11,"l":9,"c":10.5,"v":100,"t":"2026-01-05T05:00:00Z"},"prevDailyBar":{"c":10}},"IDLE":{},"bad symbol":{"latestTrade":{"p":1}}}`
		case "/v2/stocks/bars":
			if r.URL.Query().Get("page_token") == "" {
				body = `{"bars":{"TEST":[{"t":"2026-01-02T05:00:00Z","o":9,"h":10,"l":8,"c":9.5,"v":50}]},"next_page_token":"more"}`
			} else {
				body = `{"bars":{"TEST":[{"t":"2026-01-05T05:00:00Z","o":9,"h":10,"l":8,"c":10,"v":60}]},"next_page_token":null}`
			}
		case "/v1beta1/news":
			body = `{"news":[{"id":7,"created_at":"2026-01-05T14:00:00Z","headline":"Plain\u001b[31m  headline‮","summary":"","source":"wire","url":"https://example.test/7","symbols":["TEST","not a symbol"]},{"id":8,"headline":"\u0007"}]}`
		case "/v1/corporate-actions":
			body = `{"corporate_actions":{"cash_dividends":[{"id":"a","ex_date":"2026-01-02","rate":0.25,"payable_date":"2026-01-20"}],"forward_splits":[{"id":"b","ex_date":"2026-01-03","old_rate":1,"new_rate":4}]}}`
		case "/v2/assets/TEST":
			body = `{"symbol":"TEST","name":"Test Company","exchange":"NASDAQ","status":"active","tradable":true}`
		default:
			http.Error(w, "private provider text", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	ctx := t.Context()
	v.now = func() time.Time { return time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC) }
	quotes, err := v.Quotes(ctx, []string{"TEST", "IDLE", "TEST"})
	if err != nil || len(quotes) != 1 || quotes[0].Symbol != "TEST" || quotes[0].Price != 10.5 || quotes[0].PreviousClose != 10 || quotes[0].Volume != 100 {
		t.Fatal(quotes, err)
	}
	// Before the stock trades on the next day, that bar is the last session's.
	v.now = func() time.Time { return time.Date(2026, 1, 6, 13, 0, 0, 0, time.UTC) }
	quotes, err = v.Quotes(ctx, []string{"TEST"})
	if err != nil || len(quotes) != 1 || quotes[0].PreviousClose != 10.5 || quotes[0].High != 0 {
		t.Fatal(quotes, err)
	}
	// Outside regular hours the late feed has every exchange. A trade after
	// 20:00 New York time belongs to the next session.
	if !strings.Contains(queries[0], "feed=iex") || !strings.Contains(queries[1], "feed=delayed_sip") || !quotes[0].Delayed {
		t.Fatal(queries, quotes)
	}
	v.now = func() time.Time { return time.Date(2026, 1, 6, 2, 30, 0, 0, time.UTC) }
	if quotes, err = v.Quotes(ctx, []string{"TEST"}); err != nil || quotes[0].PreviousClose != 10.5 {
		t.Fatal(quotes, err)
	}
	queries = queries[:1]
	days, err := v.Days(ctx, []string{"TEST"}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(days["TEST"]) != 2 || days["TEST"][0].Date != "2026-01-02" || days["TEST"][1].Close != 10 {
		t.Fatal(days, err)
	}
	news, err := v.News(ctx, "TEST", 5)
	if err != nil || len(news) != 1 || news[0].Headline != "Plain[31m headline" || !slices.Equal(news[0].Symbols, []string{"TEST"}) {
		t.Fatalf("%+v %v", news, err)
	}
	events, err := v.Events(ctx, "TEST", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(events) != 2 || events[0].Kind != "forward split" || events[0].Detail != "from 1, to 4" || events[1].Detail != "$0.25, paid 2026-01-20" {
		t.Fatalf("%+v %v", events, err)
	}
	asset, err := v.Describe(ctx, "TEST")
	if err != nil || asset.Name != "Test Company" || !asset.Tradable {
		t.Fatal(asset, err)
	}
	if _, err := v.Describe(ctx, "NONE"); !errors.Is(err, ErrUnknownStock) {
		t.Fatal(err)
	}
	if !strings.Contains(queries[1], "adjustment=all") || !strings.Contains(queries[1], "feed=sip") {
		t.Fatal(queries[1])
	}
	for _, bad := range [][]string{nil, {"lower"}, {"A,B"}, make([]string, MaxViewSymbols+1)} {
		if _, err := v.Quotes(ctx, bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestMarketViewLeavesAllowanceForTrading(t *testing.T) {
	calls := 0
	v := marketViewFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{}`))
	})
	now := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	v.now = func() time.Time { return now }
	for range viewRequestsPerMinute {
		if _, err := v.Quotes(t.Context(), []string{"TEST"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v.Quotes(t.Context(), []string{"TEST"}); !errors.Is(err, ErrMarketViewBusy) || calls != viewRequestsPerMinute {
		t.Fatal(err, calls)
	}
	now = now.Add(time.Minute)
	if _, err := v.Quotes(t.Context(), []string{"TEST"}); err != nil {
		t.Fatal(err)
	}
}

func TestMarketViewHidesProviderText(t *testing.T) {
	v := marketViewFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private provider text", http.StatusInternalServerError)
	})
	if _, err := v.News(t.Context(), "TEST", 5); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
}
