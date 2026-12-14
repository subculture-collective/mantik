package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

// Sources of a jobless-claims fetch: Kalshi's settled claims markets, whose
// expiration value is DOL's advance figure, and DOL's national weekly claims
// report (r539cy).
const (
	KalshiClaimsSourceKalshi = "kalshi_settled"
	KalshiClaimsSourceDOL    = "dol_r539cy"
)

// Kinds of a stored claims value. An advance value is the first published
// seasonally adjusted figure of a week, one per week, and is what Kalshi
// settles on. A DOL revised value is DOL's figure as of a fetch; a later
// revision adds a row.
const (
	KalshiClaimsAdvance    = "advance"
	KalshiClaimsDOLRevised = "dol_revised"
)

// KalshiClaimsFetch is one retained source response. Its original bytes stay
// in the worker's journal under the same SHA-256.
type KalshiClaimsFetch struct {
	Source, URL, SHA256 string
	ObservedAt          time.Time
}

// KalshiClaimsValue is one week's seasonally adjusted initial claims. WeekEnding
// is the Saturday the week ends, at midnight UTC. ReleasedAt is when the value
// became knowable under the publication rule; ObservedAt is when Mantik read
// it.
type KalshiClaimsValue struct {
	Kind                   string    `json:"kind"`
	WeekEnding             time.Time `json:"week_ending"`
	Value                  int64     `json:"value"`
	ReleasedAt, ObservedAt time.Time
	SourceSHA256           string
}

// KalshiClaimsPrediction binds a claims forecast to a server admission clock.
// RecordedAt is assigned by PostgreSQL, never accepted from the caller.
type KalshiClaimsPrediction struct {
	ID, MarketTicker, ModelVersion string
	AsOf, CloseTime, RecordedAt    time.Time
	Probability                    float64
	Payload                        json.RawMessage
	Benchmark                      *KalshiBenchmark `json:",omitempty"`
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validateClaimsFetch(f KalshiClaimsFetch, values []KalshiClaimsValue) error {
	if (f.Source != KalshiClaimsSourceKalshi && f.Source != KalshiClaimsSourceDOL) || f.URL == "" || !sha256Hex.MatchString(f.SHA256) || !validKalshiTime(f.ObservedAt) {
		return ErrInvalidKalshiRecord
	}
	kind := KalshiClaimsAdvance
	if f.Source == KalshiClaimsSourceDOL {
		kind = KalshiClaimsDOLRevised
	}
	for _, v := range values {
		w := v.WeekEnding
		if v.Kind != kind || v.SourceSHA256 != f.SHA256 || v.Value <= 0 || w.Weekday() != time.Saturday || !w.Equal(time.Date(w.Year(), w.Month(), w.Day(), 0, 0, 0, 0, time.UTC)) || v.ReleasedAt.IsZero() || v.ReleasedAt.After(v.ObservedAt) || !v.ObservedAt.Equal(f.ObservedAt) {
			return ErrInvalidKalshiRecord
		}
	}
	return nil
}

// RecordKalshiClaimsFetch stores one fetch and the values it carried. An
// advance value is stored once per week; a fetch that names a different advance
// value for a stored week is refused. A DOL revised value is stored when it
// differs from the latest stored value of its week. It returns how many values
// were added.
func (p *Postgres) RecordKalshiClaimsFetch(ctx context.Context, f KalshiClaimsFetch, values []KalshiClaimsValue) (int, error) {
	if err := validateClaimsFetch(f, values); err != nil {
		return 0, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_claims',0))"); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, "INSERT INTO mantik_kalshi_claims_fetches(sha256,source,url,observed_at) SELECT $1,$2,$3,$4 WHERE $4<=clock_timestamp() ON CONFLICT DO NOTHING", f.SHA256, f.Source, f.URL, f.ObservedAt)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		var source string
		if err = tx.QueryRow(ctx, "SELECT source FROM mantik_kalshi_claims_fetches WHERE sha256=$1", f.SHA256).Scan(&source); err != nil || source != f.Source {
			return 0, fmt.Errorf("%w: claims fetch observed in the future or under another source", ErrInvalidKalshiRecord)
		}
	}
	added := 0
	for _, v := range values {
		var latest int64
		err := tx.QueryRow(ctx, "SELECT value FROM mantik_kalshi_claims_values WHERE kind=$1 AND week_ending=$2 ORDER BY observed_at DESC, recorded_at DESC LIMIT 1", v.Kind, v.WeekEnding).Scan(&latest)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return 0, err
		case latest == v.Value:
			continue
		case v.Kind == KalshiClaimsAdvance:
			return 0, fmt.Errorf("%w: advance claims for week ending %s were %d, now %d", ErrInvalidKalshiRecord, v.WeekEnding.Format(time.DateOnly), latest, v.Value)
		}
		tag, err := tx.Exec(ctx, "INSERT INTO mantik_kalshi_claims_values(kind,week_ending,value,released_at,observed_at,source_sha256) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", v.Kind, v.WeekEnding, v.Value, v.ReleasedAt, v.ObservedAt, v.SourceSHA256)
		if err != nil {
			return 0, err
		}
		added += int(tag.RowsAffected())
	}
	return added, tx.Commit(ctx)
}

