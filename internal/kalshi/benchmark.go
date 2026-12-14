package kalshi

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type forecastHistory interface {
	KalshiBooksAsOf(context.Context, string, time.Time) ([]storage.KalshiOrderBook, error)
}

// forecastBenchmark samples before sealing the forecast clock. Never put
// these research-only reads in the simulator's execution stream.
func (c *Client) forecastBenchmark(ctx context.Context, store any, ticker string) (time.Time, *storage.KalshiBenchmark, error) {
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	live, err := c.FetchOrderBook(read, ticker)
	if errors.Is(err, ErrCapture) {
		return time.Time{}, nil, err
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	var books []storage.KalshiOrderBook
	if history, ok := store.(forecastHistory); ok {
		lookup, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if prior, e := history.KalshiBooksAsOf(lookup, ticker, at); e == nil {
			books = prior
		}
	}
	if err == nil {
		books = append(books, storage.KalshiOrderBook{MarketTicker: live.MarketTicker, ObservedAt: live.ObservedAt, Original: live.Original, SHA256: live.SHA256})
	}
	return at, selectBenchmark(ticker, at, books), ctx.Err()
}

func selectBenchmark(ticker string, at time.Time, books []storage.KalshiOrderBook) *storage.KalshiBenchmark {
	best := storage.KalshiBenchmark{Status: "missing"}
	for _, book := range books {
		if book.MarketTicker != ticker || book.ObservedAt.IsZero() || book.ObservedAt.After(at) || digest([]byte(book.Original)) != book.SHA256 {
			continue
		}
		yes, no, err := bookBids(book)
		if err != nil || yes.price+no.price == 0 || yes.price+no.price >= dollarMicros {
			continue
		}
		b := storage.KalshiBenchmark{ObservedAt: book.ObservedAt, SHA256: book.SHA256, AgeMicros: at.Sub(book.ObservedAt).Microseconds(), BidMicros: yes.price, Status: "one_sided"}
		if no.price > 0 {
			b.AskMicros = dollarMicros - no.price
		}
		if yes.price > 0 && no.price > 0 {
			b.MidpointMicros = float64(b.BidMicros+b.AskMicros) / 2
			b.Status = "fresh"
			if at.Sub(book.ObservedAt) > storage.ForecastBookMaxAge {
				b.Status = "stale"
			}
		}
		// Prefer a complete book, then observation time. Break ties by hash.
		if (b.MidpointMicros > 0) != (best.MidpointMicros > 0) {
			if b.MidpointMicros > 0 {
				best = b
			}
		} else if b.ObservedAt.After(best.ObservedAt) || (b.ObservedAt.Equal(best.ObservedAt) && b.SHA256 > best.SHA256) {
			best = b
		}
	}
	return &best
}
