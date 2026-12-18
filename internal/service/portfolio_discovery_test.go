package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func TestDiscoverPortfolioStockUsesRetainedDecisionAndCurrentQuote(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, start := reservationFixture(t, store)
	at := time.Date(start.Year(), start.Month(), start.Day()+1, 15, 0, 0, 0, time.UTC)
	for at.Weekday() == time.Saturday || at.Weekday() == time.Sunday {
		at = at.AddDate(0, 0, 1)
	}
	f := newQuoteFixtureAt(t, store.Memory, at.Add(-time.Second))
	f.at = at
	f.quote("current", 9900)
	command := storage.PaperDecisionCommand{ID: "discovery-signal", ReceiverID: f.owner, StrategyID: f.definition.ID, StrategySHA256: f.strategy.Record.SHA256, RegistrationID: f.reg.ID}
	if _, err := store.FinalizePaperDecision(ctx, command, f.now, evaluateOwnedPaperDecision); err != nil {
		t.Fatal(err)
	}
	terms := ShadowTerms{MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 96_000_000, Plan: tp.Plan{ThesisID: "rule", InvalidateAtMicros: 95_000_000}}
	d := PortfolioDiscovery{Stocks: []StockDiscoveryRule{{StrategyID: f.definition.ID, StrategyVersion: f.strategy.Record.SHA256, Basis: "prospective-payoff-v1", Terms: terms, Lifetime: time.Minute, MaxHolding: time.Hour, SuccessBPS: 6_000, TargetMicros: 110_000_000, FailureMicros: 95_000_000, SpreadPenaltyMicros: 100_000, FeePerUnitMicros: 1_000}}}
	in, err := discoverPortfolio(ctx, store, PortfolioSchedule{Binding: b}, d, at)
	if err != nil || len(in.Stocks) != 1 || len(in.Estimates) != 1 {
		t.Fatal(err, in)
	}
	e := in.Estimates[0]
	if e.SourceID == "" || e.EvidenceID == "" || e.QuoteID == "" || e.NetEdgeBPS <= 0 || e.FeeBoundMicros == nil || *e.FeeBoundMicros != 10_000 {
		t.Fatal(e)
	}
	if in.Stocks[0].DecisionID != command.ID || !in.Stocks[0].Terms.ExpiresAt.Equal(at.Add(time.Minute)) || !in.Stocks[0].Terms.Plan.ExitBy.Equal(at.Add(time.Hour)) {
		t.Fatal(in.Stocks)
	}
}

func TestKalshiDiscoveryRequiresFreshVersionedForecastAndDeduplicatesBook(t *testing.T) {
	at := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	close := at.Add(time.Hour)
	rule := KalshiDiscoveryRule{ModelVersion: "weather-v1", Basis: "weather-net-v1", MaxForecastAge: time.Minute, UncertaintyBPS: 100, ExtraFeeMicros: 50}
	forecast := storage.KalshiWeatherPrediction{ID: "forecast", MarketTicker: "KXTEST", ModelVersion: "weather-v1", AsOf: at.Add(-time.Minute), RecordedAt: at, CloseTime: close, Probability: .96}
	got, ok := kalshiDiscoveryForecast([]storage.KalshiWeatherPrediction{forecast}, "KXTEST", close.Format(time.RFC3339), rule, at)
	if !ok || got.ID != forecast.ID {
		t.Fatal(got, ok)
	}
	if _, ok := kalshiDiscoveryForecast([]storage.KalshiWeatherPrediction{forecast}, "KXTEST", close.Format(time.RFC3339), rule, at.Add(2*time.Minute)); ok {
		t.Fatal("stale forecast accepted")
	}
	decision := kalshi.RecipeDecision{Intents: []kalshi.RecipeIntent{{Order: kalshi.SimOrder{MarketTicker: "KXTEST", Side: "yes", Action: "buy", Contracts: 2}, FeeBoundMicros: 200}}}
	edge, fee, ok := kalshiDiscoveryEdge(decision, kalshi.EntryEvidence{AskMicros: 900_000, AskQuantity: 2}, forecast, rule)
	if !ok || edge <= 0 || fee != 200 {
		t.Fatal(edge, fee, ok)
	}
	signal := PortfolioSignal{Proposal: tp.Proposal{Opportunity: tp.Opportunity{StrategyVersion: "recipe", Market: tp.Market{Instrument: "KXTEST", Side: "yes"}}}, Kalshi: &decision}
	entries := []reviewEntry{{Signal: &signal}, {Estimate: &PortfolioEstimate{SourceID: signal.Proposal.Opportunity.ID, QuoteID: "book"}}}
	if priorLongshot(entries, "recipe", decision.Intents[0], "book") == nil {
		t.Fatal("same book was not deduplicated")
	}
	if priorLongshot(entries, "recipe", decision.Intents[0], "new-book") != nil {
		t.Fatal("new book was incorrectly deduplicated")
	}
}

func TestDiscoverPortfolioSkipsMissingQuoteAndInvalidPayoff(t *testing.T) {
	if _, _, ok := stockDiscoveryEdge(tp.Proposal{Quantity: tp.Quantity{Units: 1}}, tp.Quote{AskMicros: 100, AskQuantity: 1}, StockDiscoveryRule{SuccessBPS: 5_000, TargetMicros: 110, FailureMicros: 80}); ok {
		t.Fatal("quote identity must be retained")
	}
	if _, _, ok := stockDiscoveryEdge(tp.Proposal{Quantity: tp.Quantity{Units: 1}}, tp.Quote{Observation: tp.Observation{ID: "quote"}, AskMicros: 100, AskQuantity: 1}, StockDiscoveryRule{SuccessBPS: 5_000, TargetMicros: 110, FailureMicros: 80, SpreadPenaltyMicros: 10}); ok {
		t.Fatal("nonpositive edge must not produce an estimate")
	}
}
