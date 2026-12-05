package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"github.com/jackc/pgx/v5"
)

// MaxTiingoResponseBytes bounds one retained Tiingo response body.
const MaxTiingoResponseBytes = 8 << 20

// TiingoSecondSourceFrom is the first date a second close source covers:
// DoltHub's prices start on 2011-01-03. Rows dated before it are labelled
// single-source; the owner accepted Tiingo alone for them on 2026-12-05.
const TiingoSecondSourceFrom = "2011-01-03"

var (
	ErrInvalidTiingoRow = errors.New("invalid Tiingo row")
	// ErrTiingoRowOrder refuses a correction whose response was not received
	// after the revision it replaces, which would change earlier reads.
	ErrTiingoRowOrder = errors.New("Tiingo row correction is not later than its predecessor")
	// ErrTiingoConflict refuses a body already retained for another ticker.
	ErrTiingoConflict = errors.New("Tiingo response identity conflict")

	// A request URL is retained and printed, so it must never carry a token.
	tiingoSecret = regexp.MustCompile(`(?i)(token|api_?key|secret|password)=`)
)

// TiingoResponse is one fetched Tiingo end-of-day response, kept byte for byte
// with its SHA-256. RequestURL is the GET that produced it; the token travels
// in a header and is never part of it.
type TiingoResponse struct {
	Ticker     string    `json:"ticker"`
	RequestURL string    `json:"request_url"`
	ReceivedAt time.Time `json:"received_at"`
	Body       []byte    `json:"body"`
	SHA256     string    `json:"sha256"`
}

// TiingoDaily is one raw Tiingo end-of-day row for one asset and session date.
// Prices, DivCash and SplitFactor are exact decimal text. DivCash is the cash
// dividend going ex on Date (0 when none) and SplitFactor the split ratio
// effective on Date (1 when none). The store assigns Revision and
// SingleSource and fills ResponseSHA256 and ReceivedAt from the response.
type TiingoDaily struct {
	AssetID        string    `json:"asset_id"`
	Symbol         string    `json:"symbol"`
	Date           string    `json:"date"`
	Open           string    `json:"open"`
	High           string    `json:"high"`
	Low            string    `json:"low"`
	Close          string    `json:"close"`
	Volume         int64     `json:"volume"`
	DivCash        string    `json:"div_cash"`
	SplitFactor    string    `json:"split_factor"`
	SingleSource   bool      `json:"single_source"`
	Revision       int       `json:"revision"`
	ResponseSHA256 string    `json:"response_sha256"`
	ReceivedAt     time.Time `json:"received_at"`
}

// TiingoReceipt counts what one retention did. Duplicate means the exact body
// was already retained, so nothing was written.
type TiingoReceipt struct {
	ResponseSHA256 string `json:"response_sha256"`
	Duplicate      bool   `json:"duplicate"`
	Inserted       int    `json:"inserted"`
	Corrected      int    `json:"corrected"`
	Unchanged      int    `json:"unchanged"`
}

// TiingoStore retains Tiingo responses with their rows and reads them as of a
// clock.
type TiingoStore interface {
	RetainTiingoDaily(context.Context, TiingoResponse, []TiingoDaily) (TiingoReceipt, error)
	TiingoDailyAsOf(context.Context, string, time.Time) ([]TiingoDaily, error)
}

func (r TiingoDaily) sameValues(o TiingoDaily) bool {
	return r.Symbol == o.Symbol && r.Open == o.Open && r.High == o.High && r.Low == o.Low && r.Close == o.Close &&
		r.Volume == o.Volume && r.DivCash == o.DivCash && r.SplitFactor == o.SplitFactor
}

func (r TiingoResponse) check() (TiingoResponse, error) {
	r.Body = slices.Clone(r.Body)
	r.ReceivedAt = dailyBarTime(r.ReceivedAt)
	if !dailyBarSymbol.MatchString(r.Ticker) || r.RequestURL == "" || len(r.RequestURL) > 2048 || !utf8.ValidString(r.RequestURL) ||
		strings.ContainsFunc(r.RequestURL, unicode.IsControl) || tiingoSecret.MatchString(r.RequestURL) || r.ReceivedAt.IsZero() ||
		len(r.Body) < 1 || len(r.Body) > MaxTiingoResponseBytes || r.SHA256 != workerplan.Digest(r.Body) {
		return r, fmt.Errorf("%w: response", ErrInvalidTiingoRow)
	}
	return r, nil
}

