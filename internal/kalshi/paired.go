package kalshi

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// MinimumPairedDays is how many settlement days a forecast model needs
	// beside the market's price before a strategy may quote from it. Days, not
	// events, because one day's weather is shared by every city forecast.
	MinimumPairedDays = 20
	// PairedCriticalT is the one-sided 5% critical t at MinimumPairedDays.
	// More days need a little less, so it stays strict as days accumulate.
	PairedCriticalT = 1.73
)

// PairedScores compare one forecast model with the market's price on the same
// settled markets. Each event contributes one mean loss, irrespective of how
// many strikes it listed.
type PairedScores struct {
	ModelVersion                       string
	AsOf                               time.Time
	Predictions, Matched, Events, Days int
	Missing                            map[string]int
	// Difference is model minus market Brier over events; below zero the model
	// was closer. DailyT is the t of the same difference averaged by settlement
	// day, null with fewer than two days or no spread between them.
	ModelBrier, MarketBrier, Difference, DailyT *float64
}

// BeatsMarket says whether the model was reliably closer than the market's
// price: at least MinimumPairedDays settlement days, and a daily t at or below
// -PairedCriticalT. It is the least a strategy needs before it may quote from
// the model; it does not show that the strategy makes money.
func (r PairedScores) BeatsMarket() bool {
	return r.Days >= MinimumPairedDays && r.DailyT != nil && *r.DailyT <= -PairedCriticalT
}

type forecastPair struct {
	event, day            string
	yes                   bool
	probability, midpoint float64
	missing               string
}

func scorePairs(version string, at time.Time, rows []forecastPair) (PairedScores, error) {
	r := PairedScores{ModelVersion: version, AsOf: at, Predictions: len(rows), Missing: map[string]int{}}
	type loss struct {
		model, market float64
		n             int
	}
	groups := map[string]loss{}
	days := map[string]string{}
	for _, p := range rows {
		if p.missing != "" {
			r.Missing[p.missing]++
			continue
		}
		if p.event == "" || !finite(p.probability) || !finite(p.midpoint) || p.probability < 0 || p.probability > 1 || p.midpoint < 0 || p.midpoint > 1 {
			return PairedScores{}, errors.New("invalid forecast pair")
		}
		y := 0.0
		if p.yes {
			y = 1
		}
		g := groups[p.event]
		g.model += math.Pow(p.probability-y, 2)
		g.market += math.Pow(p.midpoint-y, 2)
		g.n++
		groups[p.event] = g
		days[p.event] = p.day
		r.Matched++
	}
	r.Events = len(groups)
	if r.Events == 0 {
		return r, nil
	}
	var model, market float64
	daily := map[string][]float64{}
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		g := groups[key]
		model += g.model / float64(g.n)
		market += g.market / float64(g.n)
		daily[days[key]] = append(daily[days[key]], (g.model-g.market)/float64(g.n))
	}
	r.Days, r.DailyT = len(daily), dailyT(daily)
	model /= float64(r.Events)
	market /= float64(r.Events)
	r.ModelBrier, r.MarketBrier, r.Difference = &model, &market, new(model-market)
	return r, nil
}

// dailyT is the t of the mean daily difference, each day weighted equally.
func dailyT(daily map[string][]float64) *float64 {
	n := float64(len(daily))
	if n < 2 {
		return nil
	}
	means := make([]float64, 0, len(daily))
	sum := 0.0
	for _, day := range slices.Sorted(maps.Keys(daily)) {
		m := 0.0
		for _, d := range daily[day] {
			m += d
		}
		m /= float64(len(daily[day]))
		means = append(means, m)
		sum += m
	}
	mean, squares := sum/n, 0.0
	for _, m := range means {
		squares += (m - mean) * (m - mean)
	}
	if squares == 0 {
		return nil
	}
	return new(mean / math.Sqrt(squares/(n-1)/n))
}

// PairedHistory deliberately has no DOL history reader. Revised values
// cannot substitute for settled exchange outcomes.
type PairedHistory interface {
	WeatherHistory
	KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error)
	KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error)
	ResultReader
}

// CompareForecasts scores every forecast model against the market. It selects
// before looking for a usable book or a result. A later forecast cannot rescue
// a missing benchmark for the first one.
func CompareForecasts(ctx context.Context, h PairedHistory, at time.Time) ([]PairedScores, error) {
	return compareForecasts(ctx, h, at, WeatherModelVersion, WeatherModelVersionV2, ClaimsModelVersion)
}

// ForecastBeatsMarket says whether one forecast model has beaten the market's
// price as of at (PairedScores.BeatsMarket). A model with no comparison has not.
func ForecastBeatsMarket(ctx context.Context, h PairedHistory, version string, at time.Time) (bool, error) {
	if h == nil || version == "" {
		return false, errors.New("comparison with the market needs a history and a model version")
	}
	reports, err := compareForecasts(ctx, h, at, version)
	if err != nil {
		return false, err
	}
	return reports[0].BeatsMarket(), nil
}