// KalshiClaimsLastFetch returns when the latest stored fetch of a source was
// observed, or the zero time.
func (p *Postgres) KalshiClaimsLastFetch(ctx context.Context, source string) (time.Time, error) {
	var at *time.Time
	if err := p.pool.QueryRow(ctx, "SELECT max(observed_at) FROM mantik_kalshi_claims_fetches WHERE source=$1", source).Scan(&at); err != nil || at == nil {
		return time.Time{}, err
	}
	return at.UTC(), nil
}

// KalshiClaimsValues returns the values of one kind observed and stored by
// at, one per week, earliest week first. For DOL revised values it is the
// latest value of each week as of at.
func (p *Postgres) KalshiClaimsValues(ctx context.Context, kind string, at time.Time) ([]KalshiClaimsValue, error) {
	if (kind != KalshiClaimsAdvance && kind != KalshiClaimsDOLRevised) || at.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT ON (week_ending) kind,week_ending,value,released_at,observed_at,source_sha256 FROM mantik_kalshi_claims_values
WHERE kind=$1 AND observed_at<=$2 AND recorded_at<=$2 ORDER BY week_ending, observed_at DESC, recorded_at DESC`, kind, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiClaimsValue{}
	for rows.Next() {
		var v KalshiClaimsValue
		if err = rows.Scan(&v.Kind, &v.WeekEnding, &v.Value, &v.ReleasedAt, &v.ObservedAt, &v.SourceSHA256); err != nil {
			return nil, err
		}
		v.WeekEnding, v.ReleasedAt, v.ObservedAt = v.WeekEnding.UTC(), v.ReleasedAt.UTC(), v.ObservedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

func validateClaimsPrediction(v KalshiClaimsPrediction) error {
	if !v.Benchmark.valid(v.AsOf) {
		return ErrInvalidKalshiRecord
	}
	if !kalshiTicker.MatchString(v.MarketTicker) || v.ModelVersion == "" || len(v.ModelVersion) > 128 || !validKalshiHash(string(v.Payload), v.ID) || !json.Valid(v.Payload) || v.AsOf.IsZero() || !v.AsOf.Before(v.CloseTime) || math.IsNaN(v.Probability) || math.IsInf(v.Probability, 0) || v.Probability < 0 || v.Probability > 1 {
		return ErrInvalidKalshiRecord
	}
	var payload struct {
		MarketTicker, ModelVersion string
		AsOf, CloseTime            time.Time
		Probability                float64
		Evidence                   []struct {
			URL, SHA256 string
			ObservedAt  time.Time
		}
	}
	if json.Unmarshal(v.Payload, &payload) != nil || payload.MarketTicker != v.MarketTicker || payload.ModelVersion != v.ModelVersion || !payload.AsOf.Equal(v.AsOf) || !payload.CloseTime.Equal(v.CloseTime) || payload.Probability != v.Probability || len(payload.Evidence) == 0 {
		return ErrInvalidKalshiRecord
	}
	for _, e := range payload.Evidence {
		if e.URL == "" || !sha256Hex.MatchString(e.SHA256) || e.ObservedAt.IsZero() || e.ObservedAt.After(v.AsOf) {
			return ErrInvalidKalshiRecord
		}
	}
	return nil
}

const claimsPredictionColumns = "id,market_ticker,model_version,as_of,close_time,recorded_at,probability,payload,benchmark"

func scanClaimsPrediction(row pgx.Row) (KalshiClaimsPrediction, error) {
	var v KalshiClaimsPrediction
	err := row.Scan(&v.ID, &v.MarketTicker, &v.ModelVersion, &v.AsOf, &v.CloseTime, &v.RecordedAt, &v.Probability, &v.Payload, &v.Benchmark)
	v.AsOf, v.CloseTime, v.RecordedAt = v.AsOf.UTC(), v.CloseTime.UTC(), v.RecordedAt.UTC()
	return v, err
}

// RecordKalshiClaimsPrediction inserts once before close. An exact retry
// returns the original receipt, even after close; it cannot add a late
// prediction.
func (p *Postgres) RecordKalshiClaimsPrediction(ctx context.Context, v KalshiClaimsPrediction) (KalshiClaimsPrediction, error) {
	if err := validateClaimsPrediction(v); err != nil {
		return KalshiClaimsPrediction{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return KalshiClaimsPrediction{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_claims',0))"); err != nil {
		return KalshiClaimsPrediction{}, err
	}
	old, err := scanClaimsPrediction(tx.QueryRow(ctx, "SELECT "+claimsPredictionColumns+" FROM mantik_kalshi_claims_predictions WHERE id=$1", v.ID))
	if err == nil {
		if old.MarketTicker != v.MarketTicker || old.ModelVersion != v.ModelVersion || !old.AsOf.Equal(v.AsOf) || !old.CloseTime.Equal(v.CloseTime) || old.Probability != v.Probability || string(old.Payload) != string(v.Payload) {
			return KalshiClaimsPrediction{}, ErrInvalidKalshiRecord
		}
		return old, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return KalshiClaimsPrediction{}, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO mantik_kalshi_claims_predictions(id,market_ticker,model_version,as_of,close_time,probability,payload,benchmark) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING recorded_at`, v.ID, v.MarketTicker, v.ModelVersion, v.AsOf, v.CloseTime, v.Probability, []byte(v.Payload), v.Benchmark).Scan(&v.RecordedAt)
	if err != nil {
		return KalshiClaimsPrediction{}, fmt.Errorf("claims prediction admission: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return KalshiClaimsPrediction{}, err
	}
	v.RecordedAt = v.RecordedAt.UTC()
	return v, nil
}