// tiingoWrite validates one retention and returns its rows in asset and date
// order, bound to the response and labelled.
func tiingoWrite(resp TiingoResponse, rows []TiingoDaily) (TiingoResponse, []TiingoDaily, error) {
	resp, err := resp.check()
	if err != nil {
		return resp, nil, err
	}
	if len(rows) > MaxDailyBarWrite {
		return resp, nil, fmt.Errorf("%w: a write takes at most %d rows", ErrInvalidTiingoRow, MaxDailyBarWrite)
	}
	out := slices.Clone(rows)
	for i := range out {
		r := &out[i]
		day, err := time.Parse(time.DateOnly, r.Date)
		ok := err == nil && day.Year() >= 1900 && dailyBarAsset.MatchString(r.AssetID) && r.Symbol == resp.Ticker && r.Volume >= 0 &&
			r.Revision == 0 && (r.ResponseSHA256 == "" || r.ResponseSHA256 == resp.SHA256)
		for _, p := range []*string{&r.Open, &r.High, &r.Low, &r.Close, &r.SplitFactor} {
			var valid bool
			*p, valid = dailyBarPrice(*p, true)
			ok = ok && valid
		}
		var valid bool
		r.DivCash, valid = dailyBarPrice(r.DivCash, false)
		if !ok || !valid {
			return resp, nil, fmt.Errorf("%w: row %d", ErrInvalidTiingoRow, i)
		}
		r.ResponseSHA256, r.ReceivedAt, r.SingleSource = resp.SHA256, resp.ReceivedAt, r.Date < TiingoSecondSourceFrom
	}
	slices.SortStableFunc(out, func(a, b TiingoDaily) int {
		return cmp.Or(cmp.Compare(a.AssetID, b.AssetID), cmp.Compare(a.Date, b.Date))
	})
	for i := 1; i < len(out); i++ {
		if out[i].AssetID == out[i-1].AssetID && out[i].Date == out[i-1].Date {
			return resp, nil, fmt.Errorf("%w: %s repeats %s", ErrInvalidTiingoRow, out[i].AssetID, out[i].Date)
		}
	}
	return resp, out, nil
}

// tiingoStep decides what a retention does with one row given the latest
// stored revision for its asset and date, if any.
func tiingoStep(r *TiingoDaily, latest *TiingoDaily, receipt *TiingoReceipt) (bool, error) {
	switch {
	case latest == nil:
		r.Revision = 1
		receipt.Inserted++
	case latest.sameValues(*r):
		receipt.Unchanged++
		return false, nil
	case !r.ReceivedAt.After(latest.ReceivedAt):
		return false, fmt.Errorf("%w: %s %s", ErrTiingoRowOrder, r.AssetID, r.Date)
	default:
		r.Revision = latest.Revision + 1
		receipt.Corrected++
	}
	return true, nil
}

func tiingoRead(assetID string, asOf time.Time) (time.Time, error) {
	if !dailyBarAsset.MatchString(assetID) || asOf.IsZero() {
		return asOf, fmt.Errorf("%w: a read needs an asset and a clock", ErrInvalidTiingoRow)
	}
	return dailyBarTime(asOf), nil
}

