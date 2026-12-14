package kalshi

import (
	"context"
	"errors"
	"math"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// ClaimsHistory grants access to retained claims forecasts, their official
// results and the stored source values.
type ClaimsHistory interface {
	KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error)
	KalshiClaimsResults(context.Context, time.Time) ([]storage.KalshiResult, error)
	KalshiClaimsValues(context.Context, string, time.Time) ([]storage.KalshiClaimsValue, error)
}

// ClaimsForecastCalibration scores Mantik's own forecasts: the earliest stored
// prediction per market against Kalshi's official result. Unscored counts
// markets Kalshi voided or settled at no yes or no.
type ClaimsForecastCalibration struct {
	Predictions int                 `json:"predictions"`
	Settled     int                 `json:"settled"`
	Pending     int                 `json:"pending"`
	Unscored    int                 `json:"unscored"`
	BrierScore  *float64            `json:"brier_score"`
	Buckets     []CalibrationBucket `json:"buckets"`
}

// ClaimsSourceCalibration replays the model over DOL's own weekly series. Each
// week is forecast from the week before, with the spread from the weeks
// before that, at 11 thresholds 5,000 apart around the prior figure, as
// Kalshi lists them. DOL's series holds revised figures, not first prints,
// so this measures the model's shape, not what it would have scored live.
type ClaimsSourceCalibration struct {
	Source     string              `json:"source"`
	Revised    bool                `json:"revised"`
	Weeks      int                 `json:"weeks"`
	Markets    int                 `json:"markets"`
	FirstWeek  string              `json:"first_week,omitempty"`
	LastWeek   string              `json:"last_week,omitempty"`
	BrierScore *float64            `json:"brier_score"`
	Buckets    []CalibrationBucket `json:"buckets"`
}

// ClaimsCalibration reports the two calibrations apart. They are never
// pooled.
type ClaimsCalibration struct {
	ModelVersion  string                    `json:"model_version"`
	Rule          string                    `json:"rule"`
	AsOf          time.Time                 `json:"as_of"`
	Forecasts     ClaimsForecastCalibration `json:"forecasts"`
	SourceHistory ClaimsSourceCalibration   `json:"source_history"`
}

// CalibrateClaims is offline: it reads stored forecasts, results and source
// values as of at, and contacts no provider.
func CalibrateClaims(ctx context.Context, store ClaimsHistory, at time.Time) (ClaimsCalibration, error) {
	if at.IsZero() {
		return ClaimsCalibration{}, errors.New("calibration requires a cutoff")
	}
	predictions, err := store.KalshiClaimsPredictions(ctx, at)
	if err != nil {
		return ClaimsCalibration{}, err
	}
	results, err := store.KalshiClaimsResults(ctx, at)
	if err != nil {
		return ClaimsCalibration{}, err
	}
	history, err := store.KalshiClaimsValues(ctx, storage.KalshiClaimsDOLRevised, at)
	if err != nil {
		return ClaimsCalibration{}, err
	}
	forecasts, err := calibrateClaimsForecasts(predictions, results, at)
	if err != nil {
		return ClaimsCalibration{}, err
	}
	return ClaimsCalibration{ModelVersion: ClaimsModelVersion, Rule: ClaimsRule, AsOf: at, Forecasts: forecasts, SourceHistory: calibrateClaimsSource(history)}, nil
}

