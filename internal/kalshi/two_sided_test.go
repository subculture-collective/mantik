package kalshi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// twoSidedLevels bids 40 cents on each side, so each side's ask is 60 cents.
const twoSidedLevels = `{"yes_dollars":[["0.40","20"]],"no_dollars":[["0.40","20"]]}`

// twoSidedHistory holds 20 settled forecasts of 0.55, `yes` of which
// resolved YES, and the current forecast of 0.55 for ticker one minute
// before at. With 10 of 20 the calibrated probability is (10+1)/(20+2) = 0.5.
func twoSidedHistory(at time.Time, ticker string, closeAt time.Time, settled, yes int) *weatherTestStore {
	w := &weatherTestStore{}
	for i := range settled {
		old := fmt.Sprintf("OLD-%d", i)
		p := WeatherPrediction{MarketTicker: old, ModelVersion: "calibrated-test", Probability: .55, AsOf: at.Add(-48 * time.Hour), CloseTime: at.Add(-25 * time.Hour), Evidence: []WeatherEvidence{{Original: "past forecast", SHA256: simHash("past forecast"), ObservedAt: at.Add(-48 * time.Hour)}}}
		raw, _ := json.Marshal(p)
		w.predictions = append(w.predictions, storage.KalshiWeatherPrediction{ID: simHash(string(raw)), MarketTicker: old, ModelVersion: p.ModelVersion, Probability: p.Probability, AsOf: p.AsOf, CloseTime: p.CloseTime, RecordedAt: at.Add(-47 * time.Hour), Payload: raw})
		result := "no"
		if i < yes {
			result = "yes"
		}
		when := at.Add(-24 * time.Hour)
		raw, _ = json.Marshal(map[string]any{"market": map[string]any{"ticker": old, "status": "finalized", "result": result, "close_time": p.CloseTime, "settlement_ts": when}})
		w.settlements = append(w.settlements, storage.KalshiWeatherSettlement{MarketTicker: old, Yes: i < yes, SettledAt: when, ObservedAt: at.Add(-23 * time.Hour), Original: string(raw), SHA256: simHash(string(raw))})
	}
	p := WeatherPrediction{ModelVersion: "calibrated-test", MarketTicker: ticker, Probability: .55, AsOf: at.Add(-time.Minute), CloseTime: closeAt, Evidence: []WeatherEvidence{{Original: "forecast", SHA256: simHash("forecast"), ObservedAt: at.Add(-time.Minute)}}}
	raw, _ := json.Marshal(p)
	w.predictions = append(w.predictions, storage.KalshiWeatherPrediction{ID: simHash(string(raw)), MarketTicker: ticker, ModelVersion: p.ModelVersion, Probability: p.Probability, AsOf: p.AsOf, CloseTime: p.CloseTime, RecordedAt: at.Add(-time.Minute), Payload: raw})
	return w
}