// RetainTiingoDaily keeps one response and the rows parsed from it, all or
// none. A row whose values match the latest stored revision changes nothing; a
// different value is the next revision. A body already retained for the same
// ticker is a duplicate and writes nothing: the earlier receipt stays the
// proof of when it was known.
func (m *Memory) RetainTiingoDaily(ctx context.Context, resp TiingoResponse, rows []TiingoDaily) (TiingoReceipt, error) {
	if err := ctx.Err(); err != nil {
		return TiingoReceipt{}, err
	}
	resp, rows, err := tiingoWrite(resp, rows)
	if err != nil {
		return TiingoReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	receipt := TiingoReceipt{ResponseSHA256: resp.SHA256}
	if old, ok := m.tiingoResponses[resp.SHA256]; ok {
		if old.Ticker != resp.Ticker {
			return TiingoReceipt{}, ErrTiingoConflict
		}
		receipt.Duplicate, receipt.Unchanged = true, len(rows)
		return receipt, nil
	}
	var add []TiingoDaily
	for i := range rows {
		var latest *TiingoDaily
		if revisions := m.tiingoDaily[rows[i].AssetID][rows[i].Date]; len(revisions) > 0 {
			latest = &revisions[len(revisions)-1]
		}
		write, err := tiingoStep(&rows[i], latest, &receipt)
		if err != nil {
			return TiingoReceipt{}, err
		}
		if write {
			add = append(add, rows[i])
		}
	}
	if m.tiingoResponses == nil {
		m.tiingoResponses, m.tiingoDaily = map[string]TiingoResponse{}, map[string]map[string][]TiingoDaily{}
	}
	m.tiingoResponses[resp.SHA256] = resp
	for _, r := range add {
		if m.tiingoDaily[r.AssetID] == nil {
			m.tiingoDaily[r.AssetID] = map[string][]TiingoDaily{}
		}
		m.tiingoDaily[r.AssetID][r.Date] = append(m.tiingoDaily[r.AssetID][r.Date], r)
	}
	return receipt, nil
}

// TiingoDailyAsOf returns one asset's rows in date order as retained at asOf:
// for each date, the latest revision whose response was received at or before
// asOf. A row received after asOf is never returned.
func (m *Memory) TiingoDailyAsOf(ctx context.Context, assetID string, asOf time.Time) ([]TiingoDaily, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	asOf, err := tiingoRead(assetID, asOf)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []TiingoDaily{}
	for _, revisions := range m.tiingoDaily[assetID] {
		for i := len(revisions) - 1; i >= 0; i-- {
			if !revisions[i].ReceivedAt.After(asOf) {
				out = append(out, revisions[i])
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b TiingoDaily) int { return cmp.Compare(a.Date, b.Date) })
	return out, nil
}

const tiingoColumns = `r.asset_id,r.symbol,to_char(r.session_date,'YYYY-MM-DD'),r.open::text,r.high::text,r.low::text,r.close::text,r.volume,r.div_cash::text,r.split_factor::text,r.single_source,r.revision,r.response_sha256,s.received_at`

func scanTiingo(rows pgx.Rows) ([]TiingoDaily, error) {
	defer rows.Close()
	out := []TiingoDaily{}
	for rows.Next() {
		var r TiingoDaily
		if err := rows.Scan(&r.AssetID, &r.Symbol, &r.Date, &r.Open, &r.High, &r.Low, &r.Close, &r.Volume, &r.DivCash, &r.SplitFactor, &r.SingleSource, &r.Revision, &r.ResponseSHA256, &r.ReceivedAt); err != nil {
			return nil, err
		}
		r.ReceivedAt = r.ReceivedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// RetainTiingoDaily keeps one response and its rows in one transaction. See
// Memory.
func (p *Postgres) RetainTiingoDaily(ctx context.Context, resp TiingoResponse, rows []TiingoDaily) (TiingoReceipt, error) {
	resp, rows, err := tiingoWrite(resp, rows)
	if err != nil {
		return TiingoReceipt{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return TiingoReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_tiingo_daily:'||$1,0))", resp.Ticker); err != nil {
		return TiingoReceipt{}, err
	}
	receipt := TiingoReceipt{ResponseSHA256: resp.SHA256}
	var oldTicker string
	switch err = tx.QueryRow(ctx, "SELECT ticker FROM mantik_tiingo_daily_responses WHERE sha256=$1", resp.SHA256).Scan(&oldTicker); {
	case err == nil && oldTicker != resp.Ticker:
		return TiingoReceipt{}, ErrTiingoConflict
	case err == nil:
		receipt.Duplicate, receipt.Unchanged = true, len(rows)
		return receipt, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return TiingoReceipt{}, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO mantik_tiingo_daily_responses(sha256,ticker,request_url,received_at,body) VALUES($1,$2,$3,$4,$5)", resp.SHA256, resp.Ticker, resp.RequestURL, resp.ReceivedAt, resp.Body); err != nil {
		return TiingoReceipt{}, err
	}
	latest := map[string]*TiingoDaily{}
	for _, asset := range slices.Compact(slices.Sorted(func(yield func(string) bool) {
		for _, r := range rows {
			if !yield(r.AssetID) {
				return
			}
		}
	})) {
		q, err := tx.Query(ctx, "SELECT DISTINCT ON (r.session_date) "+tiingoColumns+" FROM mantik_tiingo_daily_rows r JOIN mantik_tiingo_daily_responses s ON s.sha256=r.response_sha256 WHERE r.asset_id=$1 ORDER BY r.session_date,r.revision DESC", asset)
		if err != nil {
			return TiingoReceipt{}, err
		}
		stored, err := scanTiingo(q)
		if err != nil {
			return TiingoReceipt{}, err
		}
		for i := range stored {
			latest[asset+"\x00"+stored[i].Date] = &stored[i]
		}
	}
	batch := &pgx.Batch{}
	for i := range rows {
		r := &rows[i]
		write, err := tiingoStep(r, latest[r.AssetID+"\x00"+r.Date], &receipt)
		if err != nil {
			return TiingoReceipt{}, err
		}
		if write {
			batch.Queue("INSERT INTO mantik_tiingo_daily_rows(asset_id,symbol,session_date,revision,open,high,low,close,volume,div_cash,split_factor,single_source,response_sha256) VALUES($1,$2,$3::date,$4,$5::numeric,$6::numeric,$7::numeric,$8::numeric,$9,$10::numeric,$11::numeric,$12,$13)",
				r.AssetID, r.Symbol, r.Date, r.Revision, r.Open, r.High, r.Low, r.Close, r.Volume, r.DivCash, r.SplitFactor, r.SingleSource, r.ResponseSHA256)
		}
	}
	if batch.Len() > 0 {
		if err = tx.SendBatch(ctx, batch).Close(); err != nil {
			return TiingoReceipt{}, err
		}
	}
	return receipt, tx.Commit(ctx)
}

// TiingoDailyAsOf returns one asset's rows as retained at asOf. See Memory.
func (p *Postgres) TiingoDailyAsOf(ctx context.Context, assetID string, asOf time.Time) ([]TiingoDaily, error) {
	asOf, err := tiingoRead(assetID, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT DISTINCT ON (r.session_date) "+tiingoColumns+" FROM mantik_tiingo_daily_rows r JOIN mantik_tiingo_daily_responses s ON s.sha256=r.response_sha256 WHERE r.asset_id=$1 AND s.received_at<=$2 ORDER BY r.session_date,r.revision DESC", assetID, asOf)
	if err != nil {
		return nil, err
	}
	return scanTiingo(rows)
}
