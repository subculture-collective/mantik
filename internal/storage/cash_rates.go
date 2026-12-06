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

// MaxCashRateResponseBytes bounds one retained response body. The Board's
// H.15 release file, which holds every H.15 series, was 4,291,867 bytes on
// 2026-12-04 (#198).
const MaxCashRateResponseBytes = 16 << 20

// MaxCashRateWrite bounds the rates parsed from one response.
const MaxCashRateWrite = 40000

var (
	ErrInvalidCashRate = errors.New("invalid cash rate")
	// ErrCashRateOrder refuses a correction whose response was not received
	// after the revision it replaces, which would change earlier reads.
	ErrCashRateOrder = errors.New("cash rate correction is not later than its predecessor")
	// ErrCashRateConflict refuses a body already retained for another series.
	ErrCashRateConflict = errors.New("cash-rate response identity conflict")
	ErrCashRateNotFound = errors.New("cash-rate response not retained")

	// Board series identifiers contain a dot, such as RIFSGFSM03_N.B.
	cashRateSeries  = regexp.MustCompile(`^[A-Z][A-Z0-9_.]{0,31}$`)
	cashRatePercent = regexp.MustCompile(`^-?(0|[1-9][0-9]?)(\.[0-9]{1,6})?$`)
	cashRateDigest  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// A request URL is retained and printed, so it must never carry a key.
	cashRateSecret = regexp.MustCompile(`(?i)(api_?key|token|secret|password)=`)
)

// CashRateResponse is one fetched source response, kept byte for byte with its
// SHA-256. RequestURL is the GET that produced it; it never carries a key.
type CashRateResponse struct {
	Series     string    `json:"series"`
	RequestURL string    `json:"request_url"`
	ReceivedAt time.Time `json:"received_at"`
	Body       []byte    `json:"body"`
	SHA256     string    `json:"sha256"`
}

// CashRate is one dated rate in percent per year, as the source quotes it.
// The store assigns Revision and fills ResponseSHA256 and ReceivedAt from the
// response it was parsed from; ReceivedAt is the retained availability proof.
type CashRate struct {
	Series         string    `json:"series"`
	Date           string    `json:"date"`
	Percent        string    `json:"percent"`
	Revision       int       `json:"revision"`
	ResponseSHA256 string    `json:"response_sha256"`
	ReceivedAt     time.Time `json:"received_at"`
}

// CashRateReceipt counts what one retention did. Duplicate means the exact
// body was already retained, so nothing was written.
type CashRateReceipt struct {
	ResponseSHA256 string `json:"response_sha256"`
	Duplicate      bool   `json:"duplicate"`
	Inserted       int    `json:"inserted"`
	Corrected      int    `json:"corrected"`
	Unchanged      int    `json:"unchanged"`
}

// CashRateStore retains responses with their parsed rates and reads them as
// of a clock.
type CashRateStore interface {
	RetainCashRates(context.Context, CashRateResponse, []CashRate) (CashRateReceipt, error)
	CashRatesAsOf(context.Context, string, time.Time) ([]CashRate, error)
	CashRateResponse(context.Context, string) (CashRateResponse, error)
}

func cashRateTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// CanonicalCashRate returns the stored text of a percent: no trailing zeros
// and no negative zero.
func CanonicalCashRate(text string) (string, bool) {
	if !cashRatePercent.MatchString(text) {
		return "", false
	}
	if strings.Contains(text, ".") {
		text = strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		text = "0"
	}
	return text, true
}

func (r CashRateResponse) check() (CashRateResponse, error) {
	r.Body = slices.Clone(r.Body)
	r.ReceivedAt = cashRateTime(r.ReceivedAt)
	if !cashRateSeries.MatchString(r.Series) || r.RequestURL == "" || len(r.RequestURL) > 2048 || !utf8.ValidString(r.RequestURL) ||
		strings.ContainsFunc(r.RequestURL, unicode.IsControl) || cashRateSecret.MatchString(r.RequestURL) || r.ReceivedAt.IsZero() ||
		len(r.Body) < 1 || len(r.Body) > MaxCashRateResponseBytes || r.SHA256 != workerplan.Digest(r.Body) {
		return r, fmt.Errorf("%w: response", ErrInvalidCashRate)
	}
	return r, nil
}

