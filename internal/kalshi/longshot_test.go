package kalshi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const longshotSeries = `{"series":{"ticker":"KXLS","category":"Climate and Weather","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://www.weather.gov/"}]}}`

func longshotMarket(ticker, event, series string, closeAt, observed time.Time) storage.KalshiMarket {
	close := closeAt.UTC().Format(time.RFC3339)
	original := fmt.Sprintf(`{"markets":[{"ticker":%q,"event_ticker":%q,"status":"active","close_time":%q}]}`, ticker, event, close)
	return storage.KalshiMarket{Ticker: ticker, EventTicker: event, SeriesTicker: "KXLS", Status: "active", CloseTime: close, ResolutionSource: "NWS", ResolutionURL: "https://www.weather.gov/", ObservedAt: observed, Original: original, SHA256: simHash(original), SeriesOriginal: series, SeriesSHA256: simHash(series)}
}

func longshotBook(ticker, levels string, observed time.Time) storage.KalshiOrderBook {
	source := `{"orderbook_fp":` + levels + `}`
	return storage.KalshiOrderBook{MarketTicker: ticker, Book: json.RawMessage(levels), Original: source, SHA256: simHash(source), ObservedAt: observed}
}

func longshotEvent(t *testing.T, ticker string, observed time.Time) SnapshotEvent {
	t.Helper()
	raw := fmt.Sprintf(`{"event":{"event_ticker":%q,"series_ticker":"KXLS","mutually_exclusive":true,"fee_type_override":null,"fee_multiplier_override":null}}`, ticker)
	e, err := NewSnapshotEvent(EventObservation{Ticker: ticker, Original: raw, SHA256: simHash(raw), ObservedAt: observed})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// longshotFixture has one market whose YES ask is 5 cents (best NO bid
// 0.95) and whose NO ask is 97 cents (best YES bid 0.03), six hours before
// close, with a $100 sleeve.
func longshotFixture(t *testing.T) RecipeSnapshot {
	t.Helper()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	return RecipeSnapshot{
		AsOf:    at,
		Markets: []storage.KalshiMarket{longshotMarket("KXLS-E1-B1", "KXLS-E1", longshotSeries, at.Add(6*time.Hour), at.Add(-2*time.Minute))},
		Books:   []storage.KalshiOrderBook{longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.03","50"]],"no_dollars":[["0.90","5"],["0.95","40"]]}`, at.Add(-time.Minute))},
		Events:  []SnapshotEvent{longshotEvent(t, "KXLS-E1", at.Add(-3*time.Minute))},
		Sleeve:  SleeveState{CashMicros: 100 * dollarMicros},
	}
}

func testLongshotRecipe(t *testing.T, change func(*LongshotParameters)) *LongshotRecipe {
	t.Helper()
	p := DefaultLongshotParameters()
	if change != nil {
		change(&p)
	}
	r, err := NewLongshotRecipe(p, RecipeScope{Series: []string{"KXLS"}}, DefaultLongshotSafety(), ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLongshotBuysTheFavouriteAfterFees(t *testing.T) {
	snap := longshotFixture(t)
	for _, tc := range []struct {
		execution, limit string
		fee              int64
	}{
		// Maker: one cent above the best NO bid, below the 0.97 ask. Fee bound
		// 0.07 x 0.96 x 0.04 = 0.002688, rounded up to 0.0027.
		{"maker", "0.960000", 2700},
		// Taker: the NO ask, 0.97. Fee bound 0.07 x 0.97 x 0.03 = 0.002037 -> 0.0021.
		{"taker", "0.970000", 2100},
	} {
		t.Run(tc.execution, func(t *testing.T) {
			r := testLongshotRecipe(t, func(p *LongshotParameters) { p.Execution = tc.execution })
			d, err := RunRecipe(r, snap)
			if err != nil || len(d) != 1 || len(d[0].Intents) != 1 {
				t.Fatal(d, err)
			}
			if d[0].Subject != "KXLS-E1-B1" || d[0].Reason != "longshot_faded_"+tc.execution {
				t.Fatal(d[0])
			}
			in := d[0].Intents[0]
			o := in.Order
			// $10 market cap at worst-case $1 a contract allows 10 contracts.
			if o.Side != "no" || o.Action != "buy" || o.Limit != tc.limit || o.Contracts != 10 || !o.At.Equal(snap.AsOf) || in.PostOnly != (tc.execution == "maker") {
				t.Fatal(in)
			}
			price, _ := micros(tc.limit)
			if in.FeeBoundMicros != 10*tc.fee || in.ReservedMicros != 10*(price+tc.fee) || !in.ExpiresAt.Equal(snap.AsOf.Add(15*time.Minute)) {
				t.Fatal(in)
			}
			again, _ := RunRecipe(r, snap)
			if !reflect.DeepEqual(d, again) {
				t.Fatal("repeated run asked for a different order")
			}
		})
	}
}

func TestLongshotTakerFeeBoundCoversTheSimulatedFill(t *testing.T) {
	snap := longshotFixture(t)
	r := testLongshotRecipe(t, func(p *LongshotParameters) { p.Execution = "taker" })
	d, err := RunRecipe(r, snap)
	if err != nil || len(d) != 1 || len(d[0].Intents) != 1 {
		t.Fatal(d, err)
	}
	in := d[0].Intents[0]
	later := longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.03","50"]],"no_dollars":[["0.95","40"]]}`, snap.AsOf.Add(time.Minute))
	b := newSim(t)
	fills, err := b.Execute(context.Background(), simStore{snap.Markets, []storage.KalshiOrderBook{later}}, in.Order, later.ObservedAt, snap.Events[0].EventObservation)
	if err != nil || len(fills) != 1 || fills[0].Contracts != 10 || fills[0].PriceMicros != 970000 {
		t.Fatal(fills, err)
	}
	report := b.Report()
	if report.FeesMicros > in.FeeBoundMicros || 100*dollarMicros-report.CashMicros > in.ReservedMicros {
		t.Fatal("fill cost more than the intent reserved", report, in)
	}
}

func TestLongshotRecordsWhyEachMarketWasSkipped(t *testing.T) {
	cases := map[string]struct {
		change func(*RecipeSnapshot)
		params func(*LongshotParameters)
		reason string
	}{
		"settled": {change: func(s *RecipeSnapshot) { s.Sleeve.Settled = []string{"KXLS-E1-B1"} }, reason: "market_settled"},
		"held":    {change: func(s *RecipeSnapshot) { s.Sleeve.Positions = map[string]int64{"KXLS-E1-B1/no": 2} }, reason: "position_held"},
		"resting": {change: func(s *RecipeSnapshot) {
			s.Sleeve.Resting = []RestingIntent{{ID: "q", MarketTicker: "KXLS-E1-B1", Side: "no", Contracts: 1, ReservedMicros: dollarMicros}}
		}, reason: "intent_resting"},
		"not open": {change: func(s *RecipeSnapshot) { s.Markets[0].Status = "closed" }, reason: "market_not_open"},
		"stale market": {change: func(s *RecipeSnapshot) {
			s.Markets[0].ObservedAt = s.AsOf.Add(-time.Hour)
		}, reason: "stale_market"},
		"category": {change: func(s *RecipeSnapshot) {
			series := `{"series":{"ticker":"KXLS","category":"Politics","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://www.weather.gov/"}]}}`
			s.Markets[0].SeriesOriginal, s.Markets[0].SeriesSHA256 = series, simHash(series)
		}, reason: "category_out_of_scope"},
		"no settlement source": {change: func(s *RecipeSnapshot) {
			series := `{"series":{"ticker":"KXLS","category":"Economics","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[]}}`
			s.Markets[0].SeriesOriginal, s.Markets[0].SeriesSHA256 = series, simHash(series)
		}, reason: "settled_by_judgement"},
		"settled by kalshi": {change: func(s *RecipeSnapshot) {
			series := `{"series":{"ticker":"KXLS","categories":["Financials"],"fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"Kalshi","url":"https://kalshi.com/rules"}]}}`
			s.Markets[0].SeriesOriginal, s.Markets[0].SeriesSHA256 = series, simHash(series)
		}, reason: "settled_by_judgement"},
		"closed": {change: func(s *RecipeSnapshot) {
			s.Markets[0] = longshotMarket("KXLS-E1-B1", "KXLS-E1", longshotSeries, s.AsOf, s.AsOf.Add(-time.Minute))
		}, reason: "market_closed"},
		"too early": {change: func(s *RecipeSnapshot) {
			s.Markets[0] = longshotMarket("KXLS-E1-B1", "KXLS-E1", longshotSeries, s.AsOf.Add(25*time.Hour), s.AsOf.Add(-time.Minute))
		}, reason: "outside_close_window"},
		"no event":   {change: func(s *RecipeSnapshot) { s.Events = nil }, reason: "fee_evidence_unavailable"},
		"no book":    {change: func(s *RecipeSnapshot) { s.Books = nil }, reason: "fresh_book_unavailable"},
		"stale book": {change: func(s *RecipeSnapshot) { s.Books[0].ObservedAt = s.AsOf.Add(-time.Hour) }, reason: "fresh_book_unavailable"},
		"one-sided": {change: func(s *RecipeSnapshot) {
			s.Books[0] = longshotBook("KXLS-E1-B1", `{"yes_dollars":[],"no_dollars":[["0.95","40"]]}`, s.AsOf)
		}, reason: "one_sided_book"},
		"no longshot": {change: func(s *RecipeSnapshot) {
			s.Books[0] = longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.40","9"]],"no_dollars":[["0.55","9"]]}`, s.AsOf)
		}, reason: "no_longshot"},
		"thin margin": {params: func(p *LongshotParameters) { p.Execution, p.MinimumMarginMicros = "taker", 30000 }, reason: "margin_after_fees"},
		"no maker room": {change: func(s *RecipeSnapshot) {
			s.Books[0] = longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.04","9"]],"no_dollars":[["0.96","9"]]}`, s.AsOf)
		}, reason: "no_maker_price"},
		"exposure": {change: func(s *RecipeSnapshot) {
			s.Sleeve.Positions = map[string]int64{"KXLS-OTHER-B1/yes": 50}
		}, reason: "exposure_cap"},
		"cash": {change: func(s *RecipeSnapshot) { s.Sleeve.CashMicros = dollarMicros / 2 }, reason: "insufficient_cash"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			snap := longshotFixture(t)
			if tc.change != nil {
				tc.change(&snap)
			}
			d, err := RunRecipe(testLongshotRecipe(t, tc.params), snap)
			if err != nil || len(d) != 1 || d[0].Subject != "KXLS-E1-B1" || d[0].Reason != tc.reason || len(d[0].Intents) != 0 {
				t.Fatalf("want %s, got %+v %v", tc.reason, d, err)
			}
		})
	}
}

func TestLongshotCapsMarketsPerEvent(t *testing.T) {
	snap := longshotFixture(t)
	levels := `{"yes_dollars":[["0.03","50"]],"no_dollars":[["0.95","40"]]}`
	for _, ticker := range []string{"KXLS-E1-B2", "KXLS-E1-B3"} {
		snap.Markets = append(snap.Markets, longshotMarket(ticker, "KXLS-E1", longshotSeries, snap.AsOf.Add(6*time.Hour), snap.AsOf.Add(-2*time.Minute)))
		snap.Books = append(snap.Books, longshotBook(ticker, levels, snap.AsOf.Add(-time.Minute)))
	}
	// A market outside scope gets no decision.
	snap.Markets = append(snap.Markets, longshotMarket("KXOTHER-E1-B1", "KXOTHER-E1", longshotSeries, snap.AsOf.Add(6*time.Hour), snap.AsOf.Add(-2*time.Minute)))
	d, err := RunRecipe(testLongshotRecipe(t, nil), snap)
	if err != nil || len(d) != 3 {
		t.Fatal(d, err)
	}
	if len(d[0].Intents) != 1 || d[1].Reason != "event_market_cap" || d[2].Reason != "event_market_cap" {
		t.Fatal("bought more than one bucket of the event", d)
	}
	// With two markets allowed, the $10 event cap stops the second.
	d, err = RunRecipe(testLongshotRecipe(t, func(p *LongshotParameters) { p.MaxMarketsPerEvent = 2 }), snap)
	if err != nil || len(d[0].Intents) != 1 || d[1].Reason != "exposure_cap" {
		t.Fatal(d, err)
	}
	// A held bucket counts against the event.
	snap.Sleeve.Positions = map[string]int64{"KXLS-E1-B9/no": 1}
	d, err = RunRecipe(testLongshotRecipe(t, nil), snap)
	if err != nil || d[0].Reason != "event_market_cap" {
		t.Fatal(d, err)
	}
}

func TestLongshotUsesOnlyTheSnapshot(t *testing.T) {
	snap := longshotFixture(t)
	snap.Books = append(snap.Books, longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.40","9"]],"no_dollars":[["0.55","9"]]}`, snap.AsOf.Add(time.Second)))
	if _, err := RunRecipe(testLongshotRecipe(t, nil), snap); err == nil {
		t.Fatal("recipe ran on a book observed after its snapshot")
	}
	// Among earlier books the newest one prices the decision.
	snap = longshotFixture(t)
	snap.Books = append(snap.Books, longshotBook("KXLS-E1-B1", `{"yes_dollars":[["0.40","9"]],"no_dollars":[["0.55","9"]]}`, snap.AsOf.Add(-2*time.Minute)))
	d, err := RunRecipe(testLongshotRecipe(t, nil), snap)
	if err != nil || len(d[0].Intents) != 1 {
		t.Fatal(d, err)
	}
}

func TestLongshotParametersArePartOfItsIdentity(t *testing.T) {
	base, err := RecipeIdentity(testLongshotRecipe(t, nil).Spec())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LongshotParameters){
		"threshold": func(p *LongshotParameters) { p.ThresholdMicros = 50000 },
		"window":    func(p *LongshotParameters) { p.CloseWindow = 12 * time.Hour },
		"margin":    func(p *LongshotParameters) { p.MinimumMarginMicros = 30000 },
		"execution": func(p *LongshotParameters) { p.Execution = "taker" },
		"size":      func(p *LongshotParameters) { p.MaxContracts = 5 },
		"per event": func(p *LongshotParameters) { p.MaxMarketsPerEvent = 2 },
		"lifetime":  func(p *LongshotParameters) { p.Lifetime = 5 * time.Minute },
		"categories": func(p *LongshotParameters) {
			p.Categories = []string{"Economics"}
		},
	} {
		if id, err := RecipeIdentity(testLongshotRecipe(t, change).Spec()); err != nil || id == base {
			t.Fatal(name, "did not change the identity", err)
		}
	}
	registry := NewRecipeRegistry()
	def, err := DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Register(def); err != nil || def.Spec().Label() != "kalshi-longshot-v1" {
		t.Fatal(err)
	}
	// Another threshold under the same label needs a new version.
	if _, err := registry.Register(testLongshotRecipe(t, func(p *LongshotParameters) { p.ThresholdMicros = 50000 })); err == nil {
		t.Fatal("registered a second identity as kalshi-longshot-v1")
	}
}

func TestLongshotRefusesInvalidDeclarations(t *testing.T) {
	for name, change := range map[string]func(*LongshotParameters){
		"threshold":  func(p *LongshotParameters) { p.ThresholdMicros = dollarMicros / 2 },
		"margin":     func(p *LongshotParameters) { p.MinimumMarginMicros = 0 },
		"window":     func(p *LongshotParameters) { p.CloseWindow = 0 },
		"execution":  func(p *LongshotParameters) { p.Execution = "both" },
		"size":       func(p *LongshotParameters) { p.MaxContracts = 0 },
		"per event":  func(p *LongshotParameters) { p.MaxMarketsPerEvent = 0 },
		"lifetime":   func(p *LongshotParameters) { p.Lifetime = 2 * time.Hour },
		"categories": func(p *LongshotParameters) { p.Categories = []string{"b", "a"} },
	} {
		p := DefaultLongshotParameters()
		change(&p)
		if _, err := NewLongshotRecipe(p, RecipeScope{Series: []string{"KXLS"}}, DefaultLongshotSafety(), ProspectiveKalshiEventEvaluation()); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	safety := DefaultLongshotSafety()
	safety.MaxForecastAge = time.Minute
	if _, err := NewLongshotRecipe(DefaultLongshotParameters(), RecipeScope{Series: []string{"KXLS"}}, safety, ProspectiveKalshiEventEvaluation()); err == nil {
		t.Fatal("accepted a forecast age for a recipe that reads none")
	}
	weak := ProspectiveKalshiEventEvaluation()
	weak.MinimumEvents = 10
	if _, err := NewLongshotRecipe(DefaultLongshotParameters(), RecipeScope{Series: []string{"KXLS"}}, DefaultLongshotSafety(), weak); err == nil {
		t.Fatal("accepted a weaker evaluation")
	}
}
