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
	"github.com/jackc/pgx/v5/pgtype"
)

// MaxRTDSMResponseBytes bounds one retained workbook. The payroll workbook
// holds about 750 vintages of up to about 1,000 months each; compressed, that
// is a few megabytes.
const MaxRTDSMResponseBytes = 32 << 20

// MaxRTDSMWrite bounds the values parsed from one workbook.
const MaxRTDSMWrite = 2_000_000

// RTDSMSeries lists the accepted series (owner decision 22) with their first
// monthly vintage.
var RTDSMSeries = map[string]string{"EMPLOY": "1964-12", "IPT": "1962-11", "PCPI": "1998-11"}

var (
	ErrInvalidRTDSM = errors.New("invalid RTDSM vintage")
	// ErrRTDSMConflict refuses a workbook that changes a retained vintage, or a
	// body already retained for another series.
	ErrRTDSMConflict = errors.New("RTDSM vintage conflict")
	ErrRTDSMNotFound = errors.New("RTDSM response not retained")

	rtdsmValue = regexp.MustCompile(`^(0|[1-9][0-9]{0,15})(\.[0-9]{1,20})?$`)
)

// RTDSMResponse is one fetched workbook, kept byte for byte with its SHA-256.
// RequestURL is the GET that produced it.
type RTDSMResponse struct {
	Series     string    `json:"series"`
	RequestURL string    `json:"request_url"`
	ReceivedAt time.Time `json:"received_at"`
	Body       []byte    `json:"body"`
	SHA256     string    `json:"sha256"`
}

// RTDSMValue is one observation month's value in one vintage, as the workbook
// gives it. Vintage and Observation are YYYY-MM. The store fills
// ResponseSHA256 and ReceivedAt from the response the vintage was first
// retained from.
type RTDSMValue struct {
	Series         string    `json:"series"`
	Vintage        string    `json:"vintage"`
	Observation    string    `json:"observation"`
	Value          string    `json:"value"`
	ResponseSHA256 string    `json:"response_sha256"`
	ReceivedAt     time.Time `json:"received_at"`
}

// RTDSMReceipt counts what one retention did. Duplicate means the exact body
// was already retained, so nothing was written. A vintage retained earlier and
// repeated exactly is unchanged.
type RTDSMReceipt struct {
	ResponseSHA256 string `json:"response_sha256"`
	Duplicate      bool   `json:"duplicate"`
	Vintages       int    `json:"vintages"`
	NewVintages    int    `json:"new_vintages"`
	Inserted       int    `json:"inserted"`
}

// RTDSMStore retains workbooks with their values and reads one vintage as
// retained at a clock.
type RTDSMStore interface {
	RetainRTDSM(context.Context, RTDSMResponse, []RTDSMValue) (RTDSMReceipt, error)
	RTDSMVintage(ctx context.Context, series, vintage string, asOf time.Time) ([]RTDSMValue, error)
	RTDSMResponse(context.Context, string) (RTDSMResponse, error)
}

// CanonicalRTDSMValue returns the stored text of a positive value: no trailing
// fractional zeros.
func CanonicalRTDSMValue(text string) (string, bool) {
	if !rtdsmValue.MatchString(text) {
		return "", false
	}
	if strings.Contains(text, ".") {
		text = strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
	}
	return text, text != "0"
}

func rtdsmMonth(text string, from int) bool {
	t, err := time.Parse("2006-01", text)
	return err == nil && t.Year() >= from
}

func (r RTDSMResponse) check() (RTDSMResponse, error) {
	r.Body = slices.Clone(r.Body)
	r.ReceivedAt = cashRateTime(r.ReceivedAt)
	if _, ok := RTDSMSeries[r.Series]; !ok || r.RequestURL == "" || len(r.RequestURL) > 2048 || !utf8.ValidString(r.RequestURL) ||
		strings.ContainsFunc(r.RequestURL, unicode.IsControl) || cashRateSecret.MatchString(r.RequestURL) || r.ReceivedAt.IsZero() ||
		len(r.Body) < 1 || len(r.Body) > MaxRTDSMResponseBytes || r.SHA256 != workerplan.Digest(r.Body) {
		return r, fmt.Errorf("%w: response", ErrInvalidRTDSM)
	}
	return r, nil
}

