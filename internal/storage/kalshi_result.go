package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Outcomes of a finalized Kalshi market. Only yes and no settle a position;
// an unscored market (voided, canceled, scalar or settled at another value)
// settles nothing.
const (
	KalshiOutcomeYes      = "yes"
	KalshiOutcomeNo       = "no"
	KalshiOutcomeUnscored = "unscored"
)

// Sources of a retained market response: the current markets route, or the
// historical route for markets that settled before Kalshi's cutoff.
const (
	KalshiResultSourceMarkets    = "markets"
	KalshiResultSourceHistorical = "historical"
)

// ErrKalshiResultNotFinal is a market response that is not a final result
// yet: the market is not finalized, or its settlement is later than the
// observation.
var ErrKalshiResultNotFinal = errors.New("Kalshi market is not finalized")

// KalshiResult is the official final result of one market, read from a
// retained single-market response. Reason says why an unscored market is
// unscored and is empty for yes and no. SettledAt is zero only when an
// unscored response has no settlement time.
type KalshiResult struct {
	MarketTicker, Outcome, Reason, Source string
	SettledAt, ObservedAt                 time.Time
	Original, SHA256                      string
}

// Scored reports whether the result settles a position.
func (r KalshiResult) Scored() bool { return r.Outcome != KalshiOutcomeUnscored }

// KalshiResultWatch asks for the result of a market Mantik holds, quotes or
// forecast. The collection worker polls it after CloseTime until Kalshi
// finalizes it.
type KalshiResultWatch struct {
	MarketTicker, Reason string
	CloseTime            time.Time
}

// classifyKalshiResult reads the outcome from a single-market response. A
// market is scored only when it is a finalized binary market with a yes or no
// result, a settlement time at or after its close, and a settlement value
// (when stated) of $1 for yes and $0 for no.
func classifyKalshiResult(original string, observedAt time.Time) (KalshiResult, error) {
	var wire struct {
		Market struct {
			Ticker          string     `json:"ticker"`
			Status          string     `json:"status"`
			MarketType      string     `json:"market_type"`
			Result          string     `json:"result"`
			CloseTime       *time.Time `json:"close_time"`
			SettledAt       *time.Time `json:"settlement_ts"`
			SettlementValue *string    `json:"settlement_value_dollars"`
		} `json:"market"`
	}
	if json.Unmarshal([]byte(original), &wire) != nil || !kalshiTicker.MatchString(wire.Market.Ticker) {
		return KalshiResult{}, ErrInvalidKalshiRecord
	}
	m := wire.Market
	if m.Status != "finalized" || (m.SettledAt != nil && m.SettledAt.After(observedAt)) {
		return KalshiResult{}, ErrKalshiResultNotFinal
	}
	r := KalshiResult{MarketTicker: m.Ticker, Outcome: KalshiOutcomeUnscored, Original: original}
	if m.SettledAt != nil {
		r.SettledAt = m.SettledAt.UTC()
	}
	switch {
	case m.MarketType != "" && m.MarketType != "binary":
		r.Reason = "market type " + m.MarketType
	case m.Result != KalshiOutcomeYes && m.Result != KalshiOutcomeNo:
		r.Reason = fmt.Sprintf("result %q", m.Result)
	case m.SettledAt == nil:
		r.Reason = "no settlement time"
	case m.CloseTime == nil || m.SettledAt.Before(*m.CloseTime):
		r.Reason = "settlement before close"
	case m.SettlementValue != nil && !binarySettlementValue(*m.SettlementValue, m.Result == KalshiOutcomeYes):
		r.Reason = "settlement value " + *m.SettlementValue
	default:
		r.Outcome = m.Result
	}
	return r, nil
}

func binarySettlementValue(text string, yes bool) bool {
	v, ok := new(big.Rat).SetString(text)
	if !ok {
		return false
	}
	if yes {
		return v.Cmp(big.NewRat(1, 1)) == 0
	}
	return v.Sign() == 0
}

// NewKalshiResult reads the official result from a retained single-market
// response. It returns ErrKalshiResultNotFinal while the market is not final.
func NewKalshiResult(original, sha256, source string, observedAt time.Time) (KalshiResult, error) {
	r, err := classifyKalshiResult(original, observedAt)
	if err != nil {
		return r, err
	}
	r.Source, r.SHA256, r.ObservedAt = source, sha256, observedAt
	return validateKalshiResult(r)
}

