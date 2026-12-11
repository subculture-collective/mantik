package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type marketFixture struct {
	quotes atomic.Int32
	fail   atomic.Bool
}

func (f *marketFixture) Quotes(ctx context.Context, symbols []string) ([]alpaca.StockQuote, error) {
	f.quotes.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.fail.Load() {
		return nil, errors.New("market data could not be reached")
	}
	out := []alpaca.StockQuote{}
	for _, s := range symbols {
		out = append(out, alpaca.StockQuote{Symbol: s, Price: 10})
	}
	return out, nil
}

func (f *marketFixture) Days(_ context.Context, symbols []string, start time.Time) (map[string][]alpaca.StockDay, error) {
	out := map[string][]alpaca.StockDay{}
	for _, s := range symbols {
		out[s] = []alpaca.StockDay{{Date: start.Format("2006-01-02"), Close: 9}, {Date: "2026-01-02", Close: 10}}
	}
	return out, nil
}

func (f *marketFixture) News(context.Context, string, int) ([]alpaca.StockNews, error) {
	return nil, errors.New("market data read failed (HTTP 500)")
}

func (f *marketFixture) Events(context.Context, string, time.Time, time.Time) ([]alpaca.StockEvent, error) {
	return []alpaca.StockEvent{{ID: "a", Kind: "cash dividend", Date: "2026-01-02"}}, nil
}

func (f *marketFixture) Describe(_ context.Context, symbol string) (alpaca.StockDescription, error) {
	if symbol == "NONE" {
		return alpaca.StockDescription{}, alpaca.ErrUnknownStock
	}
	return alpaca.StockDescription{Symbol: symbol, Name: "Test Company"}, nil
}

func TestMarketRoutes(t *testing.T) {
	clock := &brokerAccountClock{now: time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)}
	source := &marketFixture{}
	h := handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{Market: source})
	get := func(ctx context.Context, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // a client that has gone must not poison the kept reply
	var quotes MarketQuotes
	for _, path := range []string{"/v1/market/quotes?symbols=SPY,AAPL", "/v1/market/quotes?symbols=AAPL,SPY,AAPL"} {
		w := get(ctx, path)
		if err := json.Unmarshal(w.Body.Bytes(), &quotes); w.Code != 200 || err != nil || len(quotes.Quotes) != 2 || quotes.Quotes[0].Symbol != "AAPL" {
			t.Fatal(w.Code, w.Body)
		}
	}
	if n := source.quotes.Load(); n != 1 {
		t.Fatal("quotes were not kept", n)
	}
	source.fail.Store(true)
	clock.now = clock.now.Add(marketQuoteAge)
	if w := get(t.Context(), "/v1/market/quotes?symbols=AAPL,SPY"); w.Code != 502 {
		t.Fatal(w.Code)
	}
	source.fail.Store(false)
	clock.now = clock.now.Add(marketQuoteAge)
	if w := get(t.Context(), "/v1/market/quotes?symbols=AAPL,SPY"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	var history MarketHistory
	if w := get(t.Context(), "/v1/market/history?symbols=AAPL"); json.Unmarshal(w.Body.Bytes(), &history) != nil || !slices.Equal(history.Closes["AAPL"], []float64{9, 10}) || history.Last["AAPL"] != "2026-01-02" {
		t.Fatal(w.Code, w.Body)
	}
	var stock MarketStock
	w := get(t.Context(), "/v1/market/stocks/AAPL")
	if json.Unmarshal(w.Body.Bytes(), &stock) != nil || stock.Asset.Name != "Test Company" || stock.Quote == nil || len(stock.Days) != 2 || len(stock.Benchmark) != 2 || len(stock.Events) != 1 || stock.Unavailable["news"] == "" || len(stock.Unavailable) != 1 {
		t.Fatal(w.Code, w.Body)
	}
	for path, want := range map[string]int{
		"/v1/market/stocks/NONE":                                           404,
		"/v1/market/stocks/lower":                                          422,
		"/v1/market/stocks/AAPL?x=1":                                       422,
		"/v1/market/quotes":                                                422,
		"/v1/market/quotes?symbols=":                                       422,
		"/v1/market/quotes?symbols=AAPL&feed=sip":                          422,
		"/v1/market/history?symbols=bad":                                   422,
		"/v1/market/quotes?symbols=A" + strings.Repeat(",A", 99) + ",B%0A": 422,
	} {
		if w := get(t.Context(), path); w.Code != want {
			t.Error(path, w.Code, want)
		}
	}
	none := handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{})
	r := httptest.NewRequest(http.MethodGet, "/v1/market/quotes?symbols=AAPL", nil)
	r.Header.Set("Authorization", "Bearer token")
	w = httptest.NewRecorder()
	none.ServeHTTP(w, r)
	if w.Code != 404 || !strings.Contains(w.Body.String(), MarketNotConfigured) {
		t.Fatal(w.Code, w.Body)
	}
}
