package service

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/paperstrategy"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func shadowFixture(t *testing.T) (*storage.Memory, PortfolioBinding, ShadowReview) {
	t.Helper()
	store, b, at := portfolioFixture(t)
	source := at.Add(-2 * time.Second)
	terms := ShadowTerms{ExpiresAt: at.Add(10 * time.Second), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute,
		MinPriceMicros: 2_000_000, Plan: tradeproposal.Plan{ThesisID: "synthetic", InvalidateAtMicros: 1_000_000, ExitBy: at.Add(time.Hour)}}
	r := explanationEnvelope("entry_candidate")
	strategy, err := paperstrategy.New(paperstrategy.Command{ReceiverID: r.Command.ReceiverID, Definition: paperstrategy.Definition{
		ID: r.Command.StrategyID, Symbol: "TEST", Feed: "iex", Method: paperstrategy.Method, InputEvidenceClass: "synthetic_unqualified",
		Quantity: 2, EntryAtOrBelowCents: 500, Safety: domain.Safety{MaxNotionalCents: 1000, StopCents: 100, TargetCents: 600, MaxQuoteAgeSeconds: 30, MaxHoldingSeconds: 3600},
	}}, source)
	if err != nil {
		t.Fatal(err)
	}
	r.Command.StrategySHA256, r.FinalizedAt, r.SHA256 = strategy.SHA256, source, ""
	r.Evaluation.Signal, r.Evaluation.PriceCents, r.Evaluation.Coverage.Spec.Symbol = true, 400, "TEST"
	r.SHA256 = workerplan.Hash(r)
	stock, err := ShadowStock(r, strategy, terms)
	if err != nil {
		t.Fatal(err)
	}

	params := kalshi.DefaultLongshotParameters()
	params.Execution = "taker"
	recipe, err := kalshi.NewLongshotRecipe(params, kalshi.RecipeScope{Series: []string{"KXLS"}}, kalshi.DefaultLongshotSafety(), kalshi.ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	order := kalshi.SimOrder{ID: recipe.IntentID("KXLS-E1-B1", "book", source), MarketTicker: "KXLS-E1-B1", Side: "no", Action: "buy", Limit: "0.97", Contracts: 5, At: source}
	d := kalshi.RecipeDecision{Subject: order.MarketTicker, Reason: "longshot_faded_taker", Intents: []kalshi.RecipeIntent{{Order: order, ExpiresAt: at.Add(5 * time.Second), FeeBoundMicros: 10500, ReservedMicros: 4860500}}}
	terms.MinPriceMicros, terms.Plan.InvalidateAtMicros = 950000, 900000
	contract, err := ShadowKalshi(recipe.Spec(), d, terms)
	if err != nil {
		t.Fatal(err)
	}
	p := portfolio.Policy{ID: b.PolicyVersion, Budget: b.Budget, ComparisonBasis: "fixture-v1", RemainingRiskMicros: 100_000_000,
		Strategies: map[string]int64{}, Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{}}
	review := ShadowReview{Trigger: ShadowEvent, At: at, Policy: p, Owners: map[string]portfolio.Attribution{
		"stock-entry": {OpportunityID: "previous", StrategyID: r.Command.StrategyID, Symbol: "TEST"},
	}}
	for i, s := range []ShadowSignal{stock, contract} {
		o := s.Opportunity()
		p.Strategies[o.StrategyID] = 100_000_000
		v, bid, ask, fee := portfolio.Stocks, int64(3_990_000), int64(4_000_000), int64(0)
		if i == 1 {
			v, bid, ask, fee = portfolio.Kalshi, 950000, 970000, 10500
		}
		p.Instruments[portfolio.Instrument{Venue: v, Symbol: o.Market.Instrument}] = portfolio.InstrumentRule{LimitMicros: 100_000_000, Groups: []string{}, EntryAllowed: true}
		review.Deliveries = append(review.Deliveries, ShadowDelivery{Signal: s, ReceivedAt: at.Add(-time.Second)})
		q := tradeproposal.Quote{Observation: tradeproposal.Observation{ID: "quote-" + o.ID, ObservedAt: at, AvailableAt: at}, Market: o.Market, Tradable: true, BidMicros: bid, AskMicros: ask, AskQuantity: 10}
		review.Quotes = append(review.Quotes, q)
		review.Costs = append(review.Costs, ShadowCost{Observation: tradeproposal.Observation{ID: "cost-" + o.ID, ObservedAt: at, AvailableAt: at}, SourceID: o.ID, QuoteID: q.ID, Basis: p.ComparisonBasis, NetEdgeBPS: 10, FeeBoundMicros: fee})
	}
	return store, b, review
}