func validateKalshiResult(r KalshiResult) (KalshiResult, error) {
	r.ObservedAt = r.ObservedAt.UTC().Truncate(time.Microsecond)
	r.SettledAt = r.SettledAt.UTC()
	if !kalshiTicker.MatchString(r.MarketTicker) || (r.Source != KalshiResultSourceMarkets && r.Source != KalshiResultSourceHistorical) || !validKalshiHash(r.Original, r.SHA256) || !validKalshiTime(r.ObservedAt) {
		return r, ErrInvalidKalshiRecord
	}
	// The stored fields must be exactly what the retained response says.
	parsed, err := classifyKalshiResult(r.Original, r.ObservedAt)
	if err != nil || parsed.MarketTicker != r.MarketTicker || parsed.Outcome != r.Outcome || parsed.Reason != r.Reason || !parsed.SettledAt.Equal(r.SettledAt) {
		return r, ErrInvalidKalshiRecord
	}
	return r, nil
}

func sameKalshiResult(a, b KalshiResult) bool {
	return a.MarketTicker == b.MarketTicker && a.Outcome == b.Outcome && a.Reason == b.Reason && a.Source == b.Source && a.SettledAt.Equal(b.SettledAt) && a.ObservedAt.Equal(b.ObservedAt) && a.Original == b.Original && a.SHA256 == b.SHA256
}

// kalshiResultConflict reports a later final observation whose outcome
// differs from the stored one. An agreeing later observation is a no-op:
// the first final observation is kept.
func kalshiResultConflict(old, v KalshiResult) error {
	if old.Outcome != v.Outcome || !old.SettledAt.Equal(v.SettledAt) {
		return fmt.Errorf("%w: conflicting official result", ErrInvalidKalshiRecord)
	}
	return nil
}

func validateKalshiResultWatches(watches []KalshiResultWatch) ([]KalshiResultWatch, error) {
	out := make([]KalshiResultWatch, len(watches))
	for i, w := range watches {
		w.CloseTime = w.CloseTime.UTC().Truncate(time.Microsecond)
		if !kalshiTicker.MatchString(w.MarketTicker) || !slices.Contains([]string{"position", "intent", "forecast"}, w.Reason) || w.CloseTime.IsZero() {
			return nil, ErrInvalidKalshiRecord
		}
		out[i] = w
	}
	return out, nil
}

func validPendingWindow(from, to time.Time, limit int) bool {
	return !from.IsZero() && from.Before(to) && limit > 0
}

// RecordKalshiResult keeps the first final observation of a market. It
// reports whether the call stored it; a later agreeing observation stores
// nothing, and a disagreeing one is refused.
func (m *Memory) RecordKalshiResult(ctx context.Context, r KalshiResult) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r, err := validateKalshiResult(r)
	if err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.kalshi.results[r.MarketTicker]; ok {
		return false, kalshiResultConflict(old, r)
	}
	if m.kalshi.results == nil {
		m.kalshi.results = map[string]KalshiResult{}
	}
	m.kalshi.results[r.MarketTicker] = r
	return true, nil
}

// KalshiResultAsOf returns the market's official result if it was observed
// by at.
func (m *Memory) KalshiResultAsOf(ctx context.Context, ticker string, at time.Time) (KalshiResult, bool, error) {
	if err := ctx.Err(); err != nil {
		return KalshiResult{}, false, err
	}
	if !kalshiTicker.MatchString(ticker) || at.IsZero() {
		return KalshiResult{}, false, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.kalshi.results[ticker]
	if !ok || r.ObservedAt.After(at) {
		return KalshiResult{}, false, nil
	}
	return r, true, nil
}

// WatchKalshiResults records markets whose result Mantik waits for and
// returns how many were new.
func (m *Memory) WatchKalshiResults(ctx context.Context, watches []KalshiResultWatch) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	watches, err := validateKalshiResultWatches(watches)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	added := 0
	for _, w := range watches {
		if !slices.ContainsFunc(m.kalshi.watches, func(old KalshiResultWatch) bool {
			return old.MarketTicker == w.MarketTicker && old.Reason == w.Reason && old.CloseTime.Equal(w.CloseTime)
		}) {
			m.kalshi.watches = append(m.kalshi.watches, w)
			added++
		}
	}
	return added, nil
}

