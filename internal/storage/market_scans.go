package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
)

// MaxMarketScanListing bounds one listing of recorded scans.
const MaxMarketScanListing = 500

// MaxDailyBarSpans bounds one DailyBarSpans read.
const MaxDailyBarSpans = 100000

var ErrMarketScanNotFound = errors.New("market scan not found")

// MarketScanStore records one market scan per session and reads them back.
// A session's scan is the first one recorded for it; a later one for the
// same session changes nothing and the stored scan is returned.
type MarketScanStore interface {
	RecordMarketScan(context.Context, marketscan.Scan) (marketscan.Scan, bool, error)
	MarketScan(context.Context, string) (marketscan.Scan, error)
	LatestMarketScan(context.Context) (marketscan.Scan, error)
	MarketScans(context.Context, int) ([]marketscan.Summary, error)
}

// DailyBarSpan is the first and last stored session date of one asset.
type DailyBarSpan struct {
	First string `json:"first"`
	Last  string `json:"last"`
}

func marketScanWrite(s marketscan.Scan) (marketscan.Scan, error) {
	s.ObservedAt, s.ReferenceObservedAt = dailyBarTime(s.ObservedAt), dailyBarTime(s.ReferenceObservedAt)
	return s, s.Validate()
}

func marketScanDate(date string) error {
	if _, err := time.Parse(time.DateOnly, date); err != nil || len(date) != len(time.DateOnly) {
		return fmt.Errorf("%w: a session date is YYYY-MM-DD", marketscan.ErrInvalid)
	}
	return nil
}

func marketScanLimit(limit int) error {
	if limit < 1 || limit > MaxMarketScanListing {
		return fmt.Errorf("%w: a listing takes 1–%d scans", marketscan.ErrInvalid, MaxMarketScanListing)
	}
	return nil
}

func dailyBarSpanIDs(ids []string) error {
	if len(ids) > MaxDailyBarSpans {
		return fmt.Errorf("%w: a span read takes at most %d assets", ErrInvalidDailyBar, MaxDailyBarSpans)
	}
	for _, id := range ids {
		if !dailyBarAsset.MatchString(id) {
			return fmt.Errorf("%w: asset %q", ErrInvalidDailyBar, id)
		}
	}
	return nil
}

