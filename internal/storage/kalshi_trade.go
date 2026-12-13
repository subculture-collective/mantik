package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// KalshiTrade is one public trade print, keyed by Kalshi's trade ID. Prices
// and count are the decimal strings Kalshi sends (yes_price_dollars,
// no_price_dollars, count_fp). TakerSide is yes or no. Original is the
// print's own JSON object as it appeared in the response; PageSHA256 is the
// SHA-256 of the whole response, which the raw capture journal keeps.
// ObservedAt is when that response was read. SeriesTicker is the series the
// collection read the market under.
type KalshiTrade struct {
	TradeID, MarketTicker, SeriesTicker string
	YesPrice, NoPrice, Count, TakerSide string
	CreatedAt                           time.Time
	Original, PageSHA256                string
	ObservedAt                          time.Time
}

// KalshiTradeReceipt counts what a record call stored or found already stored.
type KalshiTradeReceipt struct{ Trades, Unchanged int }

var (
	kalshiTradeID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	kalshiDecimal  = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,12})?$`)
	kalshiSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// parseKalshiTrade reads the stored fields from one trade object.
func parseKalshiTrade(original string) (KalshiTrade, error) {
	var wire struct {
		TradeID   string `json:"trade_id"`
		Ticker    string `json:"ticker"`
		Created   string `json:"created_time"`
		YesPrice  string `json:"yes_price_dollars"`
		NoPrice   string `json:"no_price_dollars"`
		Count     string `json:"count_fp"`
		TakerSide string `json:"taker_side"`
	}
	if json.Unmarshal([]byte(original), &wire) != nil {
		return KalshiTrade{}, ErrInvalidKalshiRecord
	}
	created, err := time.Parse(time.RFC3339Nano, wire.Created)
	if err != nil {
		return KalshiTrade{}, ErrInvalidKalshiRecord
	}
	return KalshiTrade{TradeID: wire.TradeID, MarketTicker: wire.Ticker, YesPrice: wire.YesPrice, NoPrice: wire.NoPrice, Count: wire.Count, TakerSide: wire.TakerSide, CreatedAt: created.UTC().Truncate(time.Microsecond), Original: original}, nil
}

// NewKalshiTrade reads the stored fields from one trade object of a
// /markets/trades response. The result always matches its original, which
// is what the record calls check.
func NewKalshiTrade(original, series, pageSHA256 string, observedAt time.Time) (KalshiTrade, error) {
	v, err := parseKalshiTrade(original)
	if err != nil {
		return v, err
	}
	v.SeriesTicker, v.PageSHA256, v.ObservedAt = series, pageSHA256, observedAt
	return validateKalshiTrade(v)
}

func validateKalshiTrade(v KalshiTrade) (KalshiTrade, error) {
	v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
	v.ObservedAt = v.ObservedAt.UTC().Truncate(time.Microsecond)
	if !kalshiTradeID.MatchString(v.TradeID) || !kalshiTicker.MatchString(v.MarketTicker) || !kalshiTicker.MatchString(v.SeriesTicker) || !kalshiDecimal.MatchString(v.YesPrice) || !kalshiDecimal.MatchString(v.NoPrice) || !kalshiDecimal.MatchString(v.Count) || (v.TakerSide != "yes" && v.TakerSide != "no") || !validKalshiTime(v.CreatedAt) || !validKalshiTime(v.ObservedAt) || !kalshiSHA256Re.MatchString(v.PageSHA256) {
		return v, ErrInvalidKalshiRecord
	}
	parsed, err := parseKalshiTrade(v.Original)
	if err != nil || parsed.TradeID != v.TradeID || parsed.MarketTicker != v.MarketTicker || parsed.YesPrice != v.YesPrice || parsed.NoPrice != v.NoPrice || parsed.Count != v.Count || parsed.TakerSide != v.TakerSide || !parsed.CreatedAt.Equal(v.CreatedAt) {
		return v, ErrInvalidKalshiRecord
	}
	return v, nil
}

// samePrint reports whether two records describe the same print. The
// response, page and observation clock of a later read are not compared:
// a rerun over the same window reads the same print again.
func samePrint(a, b KalshiTrade) bool {
	return a.TradeID == b.TradeID && a.MarketTicker == b.MarketTicker && a.SeriesTicker == b.SeriesTicker && a.YesPrice == b.YesPrice && a.NoPrice == b.NoPrice && a.Count == b.Count && a.TakerSide == b.TakerSide && a.CreatedAt.Equal(b.CreatedAt)
}

var errConflictingTrade = fmt.Errorf("%w: conflicting trade print", ErrInvalidKalshiRecord)

// validateKalshiTrades validates a batch and drops repeats of a print within
// it, keeping the first.
func validateKalshiTrades(trades []KalshiTrade) ([]KalshiTrade, error) {
	out := make([]KalshiTrade, 0, len(trades))
	seen := map[string]KalshiTrade{}
	for _, v := range trades {
		v, err := validateKalshiTrade(v)
		if err != nil {
			return nil, err
		}
		if old, ok := seen[v.TradeID]; ok {
			if !samePrint(old, v) {
				return nil, errConflictingTrade
			}
			continue
		}
		seen[v.TradeID] = v
		out = append(out, v)
	}
	return out, nil
}

func validTradeWindow(ticker string, from, to time.Time) bool {
	return kalshiTicker.MatchString(ticker) && !from.IsZero() && !to.IsZero() && from.Before(to)
}

func sortTrades(out []KalshiTrade) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].TradeID < out[j].TradeID
	})
}

// RecordKalshiTrades retains trade prints. A print already stored with the
// same fields is counted as unchanged; a changed print at a stored trade ID
// is refused and stores nothing from the batch.
func (m *Memory) RecordKalshiTrades(ctx context.Context, trades []KalshiTrade) (KalshiTradeReceipt, error) {
	if err := ctx.Err(); err != nil {
		return KalshiTradeReceipt{}, err
	}
	trades, err := validateKalshiTrades(trades)
	if err != nil {
		return KalshiTradeReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.kalshi.trades == nil {
		m.kalshi.trades = map[string]KalshiTrade{}
	}
	for _, v := range trades {
		if old, ok := m.kalshi.trades[v.TradeID]; ok && !samePrint(old, v) {
			return KalshiTradeReceipt{}, errConflictingTrade
		}
	}
	r := KalshiTradeReceipt{}
	for _, v := range trades {
		if _, ok := m.kalshi.trades[v.TradeID]; ok {
			r.Unchanged++
			continue
		}
		m.kalshi.trades[v.TradeID] = v
		r.Trades++
	}
	return r, nil
}

// KalshiTrades returns the market's prints made at or after from and before
// to, ordered by time and trade ID.
func (m *Memory) KalshiTrades(ctx context.Context, ticker string, from, to time.Time) ([]KalshiTrade, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validTradeWindow(ticker, from, to) {
		return nil, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []KalshiTrade{}
	for _, v := range m.kalshi.trades {
		if v.MarketTicker == ticker && !v.CreatedAt.Before(from) && v.CreatedAt.Before(to) {
			out = append(out, v)
		}
	}
	sortTrades(out)
	return out, nil
}

// LatestKalshiTrade returns the market's newest stored print. The bool is
// false when none is stored.
func (m *Memory) LatestKalshiTrade(ctx context.Context, ticker string) (KalshiTrade, bool, error) {
	if err := ctx.Err(); err != nil {
		return KalshiTrade{}, false, err
	}
	if !kalshiTicker.MatchString(ticker) {
		return KalshiTrade{}, false, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var best KalshiTrade
	found := false
	for _, v := range m.kalshi.trades {
		if v.MarketTicker == ticker && (!found || v.CreatedAt.After(best.CreatedAt) || (v.CreatedAt.Equal(best.CreatedAt) && v.TradeID > best.TradeID)) {
			best, found = v, true
		}
	}
	return best, found, nil
}

// KalshiTradeMarkets returns, in ticker order, the markets of the series with
// a stored print made at or after since.
func (m *Memory) KalshiTradeMarkets(ctx context.Context, series string, since time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !kalshiTicker.MatchString(series) || since.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	set := map[string]bool{}
	for _, v := range m.kalshi.trades {
		if v.SeriesTicker == series && !v.CreatedAt.Before(since) {
			set[v.MarketTicker] = true
		}
	}
	out := make([]string, 0, len(set))
	for ticker := range set {
		out = append(out, ticker)
	}
	sort.Strings(out)
	return out, nil
}

const kalshiTradeColumns = "trade_id,market_ticker,series_ticker,created_at,yes_price,no_price,count,taker_side,original,page_sha256,observed_at"

func scanKalshiTrade(row pgx.Row) (KalshiTrade, error) {
	var v KalshiTrade
	err := row.Scan(&v.TradeID, &v.MarketTicker, &v.SeriesTicker, &v.CreatedAt, &v.YesPrice, &v.NoPrice, &v.Count, &v.TakerSide, &v.Original, &v.PageSHA256, &v.ObservedAt)
	v.CreatedAt, v.ObservedAt = v.CreatedAt.UTC(), v.ObservedAt.UTC()
	return v, err
}

func (p *Postgres) RecordKalshiTrades(ctx context.Context, trades []KalshiTrade) (KalshiTradeReceipt, error) {
	trades, err := validateKalshiTrades(trades)
	if err != nil || len(trades) == 0 {
		return KalshiTradeReceipt{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return KalshiTradeReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_data',0))"); err != nil {
		return KalshiTradeReceipt{}, err
	}
	ids := make([]string, len(trades))
	for i, v := range trades {
		ids[i] = v.TradeID
	}
	rows, err := tx.Query(ctx, "SELECT "+kalshiTradeColumns+" FROM mantik_kalshi_trades WHERE trade_id=ANY($1)", ids)
	if err != nil {
		return KalshiTradeReceipt{}, err
	}
	stored := map[string]KalshiTrade{}
	for rows.Next() {
		v, err := scanKalshiTrade(rows)
		if err != nil {
			rows.Close()
			return KalshiTradeReceipt{}, err
		}
		stored[v.TradeID] = v
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return KalshiTradeReceipt{}, err
	}
	r := KalshiTradeReceipt{}
	fresh := make([][]any, 0, len(trades))
	for _, v := range trades {
		if old, ok := stored[v.TradeID]; ok {
			if !samePrint(old, v) {
				return KalshiTradeReceipt{}, errConflictingTrade
			}
			r.Unchanged++
			continue
		}
		fresh = append(fresh, []any{v.TradeID, v.MarketTicker, v.SeriesTicker, v.CreatedAt, v.YesPrice, v.NoPrice, v.Count, v.TakerSide, v.Original, v.PageSHA256, v.ObservedAt})
	}
	if len(fresh) > 0 {
		n, err := tx.CopyFrom(ctx, pgx.Identifier{"mantik_kalshi_trades"}, []string{"trade_id", "market_ticker", "series_ticker", "created_at", "yes_price", "no_price", "count", "taker_side", "original", "page_sha256", "observed_at"}, pgx.CopyFromRows(fresh))
		if err != nil {
			return KalshiTradeReceipt{}, err
		}
		r.Trades = int(n)
	}
	return r, tx.Commit(ctx)
}

func (p *Postgres) KalshiTrades(ctx context.Context, ticker string, from, to time.Time) ([]KalshiTrade, error) {
	if !validTradeWindow(ticker, from, to) {
		return nil, ErrInvalidKalshiRecord
	}
	rows, err := p.pool.Query(ctx, "SELECT "+kalshiTradeColumns+" FROM mantik_kalshi_trades WHERE market_ticker=$1 AND created_at>=$2 AND created_at<$3 ORDER BY created_at,trade_id", ticker, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiTrade{}
	for rows.Next() {
		v, err := scanKalshiTrade(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) LatestKalshiTrade(ctx context.Context, ticker string) (KalshiTrade, bool, error) {
	if !kalshiTicker.MatchString(ticker) {
		return KalshiTrade{}, false, ErrInvalidKalshiRecord
	}
	v, err := scanKalshiTrade(p.pool.QueryRow(ctx, "SELECT "+kalshiTradeColumns+" FROM mantik_kalshi_trades WHERE market_ticker=$1 ORDER BY created_at DESC,trade_id DESC LIMIT 1", ticker))
	if errors.Is(err, pgx.ErrNoRows) {
		return KalshiTrade{}, false, nil
	}
	if err != nil {
		return KalshiTrade{}, false, err
	}
	return v, true, nil
}

func (p *Postgres) KalshiTradeMarkets(ctx context.Context, series string, since time.Time) ([]string, error) {
	if !kalshiTicker.MatchString(series) || since.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	rows, err := p.pool.Query(ctx, "SELECT DISTINCT market_ticker FROM mantik_kalshi_trades WHERE series_ticker=$1 AND created_at>=$2 ORDER BY market_ticker", series, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var ticker string
		if err = rows.Scan(&ticker); err != nil {
			return nil, err
		}
		out = append(out, ticker)
	}
	return out, rows.Err()
}