// KalshiResultsPending lists up to limit markets that closed after from and
// by to, are watched, and have no stored result, earliest close first. The
// memory store has no weather forecasts, so it lists watches only.
func (m *Memory) KalshiResultsPending(ctx context.Context, from, to time.Time, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validPendingWindow(from, to, limit) {
		return nil, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	first := map[string]time.Time{}
	for _, w := range m.kalshi.watches {
		if _, done := m.kalshi.results[w.MarketTicker]; done || !w.CloseTime.After(from) || w.CloseTime.After(to) {
			continue
		}
		if at, ok := first[w.MarketTicker]; !ok || w.CloseTime.Before(at) {
			first[w.MarketTicker] = w.CloseTime
		}
	}
	out := make([]string, 0, len(first))
	for ticker := range first {
		out = append(out, ticker)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := first[out[i]], first[out[j]]
		if !a.Equal(b) {
			return a.Before(b)
		}
		return out[i] < out[j]
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (p *Postgres) RecordKalshiResult(ctx context.Context, r KalshiResult) (bool, error) {
	r, err := validateKalshiResult(r)
	if err != nil {
		return false, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_results',0))"); err != nil {
		return false, err
	}
	old, ok, err := scanKalshiResult(tx.QueryRow(ctx, "SELECT "+kalshiResultColumns+" FROM mantik_kalshi_results WHERE market_ticker=$1", r.MarketTicker))
	if err != nil {
		return false, err
	}
	if ok {
		return false, kalshiResultConflict(old, r)
	}
	var settled *time.Time
	if !r.SettledAt.IsZero() {
		settled = &r.SettledAt
	}
	tag, err := tx.Exec(ctx, "INSERT INTO mantik_kalshi_results(market_ticker,observed_at,outcome,reason,settled_at,source,original,sha256) SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE $2<=clock_timestamp()", r.MarketTicker, r.ObservedAt, r.Outcome, r.Reason, settled, r.Source, r.Original, r.SHA256)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		return false, fmt.Errorf("%w: result observed in the future", ErrInvalidKalshiRecord)
	}
	return true, tx.Commit(ctx)
}

const kalshiResultColumns = "market_ticker,observed_at,outcome,reason,settled_at,source,original,sha256"

func scanKalshiResult(row pgx.Row) (KalshiResult, bool, error) {
	var r KalshiResult
	var settled *time.Time
	err := row.Scan(&r.MarketTicker, &r.ObservedAt, &r.Outcome, &r.Reason, &settled, &r.Source, &r.Original, &r.SHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return KalshiResult{}, false, nil
	}
	if err != nil {
		return KalshiResult{}, false, err
	}
	r.ObservedAt = r.ObservedAt.UTC()
	if settled != nil {
		r.SettledAt = settled.UTC()
	}
	return r, true, nil
}

// KalshiResultAsOf returns the market's official result if it was observed
// and recorded by at.
func (p *Postgres) KalshiResultAsOf(ctx context.Context, ticker string, at time.Time) (KalshiResult, bool, error) {
	if !kalshiTicker.MatchString(ticker) || at.IsZero() {
		return KalshiResult{}, false, ErrInvalidKalshiRecord
	}
	return scanKalshiResult(p.pool.QueryRow(ctx, "SELECT "+kalshiResultColumns+" FROM mantik_kalshi_results WHERE market_ticker=$1 AND observed_at<=$2 AND recorded_at<=$2", ticker, at.UTC()))
}

func (p *Postgres) WatchKalshiResults(ctx context.Context, watches []KalshiResultWatch) (int, error) {
	watches, err := validateKalshiResultWatches(watches)
	if err != nil {
		return 0, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	added := 0
	for _, w := range watches {
		tag, err := tx.Exec(ctx, "INSERT INTO mantik_kalshi_result_watches(market_ticker,reason,close_time) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", w.MarketTicker, w.Reason, w.CloseTime)
		if err != nil {
			return 0, err
		}
		added += int(tag.RowsAffected())
	}
	return added, tx.Commit(ctx)
}

// KalshiResultsPending lists up to limit markets that closed after from and
// by to and have no stored result: watched markets and markets with a
// weather forecast, earliest close first.
func (p *Postgres) KalshiResultsPending(ctx context.Context, from, to time.Time, limit int) ([]string, error) {
	if !validPendingWindow(from, to, limit) {
		return nil, ErrInvalidKalshiRecord
	}
	return p.kalshiTickers(ctx, `SELECT market_ticker FROM (
SELECT market_ticker, close_time FROM mantik_kalshi_result_watches
UNION ALL SELECT market_ticker, close_time FROM mantik_kalshi_weather_predictions) w
WHERE close_time>$1 AND close_time<=$2 AND NOT EXISTS (SELECT 1 FROM mantik_kalshi_results r WHERE r.market_ticker=w.market_ticker)
GROUP BY market_ticker ORDER BY min(close_time), market_ticker LIMIT $3`, from, to, limit)
}
