package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
)

// MarketSource reads market data for display.
type MarketSource interface {
	Quotes(ctx context.Context, symbols []string) ([]alpaca.StockQuote, error)
	Days(ctx context.Context, symbols []string, start time.Time) (map[string][]alpaca.StockDay, error)
	News(ctx context.Context, symbol string, limit int) ([]alpaca.StockNews, error)
	Events(ctx context.Context, symbol string, start, end time.Time) ([]alpaca.StockEvent, error)
	Describe(ctx context.Context, symbol string) (alpaca.StockDescription, error)
}

// MarketNotConfigured marks a service with no market view.
const MarketNotConfigured = "market_view_not_configured"

// MarketBenchmark is the fund every stock is compared with.
const MarketBenchmark = "SPY"

// MarketQuotes is the reply of GET /v1/market/quotes.
type MarketQuotes struct {
	Quotes []alpaca.StockQuote `json:"quotes"`
	ReadAt time.Time           `json:"read_at"`
}

// MarketHistory is the reply of GET /v1/market/history: about a year of
// adjusted daily closes per stock, oldest first.
type MarketHistory struct {
	Closes map[string][]float64 `json:"closes"`
	Last   map[string]string    `json:"last"`
	ReadAt time.Time            `json:"read_at"`
}

// MarketStock is the reply of GET /v1/market/stocks/{symbol}. A part that
// could not be read is named in Unavailable and left empty.
type MarketStock struct {
	Symbol      string                  `json:"symbol"`
	Asset       alpaca.StockDescription `json:"asset"`
	Quote       *alpaca.StockQuote      `json:"quote,omitempty"`
	Days        []alpaca.StockDay       `json:"days"`
	Benchmark   []alpaca.StockDay       `json:"benchmark"`
	News        []alpaca.StockNews      `json:"news"`
	Events      []alpaca.StockEvent     `json:"events"`
	Unavailable map[string]string       `json:"unavailable,omitempty"`
	ReadAt      time.Time               `json:"read_at"`
}

const (
	marketQuoteAge   = 15 * time.Second
	marketStockAge   = time.Minute
	marketHistoryAge = 10 * time.Minute
	marketDays       = 400 * 24 * time.Hour
	maxMarketCache   = 64
)

// marketCache keeps replies for a short time, so many clients polling do not
// multiply provider requests. Failures are kept too.
type marketCache struct {
	mu      sync.Mutex
	entries map[string]*marketEntry
}

type marketEntry struct {
	mu    sync.Mutex
	at    time.Time
	value any
	err   error
}

func (c *marketCache) read(clock Clock, key string, age time.Duration, load func() (any, error)) (any, error) {
	c.mu.Lock()
	e := c.entries[key]
	if e == nil {
		if len(c.entries) >= maxMarketCache {
			clear(c.entries)
		}
		e = &marketEntry{}
		c.entries[key] = e
	}
	c.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		age = min(age, marketQuoteAge) // a brief outage must not be shown for long
	}
	if now := clock.Now(); e.at.IsZero() || now.Before(e.at) || now.Sub(e.at) >= age {
		e.value, e.err = load()
		e.at = now
	}
	return e.value, e.err
}