// RecordMarketScan stores the session's scan unless one is already stored.
// It reports whether this call stored it.
func (m *Memory) RecordMarketScan(ctx context.Context, s marketscan.Scan) (marketscan.Scan, bool, error) {
	if err := ctx.Err(); err != nil {
		return marketscan.Scan{}, false, err
	}
	s, err := marketScanWrite(s)
	if err != nil {
		return marketscan.Scan{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if stored, ok := m.marketScans[s.SessionDate]; ok {
		return stored, false, nil
	}
	if m.marketScans == nil {
		m.marketScans = map[string]marketscan.Scan{}
	}
	// A copy through JSON, as the database keeps it.
	raw, err := json.Marshal(s)
	if err != nil {
		return marketscan.Scan{}, false, err
	}
	var kept marketscan.Scan
	if err := json.Unmarshal(raw, &kept); err != nil {
		return marketscan.Scan{}, false, err
	}
	m.marketScans[s.SessionDate] = kept
	return kept, true, nil
}

// MarketScan reads one session's scan.
func (m *Memory) MarketScan(ctx context.Context, date string) (marketscan.Scan, error) {
	if err := cmp.Or(ctx.Err(), marketScanDate(date)); err != nil {
		return marketscan.Scan{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.marketScans[date]
	if !ok {
		return marketscan.Scan{}, ErrMarketScanNotFound
	}
	return s, nil
}

// LatestMarketScan reads the scan of the latest session.
func (m *Memory) LatestMarketScan(ctx context.Context) (marketscan.Scan, error) {
	list, err := m.MarketScans(ctx, 1)
	if err != nil {
		return marketscan.Scan{}, err
	}
	if len(list) == 0 {
		return marketscan.Scan{}, ErrMarketScanNotFound
	}
	return m.MarketScan(ctx, list[0].SessionDate)
}

// MarketScans lists recorded scans without their lists, latest session first.
func (m *Memory) MarketScans(ctx context.Context, limit int) ([]marketscan.Summary, error) {
	if err := cmp.Or(ctx.Err(), marketScanLimit(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []marketscan.Summary{}
	for _, s := range m.marketScans {
		out = append(out, s.Summary())
	}
	slices.SortFunc(out, func(a, b marketscan.Summary) int { return cmp.Compare(b.SessionDate, a.SessionDate) })
	return out[:min(len(out), limit)], nil
}

// DailyBarSpans returns the first and last stored bar date of each listed
// asset. An asset with no stored bar is absent from the result.
func (m *Memory) DailyBarSpans(ctx context.Context, ids []string) (map[string]DailyBarSpan, error) {
	if err := cmp.Or(ctx.Err(), dailyBarSpanIDs(ids)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]DailyBarSpan{}
	for _, id := range ids {
		for date := range m.dailyBars[id] {
			span, ok := out[id]
			if !ok || date < span.First {
				span.First = date
			}
			span.Last = max(span.Last, date)
			out[id] = span
		}
	}
	return out, nil
}

// RecordMarketScan stores the session's scan unless one is already stored.
// See Memory.
func (p *Postgres) RecordMarketScan(ctx context.Context, s marketscan.Scan) (marketscan.Scan, bool, error) {
	s, err := marketScanWrite(s)
	if err != nil {
		return marketscan.Scan{}, false, err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return marketscan.Scan{}, false, err
	}
	tag, err := p.pool.Exec(ctx, "INSERT INTO mantik_market_scans(session_date,observed_at,payload) VALUES($1::date,$2,$3) ON CONFLICT (session_date) DO NOTHING", s.SessionDate, s.ObservedAt, raw)
	if err != nil {
		return marketscan.Scan{}, false, err
	}
	stored, err := p.MarketScan(ctx, s.SessionDate)
	return stored, err == nil && tag.RowsAffected() == 1, err
}

func readMarketScan(row pgx.Row) (marketscan.Scan, error) {
	var raw []byte
	var s marketscan.Scan
	if err := row.Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return s, ErrMarketScanNotFound
	} else if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

// MarketScan reads one session's scan.
func (p *Postgres) MarketScan(ctx context.Context, date string) (marketscan.Scan, error) {
	if err := marketScanDate(date); err != nil {
		return marketscan.Scan{}, err
	}
	return readMarketScan(p.pool.QueryRow(ctx, "SELECT payload FROM mantik_market_scans WHERE session_date=$1::date", date))
}

// LatestMarketScan reads the scan of the latest session.
func (p *Postgres) LatestMarketScan(ctx context.Context) (marketscan.Scan, error) {
	return readMarketScan(p.pool.QueryRow(ctx, "SELECT payload FROM mantik_market_scans ORDER BY session_date DESC LIMIT 1"))
}

// MarketScans lists recorded scans without their lists, latest session first.
func (p *Postgres) MarketScans(ctx context.Context, limit int) ([]marketscan.Summary, error) {
	if err := marketScanLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT to_char(session_date,'YYYY-MM-DD'), observed_at, payload->'counts' FROM mantik_market_scans ORDER BY session_date DESC LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (marketscan.Summary, error) {
		var s marketscan.Summary
		var counts []byte
		if err := row.Scan(&s.SessionDate, &s.ObservedAt, &counts); err != nil {
			return s, err
		}
		s.ObservedAt = s.ObservedAt.UTC()
		return s, json.Unmarshal(counts, &s.Counts)
	})
	if out == nil {
		out = []marketscan.Summary{}
	}
	return out, err
}

// DailyBarSpans returns the first and last stored bar date of each listed
// asset, from two index lookups per asset. See Memory.
func (p *Postgres) DailyBarSpans(ctx context.Context, ids []string) (map[string]DailyBarSpan, error) {
	if err := dailyBarSpanIDs(ids); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `SELECT a.id, to_char(f.bar_date,'YYYY-MM-DD'), to_char(l.bar_date,'YYYY-MM-DD') FROM unnest($1::text[]) AS a(id)
		CROSS JOIN LATERAL (SELECT bar_date FROM mantik_daily_bars WHERE asset_id=a.id ORDER BY bar_date LIMIT 1) f
		CROSS JOIN LATERAL (SELECT bar_date FROM mantik_daily_bars WHERE asset_id=a.id ORDER BY bar_date DESC LIMIT 1) l`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DailyBarSpan{}
	for rows.Next() {
		var id string
		var span DailyBarSpan
		if err := rows.Scan(&id, &span.First, &span.Last); err != nil {
			return nil, err
		}
		out[id] = span
	}
	return out, rows.Err()
}
