package kalshi

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// PairedScores are diagnostic only. Each event contributes one mean loss,
// irrespective of how many strikes it listed.
type PairedScores struct {
	ModelVersion                        string
	AsOf                                time.Time
	Predictions, Matched, Events        int
	Missing                             map[string]int
	ModelBrier, MarketBrier, Difference *float64
}

type forecastPair struct {
	event                 string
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
		r.Matched++
	}
	r.Events = len(groups)
	if r.Events == 0 {
		return r, nil
	}
	var model, market float64
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		g := groups[key]
		model += g.model / float64(g.n)
		market += g.market / float64(g.n)
	}
	model /= float64(r.Events)
	market /= float64(r.Events)
	r.ModelBrier, r.MarketBrier, r.Difference = &model, &market, new(model-market)
	return r, nil
}

// PairedHistory deliberately has no DOL history reader. Revised values
// cannot substitute for settled exchange outcomes.
type PairedHistory interface {
	WeatherHistory
	KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error)
	KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error)
	ResultReader
}

// CompareForecasts selects before looking for a usable book or a result.
// A later forecast cannot rescue a missing benchmark for the first one.
func CompareForecasts(ctx context.Context, h PairedHistory, at time.Time) ([]PairedScores, error) {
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
	selected := map[string]map[string]prediction{WeatherModelVersion: {}, WeatherModelVersionV2: {}, ClaimsModelVersion: {}}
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
	for _, version := range []string{WeatherModelVersion, WeatherModelVersionV2, ClaimsModelVersion} {
		group := selected[version]
		var rows []forecastPair
		for _, ticker := range slices.Sorted(maps.Keys(group)) {
			p := group[ticker]
			row := forecastPair{event: events[ticker], probability: p.Probability}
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
