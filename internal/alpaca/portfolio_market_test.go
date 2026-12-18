package alpaca

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"
)

func portfolioMarketFixture(t *testing.T, handler http.HandlerFunc) *PaperTrader {
	t.Helper()
	p, _ := paperFixture(t, handler)
	p.marketOrigin = p.origin
	p.now = func() time.Time { return time.Date(2026, 12, 18, 16, 1, 0, 0, time.UTC) }
	return p
}

func TestPortfolioMarketUniverseQuotesAndSession(t *testing.T) {
	var paths []string
	p := portfolioMarketFixture(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.String())
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("unexpected request")
		}
		switch r.URL.Path {
		case "/v2/assets":
			_, _ = fmt.Fprint(w, `[{"id":"b","symbol":"MSFT","class":"us_equity","exchange":"NASDAQ","status":"active","tradable":true,"fractionable":true},{"id":"a","symbol":"AAPL","class":"us_equity","exchange":"NYSE","status":"active","tradable":true,"fractionable":false},{"id":"o","symbol":"OTC","class":"us_equity","exchange":"OTC","status":"active","tradable":true}]`)
		case "/v2/stocks/quotes/latest":
			_, _ = fmt.Fprint(w, `{"quotes":{"MSFT":{"t":"2026-12-18T16:00:30Z","bp":10.001,"ap":10.002,"bs":3,"as":4},"AAPL":{"t":"2026-12-18T16:00:40Z","bp":20.001,"ap":20.004,"bs":5,"as":6}}}`)
		case "/v2/calendar":
			_, _ = fmt.Fprint(w, `[{"date":"2026-12-18","open":"09:30","close":"13:00"}]`)
		default:
			http.NotFound(w, r)
		}
	})
	assets, err := p.PortfolioUniverse(context.Background())
	if err != nil || !slices.Equal(assets, []PortfolioAsset{{ID: "a", Symbol: "AAPL"}, {ID: "b", Symbol: "MSFT", Fractionable: true}}) {
		t.Fatal(assets, err)
	}
	quotes, err := p.PortfolioQuotes(context.Background(), []string{"MSFT", "AAPL"})
	if err != nil || len(quotes) != 2 || quotes[0].BidCents != 2000 || quotes[0].AskCents != 2001 || quotes[1].BidCents != 1000 || quotes[1].AskCents != 1001 || quotes[0].SHA256 == "" {
		t.Fatal(quotes, err)
	}
	session, err := p.PortfolioSession(context.Background(), time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC))
	if err != nil || session.Date != "2026-12-18" || session.InputID != "calendar-"+Digest(`[{"date":"2026-12-18","open":"09:30","close":"13:00"}]`) || session.Revision != 1 || session.OpenAt.Hour() != 14 || session.CloseAt.Hour() != 18 {
		t.Fatal(session, err)
	}
	if len(paths) != 3 {
		t.Fatal(paths)
	}
	query, _ := url.Parse(paths[1])
	if query.Query().Get("feed") != "iex" || query.Query().Get("symbols") != "AAPL,MSFT" {
		t.Fatal(paths[1])
	}
}

func TestPortfolioQuotesRefuseMalformedAndAllowSparseClosedResults(t *testing.T) {
	for name, reply := range map[string]string{
		"crossed subcent": `{"quotes":{"AAPL":{"t":"2026-12-18T16:00:30Z","bp":20.004,"ap":20.001,"bs":1,"as":1}}}`,
		"sparse":          `{"quotes":{}}`,
		"one sided":       `{"quotes":{"AAPL":{"t":"2026-12-18T16:00:30Z","bp":1,"ap":0,"bs":1,"as":1}}}`,
		"stale":           `{"quotes":{"AAPL":{"t":"2026-12-18T15:59:00Z","bp":1,"ap":2,"bs":1,"as":1}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := portfolioMarketFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, reply) })
			quotes, err := p.PortfolioQuotes(context.Background(), []string{"AAPL"})
			if err != nil || len(quotes) != 0 {
				t.Fatal(quotes, err)
			}
		})
	}
	p := portfolioMarketFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"quotes":{"OTHER":{"t":"2026-12-18T16:00:30Z","bp":1,"ap":2,"bs":1,"as":1}}}`)
	})
	if _, err := p.PortfolioQuotes(context.Background(), []string{"AAPL"}); err == nil {
		t.Fatal("accepted unrequested quote")
	}
	for _, symbols := range [][]string{nil, {"AAPL", "AAPL"}, {"bad symbol"}} {
		if _, err := p.PortfolioQuotes(context.Background(), symbols); err == nil {
			t.Fatal(symbols)
		}
	}
}

func TestPortfolioSessionRefusesClosedOrInvalidCalendar(t *testing.T) {
	for _, reply := range []string{`[]`, `[{"date":"2026-12-19","open":"09:30","close":"16:00"}]`, `[{"date":"2026-12-18","open":"16:00","close":"09:30"}]`} {
		p := portfolioMarketFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, reply) })
		if _, err := p.PortfolioSession(context.Background(), time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)); err == nil {
			t.Fatal(reply)
		}
	}
}

func TestPortfolioQuoteBackoff(t *testing.T) {
	reads := 0
	p := portfolioMarketFixture(t, func(w http.ResponseWriter, r *http.Request) {
		reads++
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(429)
	})
	at := p.now()
	for _, delta := range []time.Duration{0, time.Second * 9, time.Second * 10} {
		p.now = func() time.Time { return at.Add(delta) }
		if _, err := p.PortfolioQuotes(t.Context(), []string{"AAPL"}); err == nil {
			t.Fatal("unexpected quote")
		}
	}
	if reads != 2 {
		t.Fatal(reads)
	}
	var budget portfolioQuoteBudget
	for range 160 {
		if !budget.take(at) {
			t.Fatal("early limit")
		}
	}
	if budget.take(at.Add(59*time.Second)) || !budget.take(at.Add(time.Minute)) {
		t.Fatal("rolling limit")
	}
}
