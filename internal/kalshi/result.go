package kalshi

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// ErrNoResult is a market Kalshi has not finalized yet. Poll it again later.
var ErrNoResult = errors.New("Kalshi market has no final result yet")

// ErrUnscoredResult is a finalized market whose result is not yes or no
// (voided, canceled, scalar or settled at another value). It settles nothing.
var ErrUnscoredResult = errors.New("Kalshi market result is unscored")

// errNotFound is HTTP 404 from Kalshi.
var errNotFound = errors.New("Kalshi market not found (HTTP 404)")

// ResultStore holds official results and says which markets still need one.
type ResultStore interface {
	RecordKalshiResult(context.Context, storage.KalshiResult) (bool, error)
	KalshiResultsPending(context.Context, time.Time, time.Time, int) ([]string, error)
}

// FetchResult reads one market's official result. It asks the current
// markets route first and, when that does not know the market (it settled
// before Kalshi's historical cutoff), the historical route. Both responses go
// to the journal before they are read. It returns ErrNoResult while the
// market is not finalized; a finalized market that is not a plain yes or no
// comes back unscored.
func (c *Client) FetchResult(ctx context.Context, ticker string) (storage.KalshiResult, error) {
	if c.journal == nil {
		return storage.KalshiResult{}, errors.New("Kalshi results require a raw capture journal")
	}
	if !validTicker(ticker) {
		return storage.KalshiResult{}, errors.New("invalid Kalshi market ticker")
	}
	source := storage.KalshiResultSourceMarkets
	raw, at, err := c.fetch(ctx, "/markets/"+url.PathEscape(ticker))
	if errors.Is(err, errNotFound) {
		source = storage.KalshiResultSourceHistorical
		raw, at, err = c.fetch(ctx, "/historical/markets/"+url.PathEscape(ticker))
	}
	if err != nil {
		return storage.KalshiResult{}, err
	}
	r, err := storage.NewKalshiResult(string(raw), digest(raw), source, at)
	switch {
	case errors.Is(err, storage.ErrKalshiResultNotFinal):
		return storage.KalshiResult{}, ErrNoResult
	case err != nil:
		return storage.KalshiResult{}, fmt.Errorf("invalid Kalshi market response for %s", ticker)
	case r.MarketTicker != ticker:
		return storage.KalshiResult{}, fmt.Errorf("Kalshi answered %s for %s", r.MarketTicker, ticker)
	}
	return r, nil
}

// RecordResult reads one market's official result and stores it. It reports
// whether the result was new.
func (c *Client) RecordResult(ctx context.Context, store ResultStore, ticker string) (storage.KalshiResult, bool, error) {
	r, err := c.FetchResult(ctx, ticker)
	if err != nil {
		return r, false, err
	}
	stored, err := store.RecordKalshiResult(ctx, r)
	return r, stored, err
}

// ResultReader reads official results of any market as of a cutoff.
type ResultReader interface {
	KalshiResultAsOf(context.Context, string, time.Time) (storage.KalshiResult, bool, error)
}

// SettleResult settles a market from the general table of official results,
// the same way Settle does from the weather table: $1 for the winner and $0
// for the loser, exactly once. An unscored result settles nothing and returns
// ErrUnscoredResult.
func (b *NotionalBook) SettleResult(ctx context.Context, store ResultReader, ticker string, at time.Time) error {
	r, ok, err := store.KalshiResultAsOf(ctx, ticker, at)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("no retained official result at cutoff")
	}
	if r.MarketTicker != ticker || r.ObservedAt.After(at) {
		return errors.New("future or foreign result leaked by source")
	}
	if !r.Scored() {
		return fmt.Errorf("%w: %s", ErrUnscoredResult, r.Reason)
	}
	return b.settle(storage.KalshiWeatherSettlement{MarketTicker: r.MarketTicker, Yes: r.Outcome == storage.KalshiOutcomeYes, SettledAt: r.SettledAt, ObservedAt: r.ObservedAt, Original: r.Original, SHA256: r.SHA256}, at)
}