func marketRoutes(mux *http.ServeMux, source MarketSource, clock Clock) {
	cache := &marketCache{entries: map[string]*marketEntry{}}
	// serve runs load at most once per age for key. A client that hangs up
	// must not leave its cancellation behind as the kept reply.
	serve := func(w http.ResponseWriter, r *http.Request, key string, age time.Duration, load func(context.Context) (any, error)) {
		// The server's own limit is shorter than a slow provider needs.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		value, err := cache.read(clock, key, age, func() (any, error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
			defer cancel()
			return load(ctx)
		})
		switch {
		case errors.Is(err, alpaca.ErrUnknownStock):
			write(w, 404, map[string]string{"code": "unknown_stock", "error": err.Error()})
		case err != nil:
			write(w, 502, map[string]string{"error": err.Error()})
		default:
			write(w, 200, value)
		}
	}
	handle := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if source == nil {
				write(w, 404, map[string]string{"code": MarketNotConfigured, "error": "no market view is configured"})
				return
			}
			h(w, r)
		})
	}
	// symbols reads the one allowed query parameter.
	symbols := func(w http.ResponseWriter, r *http.Request) ([]string, bool) {
		q := r.URL.Query()
		list := strings.Split(q.Get("symbols"), ",")
		slices.Sort(list)
		list = slices.Compact(list)
		if len(q) != 1 || len(q["symbols"]) != 1 || len(list) > alpaca.MaxViewSymbols || slices.ContainsFunc(list, func(s string) bool { return !alpaca.ValidStockSymbol(s) }) {
			write(w, 422, map[string]string{"error": "symbols must list 1 to 100 stock symbols, separated by commas"})
			return nil, false
		}
		return list, true
	}
	handle("GET /v1/market/quotes", func(w http.ResponseWriter, r *http.Request) {
		list, ok := symbols(w, r)
		if !ok {
			return
		}
		serve(w, r, "quotes "+strings.Join(list, ","), marketQuoteAge, func(ctx context.Context) (any, error) {
			quotes, err := source.Quotes(ctx, list)
			return MarketQuotes{Quotes: quotes, ReadAt: clock.Now().UTC()}, err
		})
	})
	handle("GET /v1/market/history", func(w http.ResponseWriter, r *http.Request) {
		list, ok := symbols(w, r)
		if !ok {
			return
		}
		serve(w, r, "history "+strings.Join(list, ","), marketHistoryAge, func(ctx context.Context) (any, error) {
			days, err := source.Days(ctx, list, clock.Now().Add(-marketDays))
			out := MarketHistory{Closes: map[string][]float64{}, Last: map[string]string{}, ReadAt: clock.Now().UTC()}
			for symbol, bars := range days {
				for _, b := range bars {
					out.Closes[symbol] = append(out.Closes[symbol], b.Close)
					out.Last[symbol] = b.Date
				}
			}
			return out, err
		})
	})
	handle("GET /v1/market/stocks/{symbol}", func(w http.ResponseWriter, r *http.Request) {
		symbol := r.PathValue("symbol")
		if !alpaca.ValidStockSymbol(symbol) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 422, map[string]string{"error": "invalid stock symbol"})
			return
		}
		serve(w, r, "stock "+symbol, marketStockAge, func(ctx context.Context) (any, error) {
			return readMarketStock(ctx, source, symbol, clock.Now())
		})
	})
}

// readMarketStock reads every part it can. It fails when the symbol is unknown
// or no part could be read.
func readMarketStock(ctx context.Context, source MarketSource, symbol string, now time.Time) (MarketStock, error) {
	out := MarketStock{Symbol: symbol, Days: []alpaca.StockDay{}, Benchmark: []alpaca.StockDay{}, News: []alpaca.StockNews{}, Events: []alpaca.StockEvent{}, Unavailable: map[string]string{}, ReadAt: now.UTC()}
	var err error
	if out.Asset, err = source.Describe(ctx, symbol); errors.Is(err, alpaca.ErrUnknownStock) {
		return out, err
	}
	var mu sync.Mutex
	failed := func(part string, err error) {
		if err != nil {
			mu.Lock()
			defer mu.Unlock()
			out.Unavailable[part] = err.Error()
		}
	}
	failed("description", err)
	var wg sync.WaitGroup
	wg.Go(func() {
		quotes, err := source.Quotes(ctx, []string{symbol})
		failed("quote", err)
		if len(quotes) == 1 {
			out.Quote = &quotes[0]
		}
	})
	wg.Go(func() {
		days, err := source.Days(ctx, slices.Compact(slices.Sorted(slices.Values([]string{symbol, MarketBenchmark}))), now.Add(-marketDays))
		failed("history", err)
		if d := days[symbol]; d != nil {
			out.Days = d
		}
		if d := days[MarketBenchmark]; d != nil {
			out.Benchmark = d
		}
	})
	wg.Go(func() {
		news, err := source.News(ctx, symbol, 20)
		failed("news", err)
		if news != nil {
			out.News = news
		}
	})
	wg.Go(func() {
		events, err := source.Events(ctx, symbol, now.AddDate(-1, 0, 0), now.AddDate(0, 3, 0))
		failed("events", err)
		if events != nil {
			out.Events = events
		}
	})
	wg.Wait()
	if len(out.Unavailable) == 5 {
		return out, errors.New(out.Unavailable["quote"])
	}
	return out, nil
}