func compareForecasts(ctx context.Context, h PairedHistory, at time.Time, versions ...string) ([]PairedScores, error) {
	if at.IsZero() {
		return nil, errors.New("missing paired score cutoff")
	}
	weather, err := h.KalshiWeatherPredictions(ctx, at)
	if err != nil {
		return nil, err
	}
	claims, err := h.KalshiClaimsPredictions(ctx, at)
	if err != nil {
		return nil, err
	}
	markets, err := h.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		return nil, err
	}
	settled, err := h.KalshiWeatherSettlements(ctx, at)
	if err != nil {
		return nil, err
	}
	fallback := map[string]storage.KalshiResult{}
	for _, s := range settled {
		outcome := storage.KalshiOutcomeNo
		if s.Yes {
			outcome = storage.KalshiOutcomeYes
		}
		fallback[s.MarketTicker] = storage.KalshiResult{MarketTicker: s.MarketTicker, Outcome: outcome, ObservedAt: s.ObservedAt, SettledAt: s.SettledAt}
	}
	events := map[string]string{}
	for _, m := range markets {
		events[m.Ticker] = m.EventTicker
	}
	type prediction = storage.KalshiWeatherPrediction
	selected := map[string]map[string]prediction{}
	for _, version := range versions {
		selected[version] = map[string]prediction{}
	}
	add := func(p prediction) {
		group := selected[p.ModelVersion]
		if group == nil || p.RecordedAt.After(at) || p.AsOf.After(p.RecordedAt) || !p.RecordedAt.Before(p.CloseTime) {
			return
		}
		old, ok := group[p.MarketTicker]
		if !ok || p.RecordedAt.Before(old.RecordedAt) || p.RecordedAt.Equal(old.RecordedAt) && p.ID < old.ID {
			group[p.MarketTicker] = p
		}
	}
	for _, p := range weather {
		add(p)
	}
	for _, p := range claims {
		add(prediction(p))
	}
	var reports []PairedScores
	for _, version := range versions {
		group := selected[version]
		var rows []forecastPair
		for _, ticker := range slices.Sorted(maps.Keys(group)) {
			p := group[ticker]
			row := forecastPair{event: events[ticker], day: p.CloseTime.UTC().Format(time.DateOnly), probability: p.Probability}
			if row.event == "" && version != ClaimsModelVersion {
				row.event = weatherEvent(ticker)
			}
			result, ok, err := h.KalshiResultAsOf(ctx, ticker, at)
			if err != nil {
				return nil, err
			}
			if !ok && version != ClaimsModelVersion {
				result, ok = fallback[ticker]
			}
			if ok && result.MarketTicker != ticker {
				return nil, errors.New("foreign result for paired score")
			}
			switch {
			case !ok || result.ObservedAt.After(at) || result.SettledAt.After(at):
				row.missing = "pending"
			case result.Outcome != storage.KalshiOutcomeYes && result.Outcome != storage.KalshiOutcomeNo:
				row.missing = "unscored"
			case result.SettledAt.Before(p.CloseTime) || result.SettledAt.After(result.ObservedAt):
				row.missing = "invalid settlement clock"
			case row.event == "":
				row.missing = "missing event"
			default:
				row.yes = result.Outcome == storage.KalshiOutcomeYes
				row.midpoint, row.missing = pairedMidpoint(p)
			}
			rows = append(rows, row)
		}
		r, err := scorePairs(version, at, rows)
		if err != nil {
			return nil, err
		}
		reports = append(reports, r)
	}
	return reports, nil
}

// weatherEvent is the event in a daily high ticker, KXHIGHDEN-26DEC24 in
// KXHIGHDEN-26DEC24-B40.5. Forecast cities whose markets are not collected
// have no stored market to name it.
func weatherEvent(ticker string) string {
	i := strings.LastIndexByte(ticker, '-')
	if i < 0 || !strings.HasPrefix(ticker, "KXHIGH") || strings.Count(ticker, "-") != 2 {
		return ""
	}
	return ticker[:i]
}

func pairedMidpoint(p storage.KalshiWeatherPrediction) (float64, string) {
	b := p.Benchmark
	if b == nil {
		return 0, "not captured"
	}
	switch b.Status {
	case "missing", "stale", "one_sided":
		return 0, b.Status
	case "fresh":
		age := p.AsOf.Sub(b.ObservedAt)
		if age >= 0 && age <= storage.ForecastBookMaxAge && age.Microseconds() == b.AgeMicros && b.BidMicros > 0 && b.BidMicros < b.AskMicros && b.AskMicros < dollarMicros && b.MidpointMicros == float64(b.BidMicros+b.AskMicros)/2 {
			return b.MidpointMicros / float64(dollarMicros), ""
		}
	}
	return 0, "invalid benchmark"
}