func testTwoSidedRecipe(t *testing.T, change func(*TwoSidedParameters, *SafetyConditions)) *TwoSidedRecipe {
	t.Helper()
	p := DefaultTwoSidedParameters()
	p.ModelVersion = "calibrated-test"
	safety := DefaultTwoSidedSafety()
	if change != nil {
		change(&p, &safety)
	}
	r, err := NewTwoSidedRecipe(p, RecipeScope{Series: []string{"KXLS"}}, safety, ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// twoSidedSnapshot is one market six hours before close with the 40-cent
// book, a calibrated probability of 0.5 and a $1,000 sleeve.
func twoSidedSnapshot(t *testing.T, levels string) RecipeSnapshot {
	t.Helper()
	at := cycleStart
	closeAt := at.Add(6 * time.Hour)
	w := twoSidedHistory(at, makerTicker, closeAt, 20, 10)
	return RecipeSnapshot{
		AsOf:      at,
		Markets:   []storage.KalshiMarket{longshotMarket(makerTicker, "KXLS-E1", longshotSeries, closeAt, at.Add(-2*time.Minute))},
		Books:     []storage.KalshiOrderBook{longshotBook(makerTicker, levels, at.Add(-time.Minute))},
		Events:    []SnapshotEvent{longshotEvent(t, "KXLS-E1", at.Add(-3*time.Minute))},
		Forecasts: w.predictions,
		Outcomes:  w.settlements,
		Sleeve:    SleeveState{CashMicros: 1000 * dollarMicros, Positions: map[string]int64{}},
	}
}

// decideOne runs the recipe and returns its one decision and its bids by side.
func decideOne(t *testing.T, r *TwoSidedRecipe, s RecipeSnapshot) (RecipeDecision, map[string]RecipeIntent) {
	t.Helper()
	d, err := RunRecipe(r, s)
	if err != nil || len(d) != 1 || d[0].Subject != makerTicker {
		t.Fatalf("decisions %+v, %v", d, err)
	}
	bids := map[string]RecipeIntent{}
	for _, in := range d[0].Intents {
		bids[in.Order.Side] = in
	}
	return d[0], bids
}

func TestTwoSidedQuotesBothSidesAroundTheCalibratedProbability(t *testing.T) {
	r := testTwoSidedRecipe(t, nil)
	d, bids := decideOne(t, r, twoSidedSnapshot(t, twoSidedLevels))
	if d.Reason != "yes:quoted;no:quoted" || len(bids) != 2 {
		t.Fatalf("decision %+v", d)
	}
	// Fair value 0.50 less the 3-cent half-spread leaves 47 cents for price
	// and fee bound: at 0.45 the bound is 1.74 cents (46 cents would cost
	// 47.74). Both sides alike.
	for _, side := range []string{"yes", "no"} {
		in := bids[side]
		if in.Order.Limit != "0.450000" || in.Order.Contracts != 10 || in.Order.Action != "buy" || !in.PostOnly || in.ReservedMicros != 10*467400 || in.FeeBoundMicros != 10*17400 || !in.ExpiresAt.Equal(cycleStart.Add(5*time.Minute)) {
			t.Fatalf("%s bid %+v", side, in)
		}
		if q := in.Maker; q == nil || q.CalibrationSamples != 20 || q.CalibratedProbability != .5 || q.CalibrationSHA256 == "" || q.PredictionID == "" || q.BookSHA256 == "" || q.Order != in.Order {
			t.Fatalf("%s provenance %+v", side, in.Maker)
		}
	}
	if bids["yes"].Order.ID == bids["no"].Order.ID {
		t.Fatal("both sides share an identifier")
	}
	// A repeated run asks for the same orders.
	if _, again := decideOne(t, r, twoSidedSnapshot(t, twoSidedLevels)); again["yes"].Order != bids["yes"].Order || again["no"].Order != bids["no"].Order {
		t.Fatal("repeat differs")
	}
}

func TestTwoSidedSkewsAgainstInventoryAndCapsIt(t *testing.T) {
	r := testTwoSidedRecipe(t, nil)

	// 10 YES held: fair moves 2 cents down. YES targets 45 cents (0.43 with
	// its fee bound); NO targets 49 cents (0.47), still below its unskewed 50.
	s := twoSidedSnapshot(t, twoSidedLevels)
	s.Sleeve.Positions[makerTicker+"/yes"] = 10
	d, bids := decideOne(t, r, s)
	if d.Reason != "yes:quoted;no:quoted" || bids["yes"].Order.Limit != "0.430000" || bids["no"].Order.Limit != "0.470000" || bids["yes"].Order.Contracts != 10 || bids["no"].Order.Contracts != 10 {
		t.Fatalf("skew %+v", d)
	}

	// At the 20-contract inventory cap the YES side stops; NO is skewed up
	// to its unskewed fair value of 50 cents (0.48 with its fee bound).
	s = twoSidedSnapshot(t, twoSidedLevels)
	s.Sleeve.Positions[makerTicker+"/yes"] = 20
	d, bids = decideOne(t, r, s)
	if d.Reason != "yes:inventory_cap;no:quoted" || len(bids) != 1 || bids["no"].Order.Limit != "0.480000" || bids["no"].Order.Contracts != 10 {
		t.Fatalf("cap %+v", d)
	}

	// 15 NO held: the NO bid may add only 5 before the cap.
	s = twoSidedSnapshot(t, twoSidedLevels)
	s.Sleeve.Positions[makerTicker+"/no"] = 15
	d, bids = decideOne(t, r, s)
	if d.Reason != "yes:quoted;no:quoted" || bids["no"].Order.Contracts != 5 || bids["yes"].Order.Contracts != 10 {
		t.Fatalf("partial cap %+v", d)
	}
}

func TestTwoSidedStaysInsideTheBookAndTheCaps(t *testing.T) {
	r := testTwoSidedRecipe(t, nil)

	// A NO bid of 0.62 puts the YES ask at 0.38: YES bids one cent below
	// it, never at or through it.
	d, bids := decideOne(t, r, twoSidedSnapshot(t, `{"yes_dollars":[["0.40","20"]],"no_dollars":[["0.62","20"]]}`))
	if d.Reason != "yes:quoted;no:quoted" || bids["yes"].Order.Limit != "0.370000" || bids["no"].Order.Limit != "0.450000" {
		t.Fatalf("crossing %+v", d)
	}

	// A $15 market cap leaves room for 15 contracts across both sides.
	small := testTwoSidedRecipe(t, func(_ *TwoSidedParameters, s *SafetyConditions) { s.MaxMarketMicros = 15 * dollarMicros })
	_, bids = decideOne(t, small, twoSidedSnapshot(t, twoSidedLevels))
	if bids["yes"].Order.Contracts+bids["no"].Order.Contracts != 15 {
		t.Fatalf("market cap %+v", bids)
	}

	// $5 of free cash buys 10 contracts at 46.74 cents a side, from the
	// side that would add to inventory first.
	s := twoSidedSnapshot(t, twoSidedLevels)
	s.Sleeve.CashMicros = 5 * dollarMicros
	s.Sleeve.Positions[makerTicker+"/yes"] = 1
	d, bids = decideOne(t, r, s)
	if total := bids["yes"].ReservedMicros + bids["no"].ReservedMicros; total > 5*dollarMicros || bids["no"].Order.Contracts != 10 || bids["yes"].Order.Contracts >= bids["no"].Order.Contracts {
		t.Fatalf("cash %+v", d)
	}

	// A side already bid is left alone; both bid means no decision to make.
	s = twoSidedSnapshot(t, twoSidedLevels)
	s.Sleeve.Resting = []RestingIntent{{ID: "old-yes", MarketTicker: makerTicker, Side: "yes", Contracts: 10, ReservedMicros: 10 * 467400, ExpiresAt: cycleStart.Add(time.Minute)}}
	if d, bids = decideOne(t, r, s); d.Reason != "yes:intent_resting;no:quoted" || len(bids) != 1 {
		t.Fatalf("resting %+v", d)
	}
	s.Sleeve.Resting = append(s.Sleeve.Resting, RestingIntent{ID: "old-no", MarketTicker: makerTicker, Side: "no", Contracts: 10, ReservedMicros: 10 * 467400, ExpiresAt: cycleStart.Add(time.Minute)})
	if d, _ = decideOne(t, r, s); d.Reason != "quotes_resting" || len(d.Intents) != 0 {
		t.Fatalf("both resting %+v", d)
	}
}

func TestTwoSidedQuotesOnlyWhereCalibrationAllows(t *testing.T) {
	r := testTwoSidedRecipe(t, nil)
	s := twoSidedSnapshot(t, twoSidedLevels)
	w := twoSidedHistory(cycleStart, makerTicker, cycleStart.Add(6*time.Hour), 19, 10)
	s.Forecasts, s.Outcomes = w.predictions, w.settlements
	if d, _ := decideOne(t, r, s); d.Reason != "calibration_unavailable" || len(d.Intents) != 0 {
		t.Fatalf("19 settled %+v", d)
	}
	// 19 of 20 YES calibrates to 20/22, above 90%: no quote.
	s = twoSidedSnapshot(t, twoSidedLevels)
	w = twoSidedHistory(cycleStart, makerTicker, cycleStart.Add(6*time.Hour), 20, 19)
	s.Forecasts, s.Outcomes = w.predictions, w.settlements
	if d, _ := decideOne(t, r, s); d.Reason != "probability_out_of_range" {
		t.Fatalf("out of range %+v", d)
	}
	// A stale book is not quoted.
	s = twoSidedSnapshot(t, twoSidedLevels)
	s.Books[0].ObservedAt = cycleStart.Add(-time.Hour)
	if d, _ := decideOne(t, r, s); d.Reason != "fresh_depth_unavailable" {
		t.Fatalf("stale book %+v", d)
	}
}

func TestTwoSidedRefusesWeakerDeclarations(t *testing.T) {
	for name, change := range map[string]func(*TwoSidedParameters, *SafetyConditions){
		"calibration": func(p *TwoSidedParameters, _ *SafetyConditions) { p.MinimumBucketSettled = 19 },
		"half-spread": func(p *TwoSidedParameters, _ *SafetyConditions) { p.HalfSpreadMicros = 0 },
		"skew":        func(p *TwoSidedParameters, _ *SafetyConditions) { p.SkewMicrosPerContract = -1 },
		"inventory":   func(p *TwoSidedParameters, _ *SafetyConditions) { p.MaxInventoryContracts = p.MaxContracts - 1 },
		"stale":       func(p *TwoSidedParameters, s *SafetyConditions) { s.MaxForecastAge = p.MaximumAge - time.Second },
		"no forecast": func(_ *TwoSidedParameters, s *SafetyConditions) { s.MaxForecastAge = 0 },
		"lifetime":    func(p *TwoSidedParameters, _ *SafetyConditions) { p.Lifetime = 2 * time.Hour },
		"probability": func(p *TwoSidedParameters, _ *SafetyConditions) { p.MinimumProbability = .05 },
		"model":       func(p *TwoSidedParameters, _ *SafetyConditions) { p.ModelVersion = "" },
	} {
		p, safety := DefaultTwoSidedParameters(), DefaultTwoSidedSafety()
		change(&p, &safety)
		if _, err := NewTwoSidedRecipe(p, RecipeScope{Series: []string{"KXLS"}}, safety, ProspectiveKalshiEventEvaluation()); err == nil {
			t.Fatal(name, "was accepted")
		}
	}
	def, err := DefaultTwoSidedRecipe()
	if err != nil || def.Spec().Label() != "kalshi-weather-two-sided-v1" || !def.Spec().Scope.Contains("KXHIGHNY-26DEC14-B45") {
		t.Fatal(def, err)
	}
	// Every parameter is part of the identity.
	other, err := NewTwoSidedRecipe(func() TwoSidedParameters { p := DefaultTwoSidedParameters(); p.HalfSpreadMicros++; return p }(), def.Spec().Scope, DefaultTwoSidedSafety(), ProspectiveKalshiEventEvaluation())
	if err != nil || other.identity == def.identity {
		t.Fatal("half-spread is not part of the identity", err)
	}
}

// twoSidedStore is the memory store with a weather history read as of the
// clock it is asked at.
type twoSidedStore struct {
	cycleStore
	w *weatherTestStore
}

func (s twoSidedStore) KalshiWeatherPredictions(_ context.Context, at time.Time) ([]storage.KalshiWeatherPrediction, error) {
	var out []storage.KalshiWeatherPrediction
	for _, p := range s.w.predictions {
		if !p.RecordedAt.After(at) && !p.AsOf.After(at) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s twoSidedStore) KalshiWeatherSettlements(_ context.Context, at time.Time) ([]storage.KalshiWeatherSettlement, error) {
	var out []storage.KalshiWeatherSettlement
	for _, r := range s.w.settlements {
		if !r.ObservedAt.After(at) {
			out = append(out, r)
		}
	}
	return out, nil
}

// twoSidedCycleFixture stores the market with the 40-cent book and the
// history, and opens a sleeve running the recipe with the maker fill pass.
func twoSidedCycleFixture(t *testing.T) (twoSidedStore, CycleOptions) {
	t.Helper()
	ctx := context.Background()
	closeAt := cycleStart.Add(6 * time.Hour)
	s := twoSidedStore{cycleStore{storage.NewMemory()}, twoSidedHistory(cycleStart, makerTicker, closeAt, 20, 10)}
	if _, err := s.RecordKalshiData(ctx, []storage.KalshiMarket{longshotMarket(makerTicker, "KXLS-E1", longshotSeries, closeAt, cycleStart.Add(-2*time.Minute))}, []storage.KalshiOrderBook{longshotBook(makerTicker, twoSidedLevels, cycleStart.Add(-time.Minute))}); err != nil {
		t.Fatal(err)
	}
	record, err := longshotEvent(t, "KXLS-E1", cycleStart.Add(-3*time.Minute)).StorageRecord()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiEvents(ctx, []storage.KalshiEvent{record}); err != nil {
		t.Fatal(err)
	}
	opts := cycleBook(t, s.cycleStore, testTwoSidedRecipe(t, nil))
	opts.MakerFills = FillMakersFromPrints
	return s, opts
}

func twoSidedCycle(t *testing.T, s twoSidedStore, opts CycleOptions, now time.Time) (CycleReport, *PaperBook) {
	t.Helper()
	ctx := context.Background()
	p, err := OpenPaperBook(ctx, s, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	report, err := RunCycle(ctx, s, p, opts, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	return report, p
}

// activeBids lists a sleeve's active post-only bids as side -> limit.
func activeBids(p *PaperBook) map[string][]string {
	out := map[string][]string{}
	for _, q := range sleeveReport(p).MakerOrders {
		if q.Active {
			out[q.Order.Side] = append(out[q.Order.Side], q.Order.Limit)
		}
	}
	return out
}

func TestTwoSidedBothSidesFillAndNetAtADollar(t *testing.T) {
	s, opts := twoSidedCycleFixture(t)
	r, p := twoSidedCycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 2 || r.Sleeves[0].Stopped != "" {
		t.Fatalf("first cycle %+v", r.Sleeves[0])
	}
	// A taker of NO at YES 0.45 hits the YES bid; a taker of YES at NO 0.45
	// (YES 0.55) hits the NO bid. Nothing was displayed at 0.45 ahead of them.
	recordPrint(t, s.cycleStore, "t1", cycleStart.Add(time.Minute), "0.45", "10.00", "no")
	recordPrint(t, s.cycleStore, "t2", cycleStart.Add(2*time.Minute), "0.55", "10.00", "yes")
	r, p = twoSidedCycle(t, s, opts, cycleStart.Add(3*time.Minute))
	rep := sleeveReport(p)
	if r.Sleeves[0].MakerFilled != 2 || rep.Positions[makerTicker+"/yes"] != 0 || rep.Positions[makerTicker+"/no"] != 0 || rep.NettedMicros != 10*dollarMicros {
		t.Fatalf("both sides %+v %+v", r.Sleeves[0], rep)
	}
	// The 10 pairs cost $9 and returned $10; the quadratic series charges
	// makers nothing. Flat again, the sleeve bids both sides afresh.
	if rep.CashMicros != 1001*dollarMicros {
		t.Fatalf("cash %d", rep.CashMicros)
	}
	if bids := activeBids(p); len(r.Sleeves[0].Placed) != 2 || len(bids["yes"]) != 1 || len(bids["no"]) != 1 {
		t.Fatalf("requote %+v %v", r.Sleeves[0], bids)
	}
	assertReplays(t, s.cycleStore, p)
}

func TestTwoSidedOneSideFillsAndTheNextBidLeansAgainstIt(t *testing.T) {
	s, opts := twoSidedCycleFixture(t)
	twoSidedCycle(t, s, opts, cycleStart)
	recordPrint(t, s.cycleStore, "t1", cycleStart.Add(time.Minute), "0.45", "10.00", "no")
	r, p := twoSidedCycle(t, s, opts, cycleStart.Add(3*time.Minute))
	rep := sleeveReport(p)
	if r.Sleeves[0].MakerFilled != 1 || rep.Positions[makerTicker+"/yes"] != 10 || rep.NettedMicros != 0 {
		t.Fatalf("one side %+v %+v", r.Sleeves[0], rep)
	}
	// The NO bid at 0.45 still rests; the new YES bid leans 2 cents lower.
	bids := activeBids(p)
	if len(r.Sleeves[0].Placed) != 1 || len(bids["no"]) != 1 || bids["no"][0] != "0.450000" || len(bids["yes"]) != 1 || bids["yes"][0] != "0.430000" {
		t.Fatalf("lean %+v %v", r.Sleeves[0], bids)
	}
	assertReplays(t, s.cycleStore, p)
}

func TestTwoSidedDecisionStaysInsideTheBookCap(t *testing.T) {
	s, opts := twoSidedCycleFixture(t)
	opts.BookRiskFraction = .001 // $10 of a $10,000 book
	opts.BookLossBrakeFraction = .001
	r, _ := twoSidedCycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 0 || len(r.Sleeves[0].Refused) != 1 || r.Sleeves[0].Refused[0].Reason != "book_cap" {
		t.Fatalf("book cap %+v", r.Sleeves[0])
	}
}
