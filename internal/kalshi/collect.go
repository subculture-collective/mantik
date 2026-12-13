package kalshi

import (
	"context"
	"errors"
	"fmt"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// collectPages bounds how many market pages one series may take in a run.
const collectPages = 20

// ValidTicker reports whether value has the form of a Kalshi series, event
// or market ticker.
func ValidTicker(value string) bool { return validTicker(value) }

// CollectStore holds what a series collection writes: markets and books,
// event observations and trade prints.
type CollectStore interface {
	Store
	TradeStore
	RecordKalshiEvents(context.Context, []storage.KalshiEvent) (storage.KalshiEventReceipt, error)
}

// SeriesCollection counts what one series collection read and stored.
// Unchanged counts identical retries of markets, books and events.
type SeriesCollection struct {
	Pages     int `json:"pages"`
	Markets   int `json:"markets"`
	Events    int `json:"events"`
	Books     int `json:"books"`
	Trades    int `json:"trades"`
	Unchanged int `json:"unchanged"`
}

// CollectSeries reads every page of a series' open markets and stores, for
// each page, its markets, each new event's observation (fee terms and mutual
// exclusivity) and each market's current book, and after the last page each
// market's new trade prints (see collectSeriesTrades). Every response is kept in the
// journal before it is read. It stops at the first error and keeps what it
// already stored; it never retries a request.
func (c *Client) CollectSeries(ctx context.Context, store CollectStore, series string) (SeriesCollection, error) {
	var out SeriesCollection
	if c.journal == nil {
		return out, errors.New("Kalshi collection requires a raw capture journal")
	}
	if !validTicker(series) {
		return out, errors.New("Kalshi collection requires an explicit series ticker")
	}
	sources, err := c.FetchSeries(ctx, series)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	var open []string
	cursor := ""
	for {
		if out.Pages == collectPages {
			return out, fmt.Errorf("%s has more than %d pages of open markets", series, collectPages)
		}
		page, err := c.FetchOpenMarkets(ctx, series, cursor)
		if err != nil {
			return out, err
		}
		out.Pages++
		for _, market := range page.Markets {
			open = append(open, market.Ticker)
			if seen[market.EventTicker] {
				continue
			}
			seen[market.EventTicker] = true
			event, err := c.FetchSimulationEvent(ctx, market.EventTicker)
			if err != nil {
				return out, fmt.Errorf("event %s: %w", market.EventTicker, err)
			}
			record, err := event.StorageRecord()
			if err != nil {
				return out, fmt.Errorf("event %s: %w", market.EventTicker, err)
			}
			if record.SeriesTicker != series {
				return out, fmt.Errorf("event %s belongs to series %s, not %s", market.EventTicker, record.SeriesTicker, series)
			}
			r, err := store.RecordKalshiEvents(ctx, []storage.KalshiEvent{record})
			if err != nil {
				return out, err
			}
			out.Events += r.Events
			out.Unchanged += r.Unchanged
		}
		r, err := c.recordPage(ctx, store, series, sources, page)
		out.Markets += r.Markets
		out.Books += r.Books
		out.Unchanged += r.Unchanged
		if err != nil {
			return out, err
		}
		if page.Cursor == "" || page.Cursor == cursor || len(page.Markets) == 0 {
			r, err := c.collectSeriesTrades(ctx, store, series, open)
			out.Trades += r.Trades
			out.Unchanged += r.Unchanged
			return out, err
		}
		cursor = page.Cursor
	}
}