func reviewShadow(t *testing.T, cycle *ShadowCycle, store PortfolioReader, r ShadowReview) ShadowReadback {
	t.Helper()
	result, err := cycle.Review(t.Context(), store, r)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestShadowReplay(t *testing.T) {
	store, b, r := shadowFixture(t)
	cycle := NewShadowCycle(b)
	first := reviewShadow(t, cycle, store, r)
	if len(first.Plan.Decisions) != 2 || first.Plan.StockMicros != 8_000_000 || first.Plan.KalshiMicros != 4_860_500 {
		t.Fatal(first)
	}
	r.Trigger = ShadowTimer
	slices.Reverse(r.Deliveries)
	r.Deliveries[0].ReceivedAt = r.At
	r.Deliveries = append(r.Deliveries, r.Deliveries[1])
	slices.Reverse(r.Costs)
	slices.Reverse(r.Quotes)
	first.Trigger = ShadowTimer
	for range 2 {
		if got := reviewShadow(t, cycle, store, r); !reflect.DeepEqual(got, first) {
			t.Fatal("timer replay differed", got)
		}
	}
	r.Deliveries, r.Costs, r.Quotes = nil, nil, nil
	k, err := kalshi.OpenPaperBook(t.Context(), store, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	if err = k.Pause(r.At); err != nil {
		t.Fatal(err)
	}
	if err = k.Save(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	changed := reviewShadow(t, cycle, store, r)
	if changed.SnapshotSHA256 == first.SnapshotSHA256 || changed.Plan.KalshiMicros != 0 || changed.Plan.StockMicros != first.Plan.StockMicros ||
		!slices.Contains(changed.Plan.Decisions[0].Reasons, "venue_cash") {
		t.Fatal(changed)
	}
}

func TestShadowDelayedAndFuture(t *testing.T) {
	store, b, r := shadowFixture(t)
	cycle := NewShadowCycle(b)
	at := r.At
	r.Deliveries[1].ReceivedAt = at.Add(5 * time.Second)
	r.Quotes[0].AvailableAt = at.Add(time.Second)
	r.Costs[0].ObservedAt, r.Costs[0].AvailableAt = at.Add(time.Second), at.Add(2*time.Second)
	first := reviewShadow(t, cycle, store, r)
	if len(first.Plan.Decisions) != 1 || first.Plan.Decisions[0].Check.Reason != "missing_quote" {
		t.Fatal(first)
	}
	r.At = at.Add(time.Second)
	second := reviewShadow(t, cycle, store, r)
	if second.Plan.StockMicros != 0 || second.Plan.Decisions[0].Reasons[0] != "missing_quote_cost" {
		t.Fatal(second)
	}
	r.At = at.Add(5 * time.Second)
	got := reviewShadow(t, cycle, store, r)
	id := r.Deliveries[1].Signal.Opportunity().ID
	row := got.Timing[id]
	if got.Plan.StockMicros != 8_000_000 || got.Plan.Decisions[1].Check.Reason != "entry_expired" ||
		row.SourceAt != at.Add(-2*time.Second) || row.ReceivedAt != r.At || row.EvaluatedAt != r.At || row.ExpiresAt != r.At {
		t.Fatal(got)
	}
}

func TestShadowRepricing(t *testing.T) {
	store, b, r := shadowFixture(t)
	cycle := NewShadowCycle(b)
	reviewShadow(t, cycle, store, r)
	r.At = r.At.Add(time.Second)
	q, c := r.Quotes[0], r.Costs[0]
	q.ID, q.ObservedAt, q.AvailableAt, q.AskMicros = "higher", r.At, r.At, 4_500_000
	r.Quotes = append([]tradeproposal.Quote{q}, r.Quotes...)
	if got := reviewShadow(t, cycle, store, r); got.Plan.StockMicros != 0 || got.Plan.Decisions[1].Reasons[0] != "missing_quote_cost" {
		t.Fatal(got)
	}
	c.ID, c.QuoteID, c.ObservedAt, c.AvailableAt, c.FeeBoundMicros = "new-cost", q.ID, r.At, r.At, 15000
	r.Costs = []ShadowCost{c}
	if got := reviewShadow(t, cycle, store, r); got.Plan.StockMicros != 9_015_000 {
		t.Fatal(got)
	}
	r.At = r.At.Add(time.Second)
	q.ID, q.ObservedAt, q.AvailableAt, q.AskMicros = "outside", r.At, r.At, 5_010_000
	r.Quotes = []tradeproposal.Quote{q}
	if got := reviewShadow(t, cycle, store, r); got.Plan.StockMicros != 0 || got.Plan.Decisions[1].Check.Reason != "price_outside_bounds" {
		t.Fatal(got)
	}
}

func TestShadowFailedReviewIsAtomic(t *testing.T) {
	store, b, r := shadowFixture(t)
	var off ShadowCycle
	if _, err := off.Review(t.Context(), store, r); err == nil {
		t.Fatal("enabled by default")
	}
	for _, tc := range []struct {
		name   string
		change func(*ShadowReview)
	}{
		{"changed source", func(r *ShadowReview) { r.Deliveries[0].Signal.proposal.ExpiresAt = r.At.Add(time.Hour) }},
		{"changed quote", func(r *ShadowReview) { r.Quotes[0].AskMicros++ }},
		{"changed fee", func(r *ShadowReview) { r.Costs[0].FeeBoundMicros++ }},
		{"rewind", func(r *ShadowReview) { r.At = r.At.Add(-time.Second) }},
		{"invalid receipt", func(r *ShadowReview) { r.Deliveries[0].ReceivedAt = r.At.Add(-time.Minute) }},
		{"over limit", func(r *ShadowReview) { r.Quotes = make([]tradeproposal.Quote, maxShadowRows+1) }},
		{"missing owner", func(r *ShadowReview) { r.Owners = nil }},
		{"wrong budget", func(r *ShadowReview) { r.Policy.Budget.ReserveMicros++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cycle := NewShadowCycle(b)
			want := reviewShadow(t, cycle, store, r)
			bad := r
			bad.Deliveries = slices.Clone(r.Deliveries)
			bad.Quotes = slices.Clone(r.Quotes)
			bad.Costs = slices.Clone(r.Costs)
			tc.change(&bad)
			if got, err := cycle.Review(t.Context(), store, bad); err == nil || got.Plan.Decisions != nil {
				t.Fatal(got, err)
			}
			if got := reviewShadow(t, cycle, store, r); !reflect.DeepEqual(got, want) {
				t.Fatal("failed review changed replay")
			}
		})
	}
}

func TestShadowNativeStock(t *testing.T) {
	f := newQuoteFixture(t)
	f.at = f.at.Add(time.Second)
	f.quote("entry", 10000)
	cmd := storage.PaperDecisionCommand{ID: "shadow", ReceiverID: f.owner, StrategyID: f.definition.ID, StrategySHA256: f.strategy.Record.SHA256, RegistrationID: f.reg.ID}
	receipt, err := f.store.FinalizePaperDecision(t.Context(), cmd, f.now, evaluateOwnedPaperDecision)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ShadowStock(receipt.Record, f.strategy.Record, ShadowTerms{})
	if err != nil || s.proposal.EvidenceID != receipt.Record.SHA256 || s.Opportunity().Market.Instrument != f.definition.Symbol {
		t.Fatal(s, err)
	}
	receipt.Record.Status = "draft"
	if _, err = ShadowStock(receipt.Record, f.strategy.Record, ShadowTerms{}); err == nil {
		t.Fatal("accepted draft")
	}
}

func TestShadowMakerObservation(t *testing.T) {
	store, b, r := shadowFixture(t)
	recipe, err := kalshi.DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	spec := recipe.Spec()
	ticker := spec.Scope.Series[0] + "-E1-B1"
	o := kalshi.SimOrder{ID: "maker", MarketTicker: ticker, Side: "yes", Action: "buy", Limit: "0.97", Contracts: 1, At: r.At}
	d := kalshi.RecipeDecision{Subject: ticker, Reason: "longshot_faded_maker", Intents: []kalshi.RecipeIntent{{Order: o, PostOnly: true, ExpiresAt: r.At.Add(time.Minute)}}}
	terms := ShadowTerms{ExpiresAt: r.At.Add(time.Minute), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 920000, Plan: tradeproposal.Plan{ThesisID: "fixture", InvalidateAtMicros: 900000, ExitBy: r.At.Add(time.Hour)}}
	s, err := ShadowKalshi(spec, d, terms)
	if err != nil {
		t.Fatal(err)
	}
	r.Deliveries = []ShadowDelivery{{Signal: s, ReceivedAt: r.At}}
	got := reviewShadow(t, NewShadowCycle(b), store, r)
	if got.Plan.KalshiMicros != 0 || got.Plan.Decisions[0].Reasons[0] != "post_only_requires_maker_model" {
		t.Fatal(got)
	}
	d.Intents = append(d.Intents, d.Intents[0])
	if _, err = ShadowKalshi(spec, d, terms); err == nil {
		t.Fatal("split dependent legs")
	}
}