// cashRateWrite validates one retention and returns its rates in date order,
// bound to the response.
func cashRateWrite(resp CashRateResponse, rates []CashRate) (CashRateResponse, []CashRate, error) {
	resp, err := resp.check()
	if err != nil {
		return resp, nil, err
	}
	if len(rates) > MaxCashRateWrite {
		return resp, nil, fmt.Errorf("%w: a write takes at most %d rates", ErrInvalidCashRate, MaxCashRateWrite)
	}
	out := slices.Clone(rates)
	for i := range out {
		r := &out[i]
		day, err := time.Parse(time.DateOnly, r.Date)
		var ok bool
		r.Percent, ok = CanonicalCashRate(r.Percent)
		if err != nil || day.Year() < 1900 || !ok || r.Series != resp.Series || r.Revision != 0 || r.ResponseSHA256 != "" && r.ResponseSHA256 != resp.SHA256 {
			return resp, nil, fmt.Errorf("%w: rate %d", ErrInvalidCashRate, i)
		}
		r.ResponseSHA256, r.ReceivedAt = resp.SHA256, resp.ReceivedAt
	}
	slices.SortStableFunc(out, func(a, b CashRate) int { return cmp.Compare(a.Date, b.Date) })
	for i := 1; i < len(out); i++ {
		if out[i].Date == out[i-1].Date {
			return resp, nil, fmt.Errorf("%w: repeats %s", ErrInvalidCashRate, out[i].Date)
		}
	}
	return resp, out, nil
}

// cashRateStep decides what a retention does with one rate given the latest
// stored revision for its date, if any.
func cashRateStep(r *CashRate, latest *CashRate, receipt *CashRateReceipt) (bool, error) {
	switch {
	case latest == nil:
		r.Revision = 1
		receipt.Inserted++
	case latest.Percent == r.Percent:
		receipt.Unchanged++
		return false, nil
	case !r.ReceivedAt.After(latest.ReceivedAt):
		return false, fmt.Errorf("%w: %s %s", ErrCashRateOrder, r.Series, r.Date)
	default:
		r.Revision = latest.Revision + 1
		receipt.Corrected++
	}
	return true, nil
}

func cashRateRead(series string, asOf time.Time) (time.Time, error) {
	if !cashRateSeries.MatchString(series) || asOf.IsZero() {
		return asOf, fmt.Errorf("%w: a read needs a series and a clock", ErrInvalidCashRate)
	}
	return cashRateTime(asOf), nil
}

