// Package kalshi reads public Kalshi market data. It never submits orders.
package kalshi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const defaultOrigin = "https://api.elections.kalshi.com/trade-api/v2"

// Client reads public market and order-book endpoints.
type Client struct {
	origin  string
	http    *http.Client
	journal *os.Root

	// gap is the least time between two requests; zero sends them at once.
	paceMu sync.Mutex
	gap    time.Duration
	next   time.Time
}

// ErrRateLimited is returned when Kalshi answers HTTP 429. The response is
// still kept in the journal; the caller decides when to try again.
var ErrRateLimited = errors.New("Kalshi rate limit (HTTP 429)")

// ErrCapture is returned when a response cannot be kept in the journal.
// Nothing read after it may be trusted, so a collection stops.
var ErrCapture = errors.New("Kalshi capture failed")

// Pace makes the client wait at least gap between the starts of two
// requests, so a long collection stays within Kalshi's public rate limit.
func (c *Client) Pace(gap time.Duration) {
	c.paceMu.Lock()
	c.gap = max(gap, 0)
	c.paceMu.Unlock()
}

// wait holds a request until the pace allows it.
func (c *Client) wait(ctx context.Context) error {
	c.paceMu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(c.gap)
	c.paceMu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

func NewClient() *Client {
	return &Client{origin: defaultOrigin, http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}

// FetchOpenMarkets reads one public market page. Cursor is the response cursor from an earlier page.
func (c *Client) FetchOpenMarkets(ctx context.Context, series, cursor string) (MarketsResponse, error) {
	q := url.Values{"status": {"open"}, "limit": {"200"}}
	if !validTicker(series) || len(cursor) > 4096 {
		return MarketsResponse{}, errors.New("invalid Kalshi series or cursor")
	}
	if series != "" {
		q.Set("series_ticker", series)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	return c.fetchMarkets(ctx, "/markets?"+q.Encode())
}

// FetchOrderBook reads the current public order book for one market ticker.
func (c *Client) FetchOrderBook(ctx context.Context, ticker string) (OrderBookResponse, error) {
	if !validTicker(ticker) {
		return OrderBookResponse{}, errors.New("invalid Kalshi market ticker")
	}
	var wire struct {
		OrderBook json.RawMessage `json:"orderbook_fp"`
	}
	raw, at, err := c.fetch(ctx, "/markets/"+url.PathEscape(ticker)+"/orderbook")
	if err != nil {
		return OrderBookResponse{}, err
	}
	if err := json.Unmarshal(raw, &wire); err != nil || len(wire.OrderBook) == 0 || string(wire.OrderBook) == "null" {
		return OrderBookResponse{}, errors.New("invalid Kalshi order book response")
	}
	return OrderBookResponse{MarketTicker: ticker, ObservedAt: at, Original: string(raw), SHA256: digest(raw), Book: wire.OrderBook}, nil
}

type MarketsResponse struct {
	Markets          []Market
	Cursor           string
	ObservedAt       time.Time
	Original, SHA256 string
}
type OrderBookResponse struct {
	MarketTicker     string
	ObservedAt       time.Time
	Original, SHA256 string
	Book             json.RawMessage
}
type Market struct {
	Ticker         string `json:"ticker"`
	EventTicker    string `json:"event_ticker"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	CloseTime      string `json:"close_time"`
	ExpirationTime string `json:"expiration_time"`
	RulesPrimary   string `json:"rules_primary"`
}
type SettlementSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type SeriesResponse struct {
	Sources          []SettlementSource
	Original, SHA256 string
	ObservedAt       time.Time
}

func (c *Client) FetchSeries(ctx context.Context, ticker string) (SeriesResponse, error) {
	if !validTicker(ticker) {
		return SeriesResponse{}, errors.New("invalid Kalshi series ticker")
	}
	raw, at, err := c.fetch(ctx, "/series/"+url.PathEscape(ticker))
	if err != nil {
		return SeriesResponse{}, err
	}
	var wire struct {
		Series struct {
			Ticker  string             `json:"ticker"`
			Sources []SettlementSource `json:"settlement_sources"`
		} `json:"series"`
	}
	if err = json.Unmarshal(raw, &wire); err != nil || wire.Series.Ticker != ticker || len(wire.Series.Sources) == 0 {
		return SeriesResponse{}, errors.New("invalid Kalshi series settlement sources")
	}
	for _, source := range wire.Series.Sources {
		u, e := url.Parse(source.URL)
		if e != nil || source.Name == "" || u.Host == "" || u.Scheme != "https" {
			return SeriesResponse{}, errors.New("invalid Kalshi settlement source")
		}
	}
	return SeriesResponse{wire.Series.Sources, string(raw), digest(raw), at}, nil
}

// Store is the narrow durable boundary used by a collection command.
type Store interface {
	RecordKalshiData(context.Context, []storage.KalshiMarket, []storage.KalshiOrderBook) (storage.KalshiReceipt, error)
}

// Collect reads one public market page and a snapshot for each returned market,
// then persists source responses and normalized values together.
func (c *Client) Collect(ctx context.Context, store Store, series, cursor string) (storage.KalshiReceipt, string, error) {
	if c.journal == nil {
		return storage.KalshiReceipt{}, "", errors.New("Kalshi collection requires a raw capture journal")
	}
	if !validTicker(series) {
		return storage.KalshiReceipt{}, "", errors.New("Kalshi collection requires an explicit series ticker")
	}
	sources, err := c.FetchSeries(ctx, series)
	if err != nil {
		return storage.KalshiReceipt{}, "", err
	}
	markets, err := c.FetchOpenMarkets(ctx, series, cursor)
	if err != nil {
		return storage.KalshiReceipt{}, "", err
	}
	receipt, err := c.recordPage(ctx, store, series, sources, markets)
	return receipt, markets.Cursor, err
}

// recordPage stores one page's markets, then reads and stores each market's
// current book. The markets are committed first, so a later book failure
// cannot discard them.
func (c *Client) recordPage(ctx context.Context, store Store, series string, sources SeriesResponse, markets MarketsResponse) (storage.KalshiReceipt, error) {
	storedMarkets := make([]storage.KalshiMarket, 0, len(markets.Markets))
	for _, market := range markets.Markets {
		storedMarkets = append(storedMarkets, storage.KalshiMarket{Ticker: market.Ticker, EventTicker: market.EventTicker, SeriesTicker: series, SeriesOriginal: sources.Original, SeriesSHA256: sources.SHA256, ResolutionSource: sources.Sources[0].Name, ResolutionURL: sources.Sources[0].URL, Title: market.Title, Status: market.Status, CloseTime: market.CloseTime, ExpirationTime: market.ExpirationTime, RulesPrimary: market.RulesPrimary, Original: markets.Original, SHA256: markets.SHA256, ObservedAt: markets.ObservedAt})
	}
	receipt, err := store.RecordKalshiData(ctx, storedMarkets, nil)
	if err != nil {
		return receipt, err
	}
	for _, market := range markets.Markets {
		book, err := c.FetchOrderBook(ctx, market.Ticker)
		if err != nil {
			return receipt, err
		}
		r, err := store.RecordKalshiData(ctx, nil, []storage.KalshiOrderBook{{MarketTicker: book.MarketTicker, Original: book.Original, SHA256: book.SHA256, Book: book.Book, ObservedAt: book.ObservedAt}})
		if err != nil {
			return receipt, err
		}
		receipt.Books += r.Books
		receipt.Unchanged += r.Unchanged
	}
	return receipt, nil
}

func (c *Client) fetchMarkets(ctx context.Context, target string) (MarketsResponse, error) {
	raw, at, err := c.fetch(ctx, target)
	if err != nil {
		return MarketsResponse{}, err
	}
	var wire struct {
		Markets []Market `json:"markets"`
		Cursor  string   `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return MarketsResponse{}, errors.New("invalid Kalshi markets response")
	}
	for _, market := range wire.Markets {
		if _, err := time.Parse(time.RFC3339, market.CloseTime); err != nil {
			return MarketsResponse{}, errors.New("invalid market close time")
		}
		if !validTicker(market.Ticker) || !validTicker(market.EventTicker) || market.Status == "" || market.RulesPrimary == "" {
			return MarketsResponse{}, errors.New("Kalshi market is missing identity or status")
		}
	}
	return MarketsResponse{Markets: wire.Markets, Cursor: wire.Cursor, ObservedAt: at, Original: string(raw), SHA256: digest(raw)}, nil
}
func (c *Client) fetch(ctx context.Context, path string) ([]byte, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return c.fetchURL(ctx, strings.TrimRight(c.origin, "/")+path)
}

func (c *Client) fetchURL(ctx context.Context, target string) ([]byte, time.Time, error) {
	return c.fetchRequest(ctx, target, "")
}

// fetchForm posts a form, for a public report that answers only to a form
// such as DOL's weekly claims report. The journal keeps the form with the
// response.
func (c *Client) fetchForm(ctx context.Context, target string, form url.Values) ([]byte, time.Time, error) {
	return c.fetchRequest(ctx, target, form.Encode())
}

// rateLimitWaits are the waits before each retry of a request Kalshi answered
// with HTTP 429. The service's Kalshi workers keep their own clients and
// pacing, so a request can still meet another worker's burst; a short retry
// rides it out. Each refused response is kept in the journal.
var rateLimitWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

func (c *Client) fetchRequest(ctx context.Context, target, form string) ([]byte, time.Time, error) {
	for _, wait := range rateLimitWaits {
		raw, at, err := c.fetchOnce(ctx, target, form)
		if !errors.Is(err, ErrRateLimited) {
			return raw, at, err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, time.Time{}, ctx.Err()
		case <-t.C:
		}
	}
	return c.fetchOnce(ctx, target, form)
}

func (c *Client) fetchOnce(ctx context.Context, target, form string) ([]byte, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if err := c.wait(ctx); err != nil {
		return nil, time.Time{}, err
	}
	method, accept := http.MethodGet, "application/json"
	var body io.Reader
	if form != "" {
		method, accept, body = http.MethodPost, "application/xml", strings.NewReader(form)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, time.Time{}, err
	}
	if form != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "Go-http-client/1.1 Mantik-weather-research/1.0 (https://github.com/subculture-collective/mantik)")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("Kalshi public read: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	at := time.Now().UTC().Truncate(time.Microsecond)
	partial := err != nil || len(raw) > 1<<20
	if len(raw) > 1<<20 {
		raw = raw[:1<<20]
	}
	if captureErr := c.capture(target, form, res.StatusCode, raw, at, partial); captureErr != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %w", ErrCapture, captureErr)
	}
	if partial {
		return nil, time.Time{}, errors.New("Kalshi response exceeds 1 MiB or cannot be read")
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, time.Time{}, ErrRateLimited
	}
	if res.StatusCode == http.StatusNotFound {
		return nil, time.Time{}, errNotFound
	}
	if res.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("Kalshi public read failed (HTTP %d)", res.StatusCode)
	}
	return raw, at, nil
}
func digest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

var tickerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func validTicker(value string) bool {
	return len(value) > 0 && len(value) <= 128 && tickerPattern.MatchString(value)
}
