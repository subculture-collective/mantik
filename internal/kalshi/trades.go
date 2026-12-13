package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// tradePages bounds how many pages of 1,000 prints one market may take
	// in a run. A busy weather market prints about 1,500 a day.
	tradePages = 50
	// tradeTail is how long after its newest stored print a market that has
	// left the open list is still read, so the prints made between the last
	// run and its close are kept.
	tradeTail = 6 * time.Hour
)

// TradeStore holds what trade collection reads and writes.
type TradeStore interface {
	RecordKalshiTrades(context.Context, []storage.KalshiTrade) (storage.KalshiTradeReceipt, error)
	LatestKalshiTrade(context.Context, string) (storage.KalshiTrade, bool, error)
	KalshiTradeMarkets(context.Context, string, time.Time) ([]string, error)
}

// TradesResponse is one page of public trade prints with each print's own
// JSON object.
type TradesResponse struct {
	Trades           []json.RawMessage
	Cursor           string
	ObservedAt       time.Time
	Original, SHA256 string
}

// FetchTrades reads one page of up to 1,000 public trade prints for a market
// from GET /markets/trades. A positive minTS asks only for prints made at or
// after that Unix second. Kalshi charges this route 50 rate-limit tokens, so
// a paced client waits two gaps before it.
func (c *Client) FetchTrades(ctx context.Context, ticker string, minTS int64, cursor string) (TradesResponse, error) {
	if !validTicker(ticker) || minTS < 0 || len(cursor) > 4096 {
		return TradesResponse{}, errors.New("invalid Kalshi trade query")
	}
	q := url.Values{"ticker": {ticker}, "limit": {"1000"}}
	if minTS > 0 {
		q.Set("min_ts", strconv.FormatInt(minTS, 10))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if err := c.wait(ctx); err != nil {
		return TradesResponse{}, err
	}
	raw, at, err := c.fetch(ctx, "/markets/trades?"+q.Encode())
	if err != nil {
		return TradesResponse{}, err
	}
	var wire struct {
		Trades *[]json.RawMessage `json:"trades"`
		Cursor string             `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil || wire.Trades == nil {
		return TradesResponse{}, errors.New("invalid Kalshi trades response")
	}
	return TradesResponse{Trades: *wire.Trades, Cursor: wire.Cursor, ObservedAt: at, Original: string(raw), SHA256: digest(raw)}, nil
}

// CollectTrades reads every print of a market made since its newest stored
// print, starting a second earlier so prints in that second are not missed,
// and stores them in one write. A rerun stores nothing new. Every page is
// kept in the journal before it is read. If a page fails, nothing from the
// market is stored, so the next run starts from the same print.
func (c *Client) CollectTrades(ctx context.Context, store TradeStore, series, ticker string) (storage.KalshiTradeReceipt, error) {
	if c.journal == nil {
		return storage.KalshiTradeReceipt{}, errors.New("Kalshi collection requires a raw capture journal")
	}
	if !validTicker(series) || !validTicker(ticker) {
		return storage.KalshiTradeReceipt{}, errors.New("Kalshi trade collection requires series and market tickers")
	}
	latest, ok, err := store.LatestKalshiTrade(ctx, ticker)
	if err != nil {
		return storage.KalshiTradeReceipt{}, err
	}
	var minTS int64
	if ok {
		minTS = max(latest.CreatedAt.Unix()-1, 1)
	}
	var trades []storage.KalshiTrade
	cursor := ""
	for pages := 0; ; pages++ {
		if pages == tradePages {
			return storage.KalshiTradeReceipt{}, fmt.Errorf("%s has more than %d pages of new trades", ticker, tradePages)
		}
		page, err := c.FetchTrades(ctx, ticker, minTS, cursor)
		if err != nil {
			return storage.KalshiTradeReceipt{}, err
		}
		for _, raw := range page.Trades {
			v, err := storage.NewKalshiTrade(string(raw), series, page.SHA256, page.ObservedAt)
			if err != nil {
				return storage.KalshiTradeReceipt{}, fmt.Errorf("trade print for %s: %w", ticker, err)
			}
			if v.MarketTicker != ticker {
				return storage.KalshiTradeReceipt{}, fmt.Errorf("trade %s belongs to %s, not %s", v.TradeID, v.MarketTicker, ticker)
			}
			trades = append(trades, v)
		}
		if page.Cursor == "" || page.Cursor == cursor || len(page.Trades) == 0 {
			break
		}
		cursor = page.Cursor
	}
	if len(trades) == 0 {
		return storage.KalshiTradeReceipt{}, nil
	}
	return store.RecordKalshiTrades(ctx, trades)
}

// collectSeriesTrades collects the prints of each open market, then of each
// market of the series that has left the open list but printed within the
// tail. It stops at the first error.
func (c *Client) collectSeriesTrades(ctx context.Context, store TradeStore, series string, open []string) (storage.KalshiTradeReceipt, error) {
	tickers := slices.Clone(open)
	recent, err := store.KalshiTradeMarkets(ctx, series, time.Now().Add(-tradeTail))
	if err != nil {
		return storage.KalshiTradeReceipt{}, err
	}
	for _, ticker := range recent {
		if !slices.Contains(tickers, ticker) {
			tickers = append(tickers, ticker)
		}
	}
	var out storage.KalshiTradeReceipt
	for _, ticker := range tickers {
		r, err := c.CollectTrades(ctx, store, series, ticker)
		out.Trades += r.Trades
		out.Unchanged += r.Unchanged
		if err != nil {
			return out, fmt.Errorf("trades %s: %w", ticker, err)
		}
	}
	return out, nil
}
