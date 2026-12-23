package kalshi

import (
	"context"
	"math"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestScorePairsEqualEventWeight(t *testing.T) {
	// Two strikes have losses 0 and .25, then one strike has loss 1.
	// The benchmark loses .25 on each strike.
	rows := []forecastPair{
		{event: "A", yes: true, probability: 1, midpoint: .5},
		{event: "A", probability: .5, midpoint: .5},
		{event: "B", probability: 1, midpoint: .5},
		{missing: "pending"},
	}
	got, err := scorePairs("v", time.Now(), rows)
	if err != nil || got.Predictions != 4 || got.Matched != 3 || got.Events != 2 || got.Missing["pending"] != 1 || *got.ModelBrier != .5625 || *got.MarketBrier != .25 || *got.Difference != .3125 {
		t.Fatal(got, err)
	}
	empty, err := scorePairs("v", time.Now(), nil)
	if err != nil || empty.Difference != nil || empty.ModelBrier != nil || empty.MarketBrier != nil {
		t.Fatal(empty, err)
	}
	rows[0].midpoint = math.NaN()
	if _, err := scorePairs("v", time.Now(), rows); err == nil {
		t.Fatal("accepted NaN")
	}
}

type pairedFixture struct {
	claims      []storage.KalshiClaimsPrediction
	settlements []storage.KalshiWeatherSettlement
	predictions []storage.KalshiWeatherPrediction
	results     map[string]storage.KalshiResult
}

func (f pairedFixture) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return f.predictions, nil
}
func (f pairedFixture) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return f.settlements, nil
}
func (f pairedFixture) KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error) {
	return f.claims, nil
}
func (f pairedFixture) KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error) {
	var out []storage.KalshiMarket
	for _, c := range f.claims {
		out = append(out, storage.KalshiMarket{Ticker: c.MarketTicker, EventTicker: "WEEK"})
	}
	for _, p := range f.predictions {
		out = append(out, storage.KalshiMarket{Ticker: p.MarketTicker, EventTicker: "CITY-DAY"})
	}
	return out, nil
}
func (f pairedFixture) KalshiResultAsOf(_ context.Context, t string, _ time.Time) (storage.KalshiResult, bool, error) {
	r, ok := f.results[t]
	return r, ok, nil
}

func TestPairedCutoff(t *testing.T) {
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	closeAt := now.Add(-time.Hour)
	f := pairedFixture{results: map[string]storage.KalshiResult{}}
	for _, ticker := range []string{"A", "VOID", "LATE", "MISSING"} {
		at := closeAt.Add(-time.Hour)
		p := storage.KalshiWeatherPrediction{ID: "first", ModelVersion: WeatherModelVersion, MarketTicker: ticker, Probability: .75, AsOf: at, RecordedAt: at, CloseTime: closeAt}
		if ticker == "A" {
			p.Benchmark = &storage.KalshiBenchmark{Status: "fresh", ObservedAt: at, BidMicros: 400000, AskMicros: 600000, MidpointMicros: 500000}
		}
		f.predictions = append(f.predictions, p)
		if ticker == "A" {
			p.Probability = 0
			p.ID = "later"
			p.RecordedAt = at.Add(time.Minute)
			f.predictions = append(f.predictions, p)
			p.ModelVersion = WeatherModelVersionV2
			f.predictions = append(f.predictions, p)
		}
		r := storage.KalshiResult{MarketTicker: ticker, SettledAt: closeAt, ObservedAt: now, Outcome: storage.KalshiOutcomeYes}
		if ticker == "VOID" {
			r.Outcome = storage.KalshiOutcomeUnscored
		}
		if ticker == "LATE" {
			r.ObservedAt = now.Add(time.Second)
		}
		f.results[ticker] = r
	}
	reports, err := CompareForecasts(t.Context(), f, now)
	if err != nil {
		t.Fatal(err)
	}
	v := reports[0]
	if v.Predictions != 4 || v.Matched != 1 || v.Missing["not captured"] != 1 || *v.MarketBrier != .25 || v.Missing["pending"] != 1 || v.Missing["unscored"] != 1 || *v.ModelBrier != .0625 || *reports[1].ModelBrier != 1 || reports[2].Difference != nil {
		t.Fatal(reports)
	}
}

