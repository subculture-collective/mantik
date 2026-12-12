package storage

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// LatestCloseDays is how far before the newest stored session a stock's latest
// bar may be and still be listed. A stock with no bar in that time has stopped
// trading or left the market.
const LatestCloseDays = 14

// LatestClose is one stock's latest stored session and the one before it, as
// traded: neither close is adjusted for splits or distributions.
type LatestClose struct {
	AssetID       string `json:"asset_id"`
	Symbol        string `json:"symbol"`
	Date          string `json:"date"`
	Close         string `json:"close"`
	Volume        int64  `json:"volume"`
	PreviousDate  string `json:"previous_date,omitempty"`
	PreviousClose string `json:"previous_close,omitempty"`
}

// LatestCloseStore lists every stock's latest stored close.
type LatestCloseStore interface {
	LatestDailyCloses(context.Context, time.Time) ([]LatestClose, error)
}

// LatestDailyCloses lists, in symbol order, each stock with a bar in the
// LatestCloseDays up to the newest stored session, as a reader at asOf could
// know them: the latest revision of each date available by then.
func (m *Memory) LatestDailyCloses(ctx context.Context, asOf time.Time) ([]LatestClose, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	known := map[string][]DailyBar{} // each asset's bars, newest first
	newest := ""
	for id, dates := range m.dailyBars {
		for _, revisions := range dates {
			for i := len(revisions) - 1; i >= 0; i-- {
				if !revisions[i].AvailableAt.After(asOf) {
					known[id] = append(known[id], revisions[i])
					newest = max(newest, revisions[i].Date)
					break
				}
			}
		}
	}
	out := []LatestClose{}
	if newest == "" {
		return out, nil
	}
	day, _ := time.Parse(time.DateOnly, newest)
	from := day.AddDate(0, 0, -LatestCloseDays).Format(time.DateOnly)
	for id, bars := range known {
		bars = slices.DeleteFunc(bars, func(b DailyBar) bool { return b.Date <= from })
		if len(bars) == 0 {
			continue
		}
		slices.SortFunc(bars, func(a, b DailyBar) int { return cmp.Compare(b.Date, a.Date) })
		c := LatestClose{AssetID: id, Symbol: bars[0].Symbol, Date: bars[0].Date, Close: bars[0].Close, Volume: bars[0].Volume}
		if len(bars) > 1 {
			c.PreviousDate, c.PreviousClose = bars[1].Date, bars[1].Close
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b LatestClose) int {
		return cmp.Or(cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.AssetID, b.AssetID))
	})
	return out, nil
}

// LatestDailyCloses reads the whole market in one query. See Memory.
func (p *Postgres) LatestDailyCloses(ctx context.Context, asOf time.Time) ([]LatestClose, error) {
	rows, err := p.pool.Query(ctx, `WITH bars AS (
			SELECT DISTINCT ON (asset_id, bar_date) asset_id, symbol, bar_date, close_price, volume FROM mantik_daily_bars
			WHERE available_at <= $1 AND bar_date > (SELECT max(bar_date) FROM mantik_daily_bars WHERE available_at <= $1) - $2::int
			ORDER BY asset_id, bar_date, revision DESC),
		ranked AS (SELECT *, row_number() OVER (PARTITION BY asset_id ORDER BY bar_date DESC) AS n FROM bars)
		SELECT a.asset_id, a.symbol, to_char(a.bar_date,'YYYY-MM-DD'), a.close_price::text, a.volume, coalesce(to_char(b.bar_date,'YYYY-MM-DD'),''), coalesce(b.close_price::text,'')
		FROM ranked a LEFT JOIN ranked b ON b.asset_id=a.asset_id AND b.n=2 WHERE a.n=1 ORDER BY a.symbol, a.asset_id`, asOf, LatestCloseDays)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LatestClose{}
	for rows.Next() {
		var c LatestClose
		if err := rows.Scan(&c.AssetID, &c.Symbol, &c.Date, &c.Close, &c.Volume, &c.PreviousDate, &c.PreviousClose); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