// rtdsmWrite validates one retention and returns its values grouped by
// vintage, each in observation order and bound to the response.
func rtdsmWrite(resp RTDSMResponse, values []RTDSMValue) (RTDSMResponse, [][]RTDSMValue, error) {
	resp, err := resp.check()
	if err != nil {
		return resp, nil, err
	}
	if len(values) > MaxRTDSMWrite {
		return resp, nil, fmt.Errorf("%w: a write takes at most %d values", ErrInvalidRTDSM, MaxRTDSMWrite)
	}
	first := RTDSMSeries[resp.Series]
	out := slices.Clone(values)
	for i := range out {
		v := &out[i]
		var ok bool
		v.Value, ok = CanonicalRTDSMValue(v.Value)
		if !ok || v.Series != resp.Series || !rtdsmMonth(v.Vintage, 1960) || v.Vintage < first || !rtdsmMonth(v.Observation, 1900) ||
			v.Observation >= v.Vintage || v.ResponseSHA256 != "" && v.ResponseSHA256 != resp.SHA256 {
			return resp, nil, fmt.Errorf("%w: value %d", ErrInvalidRTDSM, i)
		}
		v.ResponseSHA256, v.ReceivedAt = resp.SHA256, resp.ReceivedAt
	}
	slices.SortStableFunc(out, func(a, b RTDSMValue) int {
		return cmp.Or(cmp.Compare(a.Vintage, b.Vintage), cmp.Compare(a.Observation, b.Observation))
	})
	var groups [][]RTDSMValue
	for i := 0; i < len(out); {
		j := i + 1
		for j < len(out) && out[j].Vintage == out[i].Vintage {
			if out[j].Observation == out[j-1].Observation {
				return resp, nil, fmt.Errorf("%w: %s repeats %s", ErrInvalidRTDSM, out[j].Vintage, out[j].Observation)
			}
			j++
		}
		groups = append(groups, out[i:j])
		i = j
	}
	return resp, groups, nil
}

// rtdsmSame reports whether a vintage repeats the retained one exactly.
func rtdsmSame(stored, next []RTDSMValue) bool {
	return slices.EqualFunc(stored, next, func(a, b RTDSMValue) bool {
		return a.Observation == b.Observation && a.Value == b.Value
	})
}

func rtdsmRead(series, vintage string, asOf time.Time) (time.Time, error) {
	if _, ok := RTDSMSeries[series]; !ok || !rtdsmMonth(vintage, 1960) || asOf.IsZero() {
		return asOf, fmt.Errorf("%w: a read needs a series, a vintage and a clock", ErrInvalidRTDSM)
	}
	return cashRateTime(asOf), nil
}