func TestPairedClaimsAndWeatherFallback(t *testing.T) {
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	closeAt := at.Add(time.Hour)
	b := &storage.KalshiBenchmark{Status: "fresh", BidMicros: 200000, AskMicros: 300000, MidpointMicros: 250000, ObservedAt: at}
	p := storage.KalshiWeatherPrediction{ID: "first", MarketTicker: "WX", AsOf: at, RecordedAt: at, CloseTime: closeAt, ModelVersion: WeatherModelVersion, Benchmark: b, Probability: .5}
	c := storage.KalshiClaimsPrediction(p)
	c.ModelVersion = ClaimsModelVersion
	c.MarketTicker = "CLAIM"
	f := pairedFixture{predictions: []storage.KalshiWeatherPrediction{p}, claims: []storage.KalshiClaimsPrediction{c}, settlements: []storage.KalshiWeatherSettlement{{MarketTicker: "WX", Yes: true, SettledAt: closeAt, ObservedAt: closeAt}}, results: map[string]storage.KalshiResult{"CLAIM": {MarketTicker: "CLAIM", Outcome: storage.KalshiOutcomeNo, SettledAt: closeAt, ObservedAt: closeAt}}}
	reports, err := CompareForecasts(t.Context(), f, closeAt)
	if err != nil || reports[0].Matched != 1 || reports[2].Matched != 1 || *reports[0].Difference != -.3125 || *reports[2].Difference != .1875 {
		t.Fatal(reports, err)
	}
	later := c
	later.RecordedAt = at.Add(time.Minute)
	f.claims = append(f.claims, later)
	for _, status := range []string{"missing", "one_sided", "stale"} {
		f.claims[0].Benchmark = &storage.KalshiBenchmark{Status: status}
		reports, err = CompareForecasts(t.Context(), f, closeAt)
		if err != nil || reports[2].Missing[status] != 1 || reports[2].Difference != nil {
			t.Fatal(reports, err)
		}
	}
	b.ObservedAt = at.Add(time.Microsecond)
	if _, reason := pairedMidpoint(p); reason != "invalid benchmark" {
		t.Fatal(reason)
	}
}

func TestForecastBeatsMarketCountsDaysNotEvents(t *testing.T) {
	base := time.Date(2026, 11, 1, 15, 0, 0, 0, time.UTC)
	at := base.AddDate(0, 2, 0)
	// Each day has forecasts for two uncollected cities, so only the ticker
	// names their events. The model gives every outcome 60-70% and the
	// market 40%.
	build := func(days int, wrong bool) pairedFixture {
		var f pairedFixture
		for i := range days {
			clock := base.AddDate(0, 0, i)
			for j, series := range []string{"KXHIGHDEN", "KXHIGHLAX"} {
				p := storage.KalshiWeatherPrediction{ID: series + clock.Format(time.DateOnly), ModelVersion: WeatherModelVersionV2, MarketTicker: series + "-" + clock.Format("06Jan02") + "-B40.5", Probability: .6 + float64(i%2+j)/20, AsOf: clock, RecordedAt: clock, CloseTime: clock.Add(time.Hour),
					Benchmark: &storage.KalshiBenchmark{Status: "fresh", ObservedAt: clock, BidMicros: 390000, AskMicros: 410000, MidpointMicros: 400000}}
				f.predictions = append(f.predictions, p)
				f.settlements = append(f.settlements, storage.KalshiWeatherSettlement{MarketTicker: p.MarketTicker, Yes: !wrong, SettledAt: p.CloseTime, ObservedAt: p.CloseTime})
			}
		}
		return f
	}
	for _, c := range []struct {
		name  string
		days  int
		wrong bool
		want  bool
	}{{"enough days", MinimumPairedDays, false, true}, {"one day short", MinimumPairedDays - 1, false, false}, {"market closer", MinimumPairedDays, true, false}} {
		f := uncollectedFixture{build(c.days, c.wrong)}
		got, err := ForecastBeatsMarket(t.Context(), f, WeatherModelVersionV2, at)
		if err != nil || got != c.want {
			t.Fatal(c.name, got, err)
		}
		reports, err := CompareForecasts(t.Context(), f, at)
		if err != nil || reports[1].Events != 2*c.days || reports[1].Days != c.days || reports[1].DailyT == nil {
			t.Fatal(c.name, reports, err)
		}
	}
	if got, err := ForecastBeatsMarket(t.Context(), pairedFixture{}, WeatherModelVersion, at); err != nil || got {
		t.Fatal("a model with no record beat the market", got, err)
	}
	if weatherEvent("KXJOBLESSCLAIMS-26DEC24-T210000") != "" || weatherEvent("KXHIGHDEN-26DEC24") != "" {
		t.Fatal("named an event from a ticker that is not a daily high market")
	}
}

type uncollectedFixture struct{ pairedFixture }

func (uncollectedFixture) KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error) {
	return nil, nil
}