// RetainCashRates keeps one response and the rates parsed from it, all or
// none. A rate whose value matches the latest stored revision changes nothing;
// a different value is the next revision. A body already retained for the
// same series is a duplicate and writes nothing: the earlier receipt stays the
// proof of when it was known.
func (m *Memory) RetainCashRates(ctx context.Context, resp CashRateResponse, rates []CashRate) (CashRateReceipt, error) {
	if err := ctx.Err(); err != nil {
		return CashRateReceipt{}, err
	}
	resp, rates, err := cashRateWrite(resp, rates)
	if err != nil {
		return CashRateReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	receipt := CashRateReceipt{ResponseSHA256: resp.SHA256}
	if old, ok := m.cashRateResponses[resp.SHA256]; ok {
		if old.Series != resp.Series {
			return CashRateReceipt{}, ErrCashRateConflict
		}
		receipt.Duplicate, receipt.Unchanged = true, len(rates)
		return receipt, nil
	}
	dates := m.cashRates[resp.Series]
	var add []CashRate
	for i := range rates {
		var latest *CashRate
		if revisions := dates[rates[i].Date]; len(revisions) > 0 {
			latest = &revisions[len(revisions)-1]
		}
		write, err := cashRateStep(&rates[i], latest, &receipt)
		if err != nil {
			return CashRateReceipt{}, err
		}
		if write {
			add = append(add, rates[i])
		}
	}
	if m.cashRateResponses == nil {
		m.cashRateResponses, m.cashRates = map[string]CashRateResponse{}, map[string]map[string][]CashRate{}
	}
	m.cashRateResponses[resp.SHA256] = resp
	if m.cashRates[resp.Series] == nil {
		m.cashRates[resp.Series] = map[string][]CashRate{}
	}
	for _, r := range add {
		m.cashRates[r.Series][r.Date] = append(m.cashRates[r.Series][r.Date], r)
	}
	return receipt, nil
}

// CashRatesAsOf returns one series' rates in date order as retained at asOf:
// for each date, the latest revision whose response was received at or before
// asOf. A rate received after asOf is never returned.
func (m *Memory) CashRatesAsOf(ctx context.Context, series string, asOf time.Time) ([]CashRate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	asOf, err := cashRateRead(series, asOf)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []CashRate{}
	for _, revisions := range m.cashRates[series] {
		for i := len(revisions) - 1; i >= 0; i-- {
			if !revisions[i].ReceivedAt.After(asOf) {
				out = append(out, revisions[i])
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b CashRate) int { return cmp.Compare(a.Date, b.Date) })
	return out, nil
}

// CashRateResponse returns one retained response by its SHA-256.
func (m *Memory) CashRateResponse(ctx context.Context, sha string) (CashRateResponse, error) {
	if err := ctx.Err(); err != nil {
		return CashRateResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.cashRateResponses[sha]
	if !ok {
		return CashRateResponse{}, ErrCashRateNotFound
	}
	r.Body = slices.Clone(r.Body)
	return r, nil
}

const cashRateColumns = `r.series,to_char(r.rate_date,'YYYY-MM-DD'),r.revision,r.percent::text,r.response_sha256,s.received_at`

func scanCashRates(rows pgx.Rows) ([]CashRate, error) {
	defer rows.Close()
	out := []CashRate{}
	for rows.Next() {
		var r CashRate
		if err := rows.Scan(&r.Series, &r.Date, &r.Revision, &r.Percent, &r.ResponseSHA256, &r.ReceivedAt); err != nil {
			return nil, err
		}
		r.ReceivedAt = r.ReceivedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// RetainCashRates keeps one response and its rates in one transaction. See
// Memory.
func (p *Postgres) RetainCashRates(ctx context.Context, resp CashRateResponse, rates []CashRate) (CashRateReceipt, error) {
	resp, rates, err := cashRateWrite(resp, rates)
	if err != nil {
		return CashRateReceipt{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return CashRateReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_cash_rates:'||$1,0))", resp.Series); err != nil {
		return CashRateReceipt{}, err
	}
	receipt := CashRateReceipt{ResponseSHA256: resp.SHA256}
	var oldSeries string
	switch err = tx.QueryRow(ctx, "SELECT series FROM mantik_cash_rate_responses WHERE sha256=$1", resp.SHA256).Scan(&oldSeries); {
	case err == nil && oldSeries != resp.Series:
		return CashRateReceipt{}, ErrCashRateConflict
	case err == nil:
		receipt.Duplicate, receipt.Unchanged = true, len(rates)
		return receipt, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return CashRateReceipt{}, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO mantik_cash_rate_responses(sha256,series,request_url,received_at,body) VALUES($1,$2,$3,$4,$5)", resp.SHA256, resp.Series, resp.RequestURL, resp.ReceivedAt, resp.Body); err != nil {
		return CashRateReceipt{}, err
	}
	if len(rates) > 0 {
		rows, err := tx.Query(ctx, "SELECT DISTINCT ON (r.rate_date) "+cashRateColumns+" FROM mantik_cash_rates r JOIN mantik_cash_rate_responses s ON s.sha256=r.response_sha256 WHERE r.series=$1 AND r.rate_date BETWEEN $2::date AND $3::date ORDER BY r.rate_date,r.revision DESC", resp.Series, rates[0].Date, rates[len(rates)-1].Date)
		if err != nil {
			return CashRateReceipt{}, err
		}
		stored, err := scanCashRates(rows)
		if err != nil {
			return CashRateReceipt{}, err
		}
		latest := make(map[string]*CashRate, len(stored))
		for i := range stored {
			latest[stored[i].Date] = &stored[i]
		}
		batch := &pgx.Batch{}
		for i := range rates {
			r := &rates[i]
			write, err := cashRateStep(r, latest[r.Date], &receipt)
			if err != nil {
				return CashRateReceipt{}, err
			}
			if write {
				batch.Queue("INSERT INTO mantik_cash_rates(series,rate_date,revision,percent,response_sha256) VALUES($1,$2::date,$3,$4::numeric,$5)", r.Series, r.Date, r.Revision, r.Percent, r.ResponseSHA256)
			}
		}
		if batch.Len() > 0 {
			if err = tx.SendBatch(ctx, batch).Close(); err != nil {
				return CashRateReceipt{}, err
			}
		}
	}
	return receipt, tx.Commit(ctx)
}

// CashRatesAsOf returns one series' rates as retained at asOf. See Memory.
func (p *Postgres) CashRatesAsOf(ctx context.Context, series string, asOf time.Time) ([]CashRate, error) {
	asOf, err := cashRateRead(series, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT DISTINCT ON (r.rate_date) "+cashRateColumns+" FROM mantik_cash_rates r JOIN mantik_cash_rate_responses s ON s.sha256=r.response_sha256 WHERE r.series=$1 AND s.received_at<=$2 ORDER BY r.rate_date,r.revision DESC", series, asOf)
	if err != nil {
		return nil, err
	}
	return scanCashRates(rows)
}

// CashRateResponse returns one retained response by its SHA-256, checking the
// body against it.
func (p *Postgres) CashRateResponse(ctx context.Context, sha string) (CashRateResponse, error) {
	if !cashRateDigest.MatchString(sha) {
		return CashRateResponse{}, ErrCashRateNotFound
	}
	r := CashRateResponse{SHA256: sha}
	err := p.pool.QueryRow(ctx, "SELECT series,request_url,received_at,body FROM mantik_cash_rate_responses WHERE sha256=$1", sha).Scan(&r.Series, &r.RequestURL, &r.ReceivedAt, &r.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return CashRateResponse{}, ErrCashRateNotFound
	}
	if err != nil {
		return CashRateResponse{}, err
	}
	r.ReceivedAt = r.ReceivedAt.UTC()
	if workerplan.Digest(r.Body) != sha {
		return CashRateResponse{}, fmt.Errorf("%w: retained body differs from its hash", ErrInvalidCashRate)
	}
	return r, nil
}
