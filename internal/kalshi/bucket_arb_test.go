package kalshi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

var bucketLegs = []string{"KXTEST-EV-A", "KXTEST-EV-B", "KXTEST-EV-C"}

func bucketEvent(t *testing.T, at time.Time, exclusive bool, legs []string) SnapshotEvent {
	t.Helper()
	listed := []string{}
	for _, l := range legs {
		listed = append(listed, fmt.Sprintf(`{"ticker":%q}`, l))
	}
	raw := fmt.Sprintf(`{"event":{"event_ticker":"KXTEST-EV","series_ticker":"KXTEST","mutually_exclusive":%t},"markets":[%s]}`, exclusive, strings.Join(listed, ","))
	e, err := NewSnapshotEvent(EventObservation{Ticker: "KXTEST-EV", Original: raw, SHA256: simHash(raw), ObservedAt: at.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func bucketMarket(ticker string, at time.Time) storage.KalshiMarket {
	series := `{"series":{"ticker":"KXTEST","fee_type":"quadratic","fee_multiplier":1}}`
	closes := at.Add(24 * time.Hour).Format(time.RFC3339)
	original := fmt.Sprintf(`{"markets":[{"ticker":%q,"event_ticker":"KXTEST-EV","status":"active","close_time":%q}]}`, ticker, closes)
	return storage.KalshiMarket{Ticker: ticker, EventTicker: "KXTEST-EV", SeriesTicker: "KXTEST", Status: "active", CloseTime: closes, ObservedAt: at.Add(-time.Minute), Original: original, SHA256: simHash(original), SeriesOriginal: series, SeriesSHA256: simHash(series)}
}

func bucketBook(ticker, levels string, at time.Time) storage.KalshiOrderBook {
	source := `{"orderbook_fp":` + levels + `}`
	return storage.KalshiOrderBook{MarketTicker: ticker, ObservedAt: at, Book: json.RawMessage(levels), Original: source, SHA256: simHash(source)}
}

// Every YES sells at $0.28 for 10 contracts, then $0.40 for 5; every NO at
// $0.90. Three YES legs cost about $0.88 with fees against a $1 payout.
const yesArbBook = `{"yes_dollars":[["0.10","5"]],"no_dollars":[["0.72","10"],["0.60","5"]]}`

func bucketSnapshot(t *testing.T, book string) RecipeSnapshot {
	t.Helper()
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	s := RecipeSnapshot{AsOf: at, Events: []SnapshotEvent{bucketEvent(t, at, true, bucketLegs)}, Sleeve: SleeveState{CashMicros: 100 * dollarMicros, Positions: map[string]int64{}}}
	for _, l := range bucketLegs {
		s.Markets = append(s.Markets, bucketMarket(l, at))
		s.Books = append(s.Books, bucketBook(l, book, at.Add(-10*time.Second)))
	}
	return s
}

func testBucketRecipe(t *testing.T, margin int64) *BucketArbRecipe {
	t.Helper()
	r, err := NewBucketArbRecipe(BucketArbParameters{MarginMicros: margin, Lifetime: time.Minute}, RecipeScope{Series: []string{"KXTEST"}}, DefaultBucketArbSafety(), ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type legStore struct {
	markets []storage.KalshiMarket
	books   []storage.KalshiOrderBook
}

func (s legStore) KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error) {
	return s.markets, nil
}
func (s legStore) KalshiBooksAsOf(_ context.Context, ticker string, _ time.Time) ([]storage.KalshiOrderBook, error) {
	out := []storage.KalshiOrderBook{}
	for _, b := range s.books {
		if b.MarketTicker == ticker {
			out = append(out, b)
		}
	}
	return out, nil
}

func TestBucketArbBuysEveryLegWithinMarginAndMatchesTheSimulator(t *testing.T) {
	r := testBucketRecipe(t, 20000)
	s := bucketSnapshot(t, yesArbBook)
	decisions, err := RunRecipe(r, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Subject != "KXTEST-EV" || decisions[0].Reason != "bucket_arbitrage_yes" || len(decisions[0].Intents) != 3 {
		t.Fatalf("%+v", decisions)
	}
	scan, err := r.Scan(s)
	if err != nil || len(scan.Opportunities) != 1 {
		t.Fatal(scan, err)
	}
	o := scan.Opportunities[0]
	// 14 sets keep a positive edge; 13 keep 2 cents a set after fees.
	if o.Side != "yes" || o.Sets != 14 || o.TakenSets != 13 || o.Reason != "taken" || o.PayoutMicros != 14*dollarMicros || o.EdgeMicros != o.PayoutMicros-o.CostMicros || o.MarginMicros != 20000 {
		t.Fatalf("%+v", o)
	}
	record, err := o.StorageRecord()
	if err != nil || record.Markets != 3 || record.TakenSets != 13 {
		t.Fatal(record, err)
	}
	// Filling the intents against an unchanged later book costs exactly the
	// reserve, and every leg fills in full.
	book := newSim(t)
	store := legStore{markets: s.Markets}
	for _, l := range bucketLegs {
		store.books = append(store.books, bucketBook(l, yesArbBook, s.AsOf.Add(time.Second)))
	}
	reserved, feeBound := int64(0), int64(0)
	for _, in := range decisions[0].Intents {
		if in.Order.Contracts != 13 || in.Order.Limit != "0.400000" || in.Order.Side != "yes" || in.PostOnly || !in.ExpiresAt.Equal(s.AsOf.Add(time.Minute)) {
			t.Fatalf("%+v", in)
		}
		fills, err := book.Execute(context.Background(), store, in.Order, s.AsOf.Add(2*time.Second), s.Events[0].EventObservation)
		if err != nil {
			t.Fatal(err)
		}
		filled := int64(0)
		for _, f := range fills {
			filled += f.Contracts
		}
		if filled != 13 {
			t.Fatal("leg not filled in full", fills)
		}
		reserved += in.ReservedMicros
		feeBound += in.FeeBoundMicros
	}
	report := book.Report()
	if 100*dollarMicros-report.CashMicros != reserved || report.FeesMicros != feeBound || reserved+13*20000 > 13*dollarMicros {
		t.Fatal(report.CashMicros, report.FeesMicros, reserved, feeBound)
	}
}

func TestBucketArbBuysEveryNoBelowNMinusOne(t *testing.T) {
	r := testBucketRecipe(t, 20000)
	// Every NO sells at $0.60, three for $1.80 plus fees against $2.
	s := bucketSnapshot(t, `{"yes_dollars":[["0.40","4"]],"no_dollars":[["0.20","4"]]}`)
	decisions, err := RunRecipe(r, s)
	if err != nil || len(decisions) != 1 || decisions[0].Reason != "bucket_arbitrage_no" || len(decisions[0].Intents) != 3 || decisions[0].Intents[0].Order.Contracts != 4 {
		t.Fatalf("%+v %v", decisions, err)
	}
	scan, _ := r.Scan(s)
	if len(scan.Opportunities) != 1 || scan.Opportunities[0].PayoutMicros != 4*2*dollarMicros {
		t.Fatalf("%+v", scan.Opportunities)
	}
}

func TestBucketArbBuysNothingWithoutEveryLeg(t *testing.T) {
	cases := map[string]struct {
		change func(*RecipeSnapshot)
		reason string
	}{
		"not exclusive":  {func(s *RecipeSnapshot) { s.Events[0] = bucketEvent(t, s.AsOf, false, bucketLegs) }, "not_mutually_exclusive"},
		"no market list": {func(s *RecipeSnapshot) { s.Events[0] = bucketEvent(t, s.AsOf, true, nil) }, "event_markets_unknown"},
		"unlisted leg": {func(s *RecipeSnapshot) {
			s.Events[0] = bucketEvent(t, s.AsOf, true, append(bucketLegs, "KXTEST-EV-D"))
		}, "market_unavailable"},
		"closed leg": {func(s *RecipeSnapshot) { s.Markets[1].Status = "closed" }, "market_unavailable"},
		"stale market": {func(s *RecipeSnapshot) {
			s.Markets[2].ObservedAt = s.AsOf.Add(-time.Hour)
		}, "market_unavailable"},
		"settled leg":  {func(s *RecipeSnapshot) { s.Sleeve.Settled = []string{"KXTEST-EV-B"} }, "market_unavailable"},
		"missing book": {func(s *RecipeSnapshot) { s.Books = s.Books[:2] }, "book_unavailable"},
		"stale book": {func(s *RecipeSnapshot) {
			s.Books[0].ObservedAt = s.AsOf.Add(-2 * time.Minute)
		}, "book_unavailable"},
		"leg without depth": {func(s *RecipeSnapshot) {
			s.Books[1] = bucketBook("KXTEST-EV-B", `{"yes_dollars":[],"no_dollars":[]}`, s.AsOf.Add(-10*time.Second))
		}, "no_mispricing"},
		"fair prices": {func(s *RecipeSnapshot) {
			for i, l := range bucketLegs {
				s.Books[i] = bucketBook(l, `{"yes_dollars":[["0.30","9"]],"no_dollars":[["0.65","9"]]}`, s.AsOf.Add(-10*time.Second))
			}
		}, "no_mispricing"},
		"resting intent": {func(s *RecipeSnapshot) {
			s.Sleeve.Resting = []RestingIntent{{ID: "x", MarketTicker: "KXTEST-EV-A", Side: "yes", Contracts: 1, ReservedMicros: 500000, ExpiresAt: s.AsOf.Add(time.Minute)}}
		}, "intent_resting"},
		"market cap used": {func(s *RecipeSnapshot) { s.Sleeve.Positions["KXTEST-EV-C/no"] = 50 }, "no_capacity"},
		"no cash":         {func(s *RecipeSnapshot) { s.Sleeve.CashMicros = 500000 }, "no_cash"},
	}
	r := testBucketRecipe(t, 20000)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := bucketSnapshot(t, yesArbBook)
			c.change(&s)
			decisions, err := RunRecipe(r, s)
			if err != nil {
				t.Fatal(err)
			}
			if len(decisions) != 1 || len(decisions[0].Intents) != 0 || decisions[0].Reason != c.reason {
				t.Fatalf("%+v", decisions)
			}
			scan, _ := r.Scan(s)
			for _, o := range scan.Opportunities {
				if o.TakenSets != 0 || o.Reason != c.reason {
					t.Fatalf("%+v", o)
				}
				if _, err := o.StorageRecord(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestBucketArbLogsOpportunitiesBelowItsMargin(t *testing.T) {
	r := testBucketRecipe(t, 200000)
	s := bucketSnapshot(t, yesArbBook)
	scan, err := r.Scan(s)
	if err != nil || len(scan.Decisions) != 1 || scan.Decisions[0].Reason != "below_margin" || len(scan.Opportunities) != 1 {
		t.Fatalf("%+v %v", scan, err)
	}
	if o := scan.Opportunities[0]; o.Sets != 14 || o.TakenSets != 0 || o.MarginMicros != 200000 || o.EdgeMicros <= 0 {
		t.Fatalf("%+v", o)
	}
}

func TestBucketArbRecipeDeclaresSafetyAndEvaluation(t *testing.T) {
	r, err := DefaultBucketArbRecipe()
	if err != nil {
		t.Fatal(err)
	}
	spec := r.Spec()
	if spec.Label() != "kalshi-bucket-arb-v1" || spec.Evaluation.Policy != ProspectiveKalshiEventPolicy || spec.Safety.MaxForecastAge != 0 || spec.Safety.MaxBookAge != time.Minute {
		t.Fatalf("%+v", spec)
	}
	registry := NewRecipeRegistry()
	if _, err := registry.Register(r); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBucketArbRecipe(BucketArbParameters{MarginMicros: 0, Lifetime: time.Minute}, spec.Scope, spec.Safety, spec.Evaluation); err == nil {
		t.Fatal("zero margin accepted")
	}
	if _, err := NewBucketArbRecipe(BucketArbParameters{MarginMicros: 1, Lifetime: time.Minute}, spec.Scope, SafetyConditions{}, spec.Evaluation); err == nil {
		t.Fatal("recipe without safety conditions accepted")
	}
}
