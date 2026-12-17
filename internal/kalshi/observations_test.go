package kalshi

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func observationFixture(t *testing.T) ObservationInput {
	t.Helper()
	b, err := os.ReadFile("testdata/observations.json")
	if err != nil {
		t.Fatal(err)
	}
	var in ObservationInput
	if err = json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	return in
}
func reportFixture(t *testing.T, in ObservationInput) ObservationReport {
	t.Helper()
	a, err := in.Reports()
	if err != nil {
		t.Fatal(err)
	}
	b, err := in.Reports()
	if err != nil || !reflect.DeepEqual(a, b) || len(a) != 3 {
		t.Fatal("replay differs")
	}
	return a[0]
}
func TestObservationEconomics(t *testing.T) {
	in := observationFixture(t)
	r := reportFixture(t, in)
	x := r.Selected[0].Simulations
	if !r.Sparse || r.Interval95 != nil || r.Events != 1 || !r.Selected[0].CalibrationEligible || r.ExecutionCounts["maker/no-fill"] != 1 || x[0].Reason != "partial-fill" || x[0].QueueAhead != "1" || x[0].Fee != 4200 || *x[0].MidpointPnL != 65800 || *x[0].SettlementPnL != 595800 || x[1].Contracts != 2 || x[1].Entry != 500000 || x[1].Fee != 35000 || x[3].Contracts != 1 {
		t.Fatalf("%+v", r)
	}
	in.Events[0].ObservedAt = naturalStart.Add(6 * time.Minute)
	if reportFixture(t, in).ExecutionCounts["maker/unavailable-fee"] != 1 {
		t.Fatal("future fee")
	}
	in.Books = in.Books[1:]
	if reportFixture(t, in).ExecutionCounts["maker/post-clock"] != 2 {
		t.Fatal("future placement")
	}
	in.Books = nil
	if reportFixture(t, in).ExecutionCounts["taker/missing-depth"] != 2 {
		t.Fatal("missing depth")
	}
}
func TestObservationSelection(t *testing.T) {
	in := observationFixture(t)
	p := in.Weather[0]
	p.ID = "b"
	in.Weather = append(in.Weather, p)
	bad := *p.Benchmark
	bad.ObservedAt = p.AsOf.Add(time.Second)
	in.Weather[0].Benchmark = &bad
	in.Results[0].ObservedAt = naturalCutoff
	r := reportFixture(t, in)
	if r.Predictions != 1 || r.Selected[0].Prediction.ID != "a" || r.PendingEvents != 1 || r.BenchmarkExclusions["post-forecast"] != 1 || r.Difference != nil {
		t.Fatal(r)
	}
	in.Results[0].ObservedAt = p.AsOf
	if reportFixture(t, in).UnscoredEvents != 1 {
		t.Fatal("premature settlement")
	}
	in.Weather[0].RecordedAt = naturalEnd
	in.Weather[1].RecordedAt = naturalStart.Add(-time.Second)
	if reportFixture(t, in).Predictions != 0 {
		t.Fatal("outside window")
	}
}
func TestObservationEventWeights(t *testing.T) {
	in := observationFixture(t)
	for i, ticker := range []string{"KXA-E-B", "KXA-F-A"} {
		p, m, r := in.Weather[0], in.Markets[0], in.Results[0]
		r.Original = strings.ReplaceAll(r.Original, p.MarketTicker, ticker)
		r.SHA256 = simHash(r.Original)
		p.ID, p.MarketTicker, m.Ticker, r.MarketTicker = ticker, ticker, ticker, ticker
		if i == 1 {
			m.EventTicker = "KXA-F"
			p.Probability = 0
		}
		in.Weather = append(in.Weather, p)
		in.Markets = append(in.Markets, m)
		in.Results = append(in.Results, r)
	}
	c := storage.KalshiClaimsPrediction(in.Weather[0])
	c.ModelVersion = ClaimsModelVersion
	in.Claims = append(in.Claims, c)
	r := reportFixture(t, in)
	if r.Events != 2 || r.Matched != 3 || *r.ModelBrier != .53125 || r.Sparse || math.Abs(r.Interval95[0]+.24) > 1e-9 || math.Abs(r.Interval95[1]-.6975) > 1e-9 {
		t.Fatal(r)
	}
	reports, _ := in.Reports()
	if reports[1].Predictions != 0 || reports[2].Events != 1 {
		t.Fatal("mixed families")
	}
}

func TestObservationExclusions(t *testing.T) {
	in := observationFixture(t)
	p := in.Weather[0]
	p.Benchmark.ObservedAt = p.AsOf.Add(-16 * time.Minute)
	if r := reportFixture(t, in); r.BenchmarkExclusions["stale"] != 1 || r.SettledEvents != 1 || r.Events != 0 {
		t.Fatal(r)
	}
	in.Weather[0].Benchmark = nil
	if r := reportFixture(t, in); r.BenchmarkExclusions["not captured"] != 1 || r.Events != 0 {
		t.Fatal(r)
	}
	r := in.Results[0]
	r.Outcome = "no"
	r.Original = strings.NewReplacer(`"result":"yes"`, `"result":"no"`, `"1.0000"`, `"0.0000"`).Replace(r.Original)
	r.SHA256 = simHash(r.Original)
	in.Results = append(in.Results, r)
	s := reportFixture(t, in).Selected[0]
	if s.ResultReason != "contradictory" || s.CalibrationEligible || s.Simulations[0].SettlementPnL != nil {
		t.Fatal(s)
	}
}