// KalshiClaimsPredictions returns predictions recorded by the cutoff.
func (p *Postgres) KalshiClaimsPredictions(ctx context.Context, at time.Time) ([]KalshiClaimsPrediction, error) {
	if at.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	rows, err := p.pool.Query(ctx, "SELECT "+claimsPredictionColumns+" FROM mantik_kalshi_claims_predictions WHERE recorded_at<=$1 ORDER BY market_ticker,recorded_at,id", at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiClaimsPrediction{}
	for rows.Next() {
		v, err := scanClaimsPrediction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// KalshiClaimsForecastTickers lists the markets with a stored prediction of
// the model version that close after at, so a market is forecast once.
func (p *Postgres) KalshiClaimsForecastTickers(ctx context.Context, version string, at time.Time) ([]string, error) {
	if version == "" || at.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	return p.kalshiTickers(ctx, `SELECT DISTINCT market_ticker FROM mantik_kalshi_claims_predictions WHERE model_version=$1 AND close_time>$2 ORDER BY market_ticker`, version, at)
}

// KalshiClaimsUnresulted lists the forecast markets that closed after from and
// by to and have no stored official result, earliest close first.
func (p *Postgres) KalshiClaimsUnresulted(ctx context.Context, from, to time.Time) ([]string, error) {
	if from.IsZero() || !from.Before(to) {
		return nil, ErrInvalidKalshiRecord
	}
	return p.kalshiTickers(ctx, `SELECT market_ticker FROM mantik_kalshi_claims_predictions c WHERE close_time>$1 AND close_time<=$2 AND NOT EXISTS (SELECT 1 FROM mantik_kalshi_results r WHERE r.market_ticker=c.market_ticker) GROUP BY market_ticker ORDER BY min(close_time),market_ticker`, from, to)
}

// KalshiClaimsResults returns the official results of forecast markets
// observed and stored by the cutoff.
func (p *Postgres) KalshiClaimsResults(ctx context.Context, at time.Time) ([]KalshiResult, error) {
	if at.IsZero() {
		return nil, ErrInvalidKalshiRecord
	}
	rows, err := p.pool.Query(ctx, "SELECT "+kalshiResultColumns+" FROM mantik_kalshi_results r WHERE observed_at<=$1 AND recorded_at<=$1 AND EXISTS (SELECT 1 FROM mantik_kalshi_claims_predictions c WHERE c.market_ticker=r.market_ticker) ORDER BY market_ticker", at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiResult{}
	for rows.Next() {
		r, _, err := scanKalshiResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