// RetainRTDSM keeps one workbook and its values, all or none. A vintage not
// yet retained is inserted; one already retained must be repeated exactly,
// otherwise the whole workbook is refused with ErrRTDSMConflict. A body
// already retained for the same series is a duplicate and writes nothing.
func (m *Memory) RetainRTDSM(ctx context.Context, resp RTDSMResponse, values []RTDSMValue) (RTDSMReceipt, error) {
	if err := ctx.Err(); err != nil {
		return RTDSMReceipt{}, err
	}
	resp, groups, err := rtdsmWrite(resp, values)
	if err != nil {
		return RTDSMReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	receipt := RTDSMReceipt{ResponseSHA256: resp.SHA256, Vintages: len(groups)}
	if old, ok := m.rtdsmResponses[resp.SHA256]; ok {
		if old.Series != resp.Series {
			return RTDSMReceipt{}, ErrRTDSMConflict
		}
		receipt.Duplicate = true
		return receipt, nil
	}
	stored := m.rtdsmValues[resp.Series]
	var add [][]RTDSMValue
	for _, g := range groups {
		if old, ok := stored[g[0].Vintage]; ok {
			if !rtdsmSame(old, g) {
				return RTDSMReceipt{}, fmt.Errorf("%w: %s %s differs from its retained copy", ErrRTDSMConflict, resp.Series, g[0].Vintage)
			}
			continue
		}
		add = append(add, g)
	}
	if m.rtdsmResponses == nil {
		m.rtdsmResponses, m.rtdsmValues = map[string]RTDSMResponse{}, map[string]map[string][]RTDSMValue{}
	}
	m.rtdsmResponses[resp.SHA256] = resp
	if m.rtdsmValues[resp.Series] == nil {
		m.rtdsmValues[resp.Series] = map[string][]RTDSMValue{}
	}
	for _, g := range add {
		m.rtdsmValues[resp.Series][g[0].Vintage] = g
		receipt.NewVintages++
		receipt.Inserted += len(g)
	}
	return receipt, nil
}

// RTDSMVintage returns one vintage's values in observation order, if the
// workbook it was retained from was received at or before asOf; otherwise
// none. It applies no publication rule.
func (m *Memory) RTDSMVintage(ctx context.Context, series, vintage string, asOf time.Time) ([]RTDSMValue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	asOf, err := rtdsmRead(series, vintage, asOf)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	values := m.rtdsmValues[series][vintage]
	if len(values) == 0 || values[0].ReceivedAt.After(asOf) {
		return []RTDSMValue{}, nil
	}
	return slices.Clone(values), nil
}

// RTDSMResponse returns one retained workbook by its SHA-256.
func (m *Memory) RTDSMResponse(ctx context.Context, sha string) (RTDSMResponse, error) {
	if err := ctx.Err(); err != nil {
		return RTDSMResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rtdsmResponses[sha]
	if !ok {
		return RTDSMResponse{}, ErrRTDSMNotFound
	}
	r.Body = slices.Clone(r.Body)
	return r, nil
}

const rtdsmColumns = `v.series,to_char(v.vintage,'YYYY-MM'),to_char(v.observation,'YYYY-MM'),v.value::text,v.response_sha256,r.received_at`

func scanRTDSM(rows pgx.Rows) ([]RTDSMValue, error) {
	defer rows.Close()
	out := []RTDSMValue{}
	for rows.Next() {
		var v RTDSMValue
		if err := rows.Scan(&v.Series, &v.Vintage, &v.Observation, &v.Value, &v.ResponseSHA256, &v.ReceivedAt); err != nil {
			return nil, err
		}
		v.ReceivedAt = v.ReceivedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

func rtdsmDate(month string) time.Time {
	t, _ := time.Parse("2006-01", month)
	return t
}

// RetainRTDSM keeps one workbook and its values in one transaction. See
// Memory.
func (p *Postgres) RetainRTDSM(ctx context.Context, resp RTDSMResponse, values []RTDSMValue) (RTDSMReceipt, error) {
	resp, groups, err := rtdsmWrite(resp, values)
	if err != nil {
		return RTDSMReceipt{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return RTDSMReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_rtdsm:'||$1,0))", resp.Series); err != nil {
		return RTDSMReceipt{}, err
	}
	receipt := RTDSMReceipt{ResponseSHA256: resp.SHA256, Vintages: len(groups)}
	var oldSeries string
	switch err = tx.QueryRow(ctx, "SELECT series FROM mantik_rtdsm_responses WHERE sha256=$1", resp.SHA256).Scan(&oldSeries); {
	case err == nil && oldSeries != resp.Series:
		return RTDSMReceipt{}, ErrRTDSMConflict
	case err == nil:
		receipt.Duplicate = true
		return receipt, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return RTDSMReceipt{}, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO mantik_rtdsm_responses(sha256,series,request_url,received_at,body) VALUES($1,$2,$3,$4,$5)", resp.SHA256, resp.Series, resp.RequestURL, resp.ReceivedAt, resp.Body); err != nil {
		return RTDSMReceipt{}, err
	}
	vintages := make([]time.Time, len(groups))
	for i, g := range groups {
		vintages[i] = rtdsmDate(g[0].Vintage)
	}
	rows, err := tx.Query(ctx, "SELECT "+rtdsmColumns+" FROM mantik_rtdsm_values v JOIN mantik_rtdsm_responses r ON r.sha256=v.response_sha256 WHERE v.series=$1 AND v.vintage=ANY($2::date[]) ORDER BY v.vintage,v.observation", resp.Series, vintages)
	if err != nil {
		return RTDSMReceipt{}, err
	}
	stored, err := scanRTDSM(rows)
	if err != nil {
		return RTDSMReceipt{}, err
	}
	byVintage := map[string][]RTDSMValue{}
	for i := 0; i < len(stored); {
		j := i + 1
		for j < len(stored) && stored[j].Vintage == stored[i].Vintage {
			j++
		}
		byVintage[stored[i].Vintage] = stored[i:j]
		i = j
	}
	var copyRows [][]any
	for _, g := range groups {
		if old, ok := byVintage[g[0].Vintage]; ok {
			if !rtdsmSame(old, g) {
				return RTDSMReceipt{}, fmt.Errorf("%w: %s %s differs from its retained copy", ErrRTDSMConflict, resp.Series, g[0].Vintage)
			}
			continue
		}
		receipt.NewVintages++
		for _, v := range g {
			var n pgtype.Numeric
			if err := n.Scan(v.Value); err != nil {
				return RTDSMReceipt{}, fmt.Errorf("%w: %v", ErrInvalidRTDSM, err)
			}
			copyRows = append(copyRows, []any{v.Series, rtdsmDate(v.Vintage), rtdsmDate(v.Observation), n, v.ResponseSHA256})
		}
	}
	if len(copyRows) > 0 {
		n, err := tx.CopyFrom(ctx, pgx.Identifier{"mantik_rtdsm_values"}, []string{"series", "vintage", "observation", "value", "response_sha256"}, pgx.CopyFromRows(copyRows))
		if err != nil {
			return RTDSMReceipt{}, err
		}
		receipt.Inserted = int(n)
	}
	return receipt, tx.Commit(ctx)
}

// RTDSMVintage returns one vintage as retained at asOf. See Memory.
func (p *Postgres) RTDSMVintage(ctx context.Context, series, vintage string, asOf time.Time) ([]RTDSMValue, error) {
	asOf, err := rtdsmRead(series, vintage, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT "+rtdsmColumns+" FROM mantik_rtdsm_values v JOIN mantik_rtdsm_responses r ON r.sha256=v.response_sha256 WHERE v.series=$1 AND v.vintage=$2::date AND r.received_at<=$3 ORDER BY v.observation", series, rtdsmDate(vintage), asOf)
	if err != nil {
		return nil, err
	}
	return scanRTDSM(rows)
}

// RTDSMResponse returns one retained workbook by its SHA-256, checking the
// body against it.
func (p *Postgres) RTDSMResponse(ctx context.Context, sha string) (RTDSMResponse, error) {
	if !cashRateDigest.MatchString(sha) {
		return RTDSMResponse{}, ErrRTDSMNotFound
	}
	r := RTDSMResponse{SHA256: sha}
	err := p.pool.QueryRow(ctx, "SELECT series,request_url,received_at,body FROM mantik_rtdsm_responses WHERE sha256=$1", sha).Scan(&r.Series, &r.RequestURL, &r.ReceivedAt, &r.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return RTDSMResponse{}, ErrRTDSMNotFound
	}
	if err != nil {
		return RTDSMResponse{}, err
	}
	r.ReceivedAt = r.ReceivedAt.UTC()
	if workerplan.Digest(r.Body) != sha {
		return RTDSMResponse{}, fmt.Errorf("%w: retained body differs from its hash", ErrInvalidRTDSM)
	}
	return r, nil
}
