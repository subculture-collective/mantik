package kalshi

import (
	"encoding/hex"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

var (
	naturalStart  = time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	naturalEnd    = time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	naturalCutoff = time.Date(2027, 2, 16, 0, 0, 0, 0, time.UTC)
)

func inWindow(t time.Time) bool { return !t.Before(naturalStart) && t.Before(naturalEnd) }

func validObservationHash(h string) bool {
	b, err := hex.DecodeString(h)
	return err == nil && len(b) == 32
}

type ObservationInput struct {
	Origin  string
	Weather []storage.KalshiWeatherPrediction
	Claims  []storage.KalshiClaimsPrediction
	Markets []storage.KalshiMarket
	Events  []storage.KalshiEvent
	Books   []storage.KalshiOrderBook
	Trades  []storage.KalshiTrade
	Results []storage.KalshiResult
}

type ObservationReport struct {
	PairedScores
	DistinctEvents, SettledEvents, PendingEvents, UnscoredEvents int
	MatchedIDs                                                   []string
	Sparse                                                       bool
	Interval95                                                   *[2]float64
	BenchmarkExclusions, ExecutionCounts                         map[string]int
	Selected                                                     []selection
}
type selection struct {
	Prediction                                       storage.KalshiWeatherPrediction
	Event, MarketHash, BenchmarkReason, ResultReason string
	Results                                          []storage.KalshiResult
	CalibrationEligible                              bool
	Simulations                                      []probe
}

func (in ObservationInput) settlement(p storage.KalshiWeatherPrediction, s *selection) string {
	reason := "pending"
	for _, r := range in.Results {
		if r.MarketTicker != p.MarketTicker || !r.ObservedAt.Before(naturalCutoff) {
			continue
		}
		s.Results = append(s.Results, r)
		if reason != "" && reason != "pending" {
			continue
		}
		parsed, err := storage.NewKalshiResult(r.Original, r.SHA256, r.Source, r.ObservedAt)
		switch {
		case r.Outcome == storage.KalshiOutcomeUnscored:
			reason = "unscored"
		case r.SettledAt.Before(p.CloseTime) || r.ObservedAt.Before(r.SettledAt):
			reason = "invalid settlement clock"
		case err != nil || parsed.MarketTicker != r.MarketTicker || parsed.Outcome != r.Outcome || !parsed.SettledAt.Equal(r.SettledAt) || !parsed.Scored():
			reason = "unscored"
		case s.Results[0].Outcome != r.Outcome:
			reason = "contradictory"
		default:
			reason = ""
		}
	}
	return reason
}

func (in ObservationInput) Reports() ([]ObservationReport, error) {
	if in.Origin != "natural" && in.Origin != "synthetic" {
		return nil, errors.New("expected natural or synthetic origin")
	}
	// Index the high-volume streams once for both sides and all versions.
	books := map[string][]storage.KalshiOrderBook{}
	for _, b := range in.Books {
		books[b.MarketTicker] = append(books[b.MarketTicker], b)
	}
	trades := map[string][]storage.KalshiTrade{}
	for _, t := range in.Trades {
		trades[t.MarketTicker] = append(trades[t.MarketTicker], t)
	}
	var out []ObservationReport
	for _, version := range []string{WeatherModelVersion, WeatherModelVersionV2, ClaimsModelVersion} {
		selected := map[string]storage.KalshiWeatherPrediction{}
		add := func(p storage.KalshiWeatherPrediction) {
			if p.ModelVersion != version || !inWindow(p.RecordedAt) || !p.RecordedAt.Before(p.CloseTime) {
				return
			}
			old, ok := selected[p.MarketTicker]
			if !ok || p.RecordedAt.Before(old.RecordedAt) || p.RecordedAt.Equal(old.RecordedAt) && p.ID < old.ID {
				selected[p.MarketTicker] = p
			}
		}
		if version == ClaimsModelVersion {
			for _, p := range in.Claims {
				add(storage.KalshiWeatherPrediction(p))
			}
		} else {
			for _, p := range in.Weather {
				add(p)
			}
		}
		r := ObservationReport{BenchmarkExclusions: map[string]int{}, ExecutionCounts: map[string]int{}}
		groups := map[string][]forecastPair{}
		states := map[string]int{}
		var rows []forecastPair
		for _, ticker := range slices.Sorted(maps.Keys(selected)) {
			p := selected[ticker]
			if ticker == "" || p.ID == "" || p.AsOf.IsZero() || p.AsOf.After(p.RecordedAt) || p.Probability < 0 || p.Probability > 1 {
				return nil, errors.New("invalid selected forecast")
			}
			m := in.market(ticker, p.AsOf)
			s := selection{Prediction: p, Event: m.EventTicker, MarketHash: m.SHA256}
			mid, why := pairedMidpoint(p)
			if b := p.Benchmark; b != nil {
				switch {
				case b.ObservedAt.After(p.AsOf):
					why = "post-forecast"
				case b.Status == "fresh" && p.AsOf.Sub(b.ObservedAt) > storage.ForecastBookMaxAge:
					why = "stale"
				case b.Status == "fresh" && !validObservationHash(b.SHA256):
					why = "invalid benchmark"
				}
			}
			s.BenchmarkReason = why
			if why != "" {
				r.BenchmarkExclusions[why]++
			}
			s.ResultReason = in.settlement(p, &s)
			row := forecastPair{event: s.Event, probability: p.Probability, midpoint: mid, missing: s.ResultReason}
			state := 1
			if s.ResultReason == "pending" {
				state = 2
			}
			if s.ResultReason == "" {
				state = 3
				row.yes = s.Results[0].Outcome == storage.KalshiOutcomeYes
				row.missing = why
				s.CalibrationEligible = s.Event != ""
			}
			if s.Event == "" {
				row.missing = "missing event"
			} else {
				states[s.Event] = max(states[s.Event], state)
				if row.missing == "" {
					groups[s.Event] = append(groups[s.Event], row)
				}
			}
			stream := in
			stream.Books, stream.Trades = books[ticker], trades[ticker]
			for _, side := range []string{"yes", "no"} {
				for _, role := range []string{"maker", "taker"} {
					x := stream.simulate(s, side, role)
					r.ExecutionCounts[role+"/"+x.Reason]++
					s.Simulations = append(s.Simulations, x)
				}
			}
			r.Selected = append(r.Selected, s)
			rows = append(rows, row)
		}
		r.DistinctEvents = len(states)
		for _, v := range states {
			switch v {
			case 1:
				r.UnscoredEvents++
			case 2:
				r.PendingEvents++
			case 3:
				r.SettledEvents++
			}
		}
		scores, err := scorePairs(version, naturalCutoff, rows)
		if err != nil {
			return nil, err
		}
		r.PairedScores = scores
		r.MatchedIDs = slices.Sorted(maps.Keys(groups))
		r.Sparse = len(groups) < 2
		if !r.Sparse {
			var differences []float64
			for _, id := range r.MatchedIDs {
				one, err := scorePairs(version, naturalCutoff, groups[id])
				if err != nil {
					return nil, err
				}
				differences = append(differences, *one.Difference)
			}
			r.Interval95 = bootstrapEvents(differences)
		}
		out = append(out, r)
	}
	return out, nil
}

func bootstrapEvents(d []float64) *[2]float64 {
	rng := rand.New(rand.NewPCG(523, 507))
	samples := make([]float64, 10000)
	for i := range samples {
		for range d {
			samples[i] += d[rng.IntN(len(d))]
		}
		samples[i] /= float64(len(d))
	}
	slices.Sort(samples)
	return &[2]float64{samples[249], samples[9749]}
}