func calibrateClaimsForecasts(predictions []storage.KalshiClaimsPrediction, results []storage.KalshiResult, at time.Time) (ClaimsForecastCalibration, error) {
	earliest := map[string]storage.KalshiClaimsPrediction{}
	for _, p := range predictions {
		if p.ModelVersion != ClaimsModelVersion || p.RecordedAt.After(at) {
			continue
		}
		if p.AsOf.After(p.RecordedAt) || !p.RecordedAt.Before(p.CloseTime) || !finite(p.Probability) || p.Probability < 0 || p.Probability > 1 {
			return ClaimsForecastCalibration{}, errors.New("invalid retained claims prediction")
		}
		old, ok := earliest[p.MarketTicker]
		if !ok || p.RecordedAt.Before(old.RecordedAt) || p.RecordedAt.Equal(old.RecordedAt) && p.ID < old.ID {
			earliest[p.MarketTicker] = p
		}
	}
	outcomes := map[string]storage.KalshiResult{}
	for _, r := range results {
		if !r.ObservedAt.After(at) {
			outcomes[r.MarketTicker] = r
		}
	}
	out := ClaimsForecastCalibration{Predictions: len(earliest)}
	var pairs [][2]float64
	// Visit in the store's stable order so the sums do not depend on map order.
	for _, p := range predictions {
		chosen, ok := earliest[p.MarketTicker]
		if !ok || chosen.ID != p.ID {
			continue
		}
		delete(earliest, p.MarketTicker)
		r, ok := outcomes[p.MarketTicker]
		switch {
		case !ok:
			out.Pending++
		case !r.Scored():
			out.Unscored++
		case r.SettledAt.Before(p.CloseTime):
			return ClaimsForecastCalibration{}, errors.New("claims result precedes the forecast market's close")
		default:
			y := 0.0
			if r.Outcome == storage.KalshiOutcomeYes {
				y = 1
			}
			pairs = append(pairs, [2]float64{p.Probability, y})
		}
	}
	out.Settled = len(pairs)
	out.Buckets, out.BrierScore = bucketScores(pairs)
	return out, nil
}

// calibrateClaimsSource replays the model over the latest claimsSourceWeeks
// weeks of DOL's series that have a full spread window before them.
func calibrateClaimsSource(history []storage.KalshiClaimsValue) ClaimsSourceCalibration {
	out := ClaimsSourceCalibration{Source: storage.KalshiClaimsSourceDOL, Revised: true}
	var pairs [][2]float64
	first := max(len(history)-claimsSourceWeeks, 1)
	for i := first; i < len(history); i++ {
		target, prior := history[i], history[i-1]
		if !prior.WeekEnding.Equal(target.WeekEnding.AddDate(0, 0, -7)) {
			continue
		}
		window, err := claimsSigmaWindow(history[:i], target.WeekEnding, target.ObservedAt)
		if err != nil {
			continue
		}
		sigma, mean := claimsSigma(window), math.Log(float64(prior.Value))
		center := int64(math.Round(float64(prior.Value)/5000)) * 5000
		for k := int64(-5); k <= 5; k++ {
			floor := center + k*5000
			if floor < 1000 {
				continue
			}
			y := 0.0
			if target.Value >= floor {
				y = 1
			}
			pairs = append(pairs, [2]float64{claimsProbability(mean, sigma, floor), y})
		}
		out.Weeks++
		if out.FirstWeek == "" {
			out.FirstWeek = target.WeekEnding.Format(time.DateOnly)
		}
		out.LastWeek = target.WeekEnding.Format(time.DateOnly)
	}
	out.Markets = len(pairs)
	out.Buckets, out.BrierScore = bucketScores(pairs)
	return out
}

// bucketScores puts (probability, outcome) pairs into the ten fixed
// calibration buckets and returns the mean Brier score, nil when empty.
func bucketScores(pairs [][2]float64) ([]CalibrationBucket, *float64) {
	buckets := make([]CalibrationBucket, 10)
	var sumsP, sumsY, sumsB [10]float64
	total := 0.0
	for _, pair := range pairs {
		p, y := pair[0], pair[1]
		b := (p - y) * (p - y)
		i := min(int(p*10), 9)
		buckets[i].Count++
		sumsP[i] += p
		sumsY[i] += y
		sumsB[i] += b
		total += b
	}
	for i := range buckets {
		b := &buckets[i]
		b.Lower, b.Upper = float64(i)/10, float64(i+1)/10
		if b.Count > 0 {
			n := float64(b.Count)
			b.MeanProbability = new(sumsP[i] / n)
			b.ObservedFrequency = new(sumsY[i] / n)
			b.BrierScore = new(sumsB[i] / n)
		}
	}
	if len(pairs) == 0 {
		return buckets, nil
	}
	return buckets, new(total / float64(len(pairs)))
}
