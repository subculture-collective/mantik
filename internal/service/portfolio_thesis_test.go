package service

import (
	"testing"
	"time"

	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func TestLatestStockThesisSignalUsesOnlyNewerReplayableDecision(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, start := reservationFixture(t, store)
	at := time.Date(start.Year(), start.Month(), start.Day()+1, 15, 0, 0, 0, time.UTC)
	for at.Weekday() == time.Saturday || at.Weekday() == time.Sunday {
		at = at.AddDate(0, 0, 1)
	}
	f := newQuoteFixtureAt(t, store.Memory, at)
	f.quote("thesis-first", 9900)
	originalCommand := storage.PaperDecisionCommand{ID: "thesis-original", ReceiverID: f.owner, StrategyID: f.definition.ID, StrategySHA256: f.strategy.Record.SHA256, RegistrationID: f.reg.ID}
	original, err := store.FinalizePaperDecision(ctx, originalCommand, f.now, evaluateOwnedPaperDecision)
	if err != nil || !original.Record.Evaluation.Signal {
		t.Fatal(err, original.Record.Evaluation)
	}
	terms := ShadowTerms{ExpiresAt: at.Add(time.Hour), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 96_000_000, Plan: tp.Plan{ThesisID: "thesis", ExitBy: at.Add(2 * time.Hour), InvalidateAtMicros: 95_000_000}}
	shadow, err := ShadowStock(original.Record, f.strategy.Record, terms)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = RetainStockSignal(ctx, store, b, originalCommand.ID, terms, at); err != nil {
		t.Fatal(err)
	}
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	input := PortfolioInput{Signal: PortfolioSignal{Proposal: shadow.proposal, Stock: &originalCommand}}
	input.stockQuote(ctx, feed, at)
	if input.Problem != "" {
		t.Fatal(input.Problem)
	}
	position := pr.Binding{Book: b.StockBookID, Sleeve: "main", Allocation: "thesis-allocation", Decision: tp.Evaluate(at, shadow.proposal,
		tp.Evidence{Observation: tp.Observation{ID: shadow.proposal.EvidenceID, ObservedAt: original.Record.FinalizedAt, AvailableAt: original.Record.FinalizedAt}, Opportunity: shadow.proposal.Opportunity, SupportsEntry: true}, input.Quote),
		Plan: pr.Plan{Version: "v1", ThesisID: terms.Plan.ThesisID, Market: pr.Market{Venue: "stock", Instrument: "SPY", Side: "long"}, StopMicros: terms.Plan.InvalidateAtMicros, ExitBy: terms.Plan.ExitBy, MaxHolding: time.Hour, MaxQuoteAge: time.Minute, MaxSignalAge: time.Minute}}
	if position.Decision.Status != tp.Eligible {
		t.Fatal(position.Decision)
	}
	if _, ok := latestStockThesisSignal(ctx, store, b, position, at); ok {
		t.Fatal("original decision must not reassess its own entry")
	}

	f.at = at.Add(time.Second)
	f.quote("thesis-intact", 9900)
	intactCommand := originalCommand
	intactCommand.ID = "thesis-intact"
	intact, err := store.FinalizePaperDecision(ctx, intactCommand, f.now, evaluateOwnedPaperDecision)
	if err != nil || !intact.Record.Evaluation.Signal {
		t.Fatal(err, intact.Record.Evaluation)
	}
	signal, ok := latestStockThesisSignal(ctx, store, b, position, f.at)
	if !ok || signal.State != "intact" || signal.ID != intact.Record.SHA256 || !signal.ObservedAt.Equal(intact.Record.FinalizedAt) {
		t.Fatal(signal, ok)
	}

	f.at = f.at.Add(time.Second)
	f.quote("thesis-stop", 9400)
	stopCommand := originalCommand
	stopCommand.ID = "thesis-stop"
	stopped, err := store.FinalizePaperDecision(ctx, stopCommand, f.now, evaluateOwnedPaperDecision)
	if err != nil || stopped.Record.Evaluation.ReasonCode != "price_at_or_below_stop" {
		t.Fatal(err, stopped.Record.Evaluation)
	}
	signal, ok = latestStockThesisSignal(ctx, store, b, position, f.at)
	if !ok || signal.State != "invalidated" || signal.ID != stopped.Record.SHA256 {
		t.Fatal(signal, ok)
	}
}

func TestRepeatedThesisSignalDoesNotBlockFreshStopQuote(t *testing.T) {
	at := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	market := pr.Market{Venue: "stock", Instrument: "SPY", Side: "long"}
	history := pr.History{Binding: pr.Binding{Plan: pr.Plan{Market: market, StopMicros: 95_000_000, MaxQuoteAge: time.Minute, MaxSignalAge: time.Minute}}, Records: []pr.Record{{
		Position: pr.Position{Entered: 1, LastFillAt: at},
		Tick:     pr.Tick{At: at.Add(time.Second), Signal: pr.Signal{Evidence: pr.Evidence{ID: "same", ObservedAt: at.Add(time.Second), AvailableAt: at.Add(time.Second)}}},
	}}}
	same := history.Records[0].Tick.Signal
	if freshThesisSignal(history, same, at.Add(2*time.Second)) {
		t.Fatal("duplicate thesis signal accepted")
	}
	stale := same
	stale.ID, stale.ObservedAt, stale.AvailableAt = "stale", at.Add(-time.Minute), at.Add(-time.Minute)
	if freshThesisSignal(history, stale, at.Add(2*time.Second)) {
		t.Fatal("stale thesis signal accepted")
	}
	closed := history
	closed.Records = append([]pr.Record(nil), history.Records...)
	closed.Records[0].Position.Exited = 1
	newer := same
	newer.ID, newer.ObservedAt, newer.AvailableAt = "closed", at.Add(2*time.Second), at.Add(2*time.Second)
	if freshThesisSignal(closed, newer, at.Add(2*time.Second)) {
		t.Fatal("closed position accepted a thesis signal")
	}
	quote := pr.Quote{Evidence: pr.Evidence{ID: "fresh-stop", ObservedAt: at.Add(2 * time.Second), AvailableAt: at.Add(2 * time.Second)}, Market: market, BidMicros: 94_000_000}
	tick := protectionTick(history, quote, at.Add(2*time.Second))
	if tick.Bid != quote || tick.Signal.ID != "" {
		t.Fatal(tick)
	}
}
