package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

type interruptedReview struct{ PortfolioReviewStore }

func (interruptedReview) AppendPortfolioReview(context.Context, string, storage.PortfolioReviewRow) error {
	return context.Canceled
}

func TestPortfolioReviewShared(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, start := reservationFixture(t, store)
	b.Budget.AuthorizedMicros = 5_000_000
	// Use a synthetic regular session after creation of the disposable books.
	at := time.Date(start.Year(), start.Month(), start.Day()+1, 15, 0, 0, 0, time.UTC)
	for at.Weekday() == time.Saturday || at.Weekday() == time.Sunday {
		at = at.AddDate(0, 0, 1)
	}
	f := newQuoteFixtureAt(t, store.Memory, at.Add(-time.Second))
	f.at = at
	f.quote("first", 9900)
	c := storage.PaperDecisionCommand{ID: "signal", ReceiverID: f.owner, StrategyID: f.definition.ID, StrategySHA256: f.strategy.Record.SHA256, RegistrationID: f.reg.ID}
	d, err := store.FinalizePaperDecision(ctx, c, f.now, evaluateOwnedPaperDecision)
	if err != nil || !d.Record.Evaluation.Signal {
		t.Fatal(err, d.Record.Evaluation)
	}
	terms := ShadowTerms{ExpiresAt: at.Add(10 * time.Second), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 96_000_000, Plan: tp.Plan{ThesisID: "test", ExitBy: at.Add(time.Hour)}}
	stock, err := RetainStockSignal(ctx, store, b, c.ID, terms, at)
	if err != nil {
		t.Fatal(err)
	}
	recordLongshotMarket(t, store, at)
	k := routeReview(t, store, b, at, "taker", 1_000_000)
	contract, err := RetainKalshiSignal(ctx, store, b, k.Recipe.Spec(), k.Decision, k.Terms, at)
	if err != nil {
		t.Fatal(err)
	}
	recipes := map[string]kalshi.Recipe{contract.Proposal.Opportunity.StrategyVersion: k.Recipe}
	policy := k.Policy
	policy.RemainingRiskMicros = 20_000_000
	policy.Strategies[f.definition.ID] = 20_000_000
	policy.Instruments[portfolio.Instrument{Venue: portfolio.Stocks, Symbol: "SPY"}] = portfolio.InstrumentRule{Groups: []string{}, EntryAllowed: true, Fractionable: true, LimitMicros: 20_000_000}
	run := func(id string, trigger ShadowTrigger, clock time.Time) PortfolioReview {
		t.Helper()
		r, err := ReviewPortfolio(ctx, store, b, id, trigger, clock, policy, recipes)
		if err != nil {
			t.Fatal(err)
		}
		replay, err := ReadPortfolioReview(ctx, store, b, id)
		if err != nil || !reflect.DeepEqual(r, replay) {
			t.Fatal("replay differs", err)
		}
		return r
	}
	first := run("event", ShadowEvent, at)
	if len(first.Inputs) != 2 || first.Plan.StockMicros+first.Plan.KalshiMicros != 0 {
		t.Fatal(first.Plan)
	}
	for n, in := range first.Inputs {
		if in.Problem != "" || in.Quote.ID == "" || first.Plan.Decisions[n].Reasons[0] != "missing_quote_cost" {
			t.Fatal(in, first.Plan.Decisions[n])
		}
		p := in.Signal.Proposal
		fee, edge := int64(0), int64(10)
		if in.Signal.Kalshi != nil {
			fee, edge = k.Cost.FeeBoundMicros, 20
		}
		price := PortfolioEstimate{Observation: tp.Observation{ID: "estimate-" + p.Opportunity.ID, ObservedAt: at, AvailableAt: at}, SourceID: p.Opportunity.ID, EvidenceID: p.EvidenceID, QuoteID: in.Quote.ID, Basis: policy.ComparisonBasis, NetEdgeBPS: edge, FeeBoundMicros: &fee}
		if err := RetainPortfolioEstimate(ctx, store, b, price, at); err != nil {
			t.Fatal(err)
		}
	}
	if latest, err := ReadPortfolioReview(ctx, store, b, ""); err != nil || !reflect.DeepEqual(latest, first) {
		t.Fatal("lost review under later receipts", err)
	}
	if _, err := ReviewPortfolio(ctx, store, b, "event", ShadowTimer, at, policy, recipes); err == nil {
		t.Fatal("conflicting review retry")
	}
	if _, err := ReviewPortfolio(ctx, interruptedReview{store}, b, "retry", ShadowTimer, at, policy, recipes); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ReadPortfolioReview(ctx, store, b, "retry"); err == nil {
		t.Fatal("partial review")
	}
	again, err := RetainStockSignal(ctx, store, b, c.ID, terms, at.Add(time.Second))
	if err != nil || !again.ReceivedAt.Equal(stock.ReceivedAt) {
		t.Fatal("receipt changed", err)
	}
	ranked := run("retry", ShadowTimer, at.Add(time.Second))
	if ranked.Plan.KalshiMicros != 972100 || ranked.Plan.StockMicros != 4_027_815 || ranked.Plan.IdleMicros != 85 || ranked.Plan.Decisions[0].Check.Proposal.Opportunity.ID != contract.Proposal.Opportunity.ID || ranked.Plan.Decisions[1].Quantity.Nanos != 40_685_000 || ranked.Plan.Decisions[1].Check.Proposal.Quantity.Units != 10 {
		t.Fatal(ranked.Plan)
	}
	stockAllocation := ranked.Plan.Decisions[1]
	stockUnits, valid := stockAllocation.FundedUnits(stockAllocation.Check)
	if !valid {
		t.Fatal("stock allocation did not replay")
	}
	entry := StockEntry{
		Position: pr.Binding{Decision: stockAllocation.Check, StockNanos: stockUnits},
		Funding:  stockAllocation,
	}
	if _, err := entry.order(ranked.Snapshot.At); err != nil {
		t.Fatalf("shared stock allocation cannot form a paper order: units=%d, price=%d, cost=%d: %v", stockUnits, stockAllocation.Check.Quote.AskMicros, stockAllocation.CostMicros, err)
	}
	if repeat := run("retry", ShadowTimer, at.Add(time.Second)); !reflect.DeepEqual(ranked, repeat) {
		t.Fatal("lost acknowledgement changed review")
	}
	if same := run("same", ShadowEvent, at.Add(time.Second)); !reflect.DeepEqual(same.Plan, ranked.Plan) {
		t.Fatal("identical sources gave different plan")
	}
	f.at = at.Add(2 * time.Second)
	f.quote("changed", 9901)
	next := run("changed", ShadowEvent, f.at)
	if next.Plan.StockMicros != 0 || next.Plan.KalshiMicros == 0 || next.Plan.Decisions[1].Reasons[0] != "missing_quote_cost" || next.Inputs[1].Quote.ID == first.Inputs[1].Quote.ID {
		t.Fatal(next.Plan)
	}
	expired := run("deadline", ShadowTimer, terms.ExpiresAt)
	if len(expired.Plan.Decisions) != 2 || expired.Plan.Decisions[1].Reasons[0] != "entry_expired" {
		t.Fatal(expired.Plan)
	}
	if after := run("after", ShadowTimer, terms.ExpiresAt); len(after.Inputs) != 0 || after.Snapshot.ReservationVersion != 0 {
		t.Fatal(after)
	}
	if replay, err := ReadPortfolioReview(ctx, store, b, "retry"); err != nil || !reflect.DeepEqual(replay, ranked) {
		t.Fatal("later price entered replay", err)
	}
}

type reviewFixtureStore interface {
	PortfolioReviewStore
	reservationTestStore
	KalshiRouteStore
	RecordKalshiData(context.Context, []storage.KalshiMarket, []storage.KalshiOrderBook) (storage.KalshiReceipt, error)
	RecordKalshiEvents(context.Context, []storage.KalshiEvent) (storage.KalshiEventReceipt, error)
}

func TestPostgresContractsPortfolioReview(t *testing.T) {
	testPortfolioReviewClaim(t, qualificationPostgres(t))
}

func TestPortfolioReviewClaim(t *testing.T) {
	testPortfolioReviewClaim(t, &cycleStore{Memory: storage.NewMemory()})
}

func testPortfolioReviewClaim(t *testing.T, s reviewFixtureStore) {
	ctx := t.Context()
	b, at := reservationFixture(t, s)
	recordLongshotMarket(t, s, at)
	k := routeReview(t, s, b, at, "taker", 1_000_000)
	f, err := PrepareKalshiEntry(ctx, s, b, k, at)
	if err != nil {
		t.Fatal(err)
	}
	signal, err := RetainKalshiSignal(ctx, s, b, k.Recipe.Spec(), k.Decision, k.Terms, at)
	if err != nil {
		t.Fatal(err)
	}
	recipes := map[string]kalshi.Recipe{signal.Proposal.Opportunity.StrategyVersion: k.Recipe}
	run := func(id string, clock time.Time) PortfolioReview {
		t.Helper()
		r, err := ReviewPortfolio(ctx, s, b, id, ShadowTimer, clock, k.Policy, recipes)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	c := PortfolioEstimate{Observation: k.Cost.Observation, SourceID: k.Cost.SourceID, EvidenceID: signal.Proposal.EvidenceID, QuoteID: k.Cost.QuoteID, Basis: "other", NetEdgeBPS: 40}
	for _, test := range []struct{ id, reason string }{{"estimate-1", "missing_fee_bound"}, {"estimate-2", "incomparable_evidence"}, {"estimate-3", "request_met"}} {
		c.ID = test.id
		if err = RetainPortfolioEstimate(ctx, s, b, c, at); err != nil {
			t.Fatal(err)
		}
		got := run(test.id, at)
		if len(got.Plan.Decisions) != 1 || got.Plan.Decisions[0].Reasons[0] != test.reason {
			t.Fatal(got.Plan)
		}
		c.FeeBoundMicros = &k.Cost.FeeBoundMicros
		if test.id == "estimate-2" {
			c.Basis = k.Cost.Basis
		}
	}
	pos := f.Position
	if _, err := ReviewPaperPosition(ctx, s, pos, 0, pr.Tick{At: at}, nil); err != nil {
		t.Fatal(err)
	}
	claim := reservationCommand(readReserved(t, s, b, at), "reserve", pos.ID(), pos.EntryID(), f.Allocation.CostMicros, at)
	claim.Terms.Venue = portfolio.Kalshi
	applyReservation(t, s, b, claim, at)
	_, head, err := readReviewEntries(ctx, s, b, "")
	if err != nil {
		t.Fatal(err)
	}
	held := run("held", at)
	if err := appendReviewEntry(ctx, s, head, "review/stale", at, time.Time{}, reviewEntry{Binding: b, Review: &held}); !errors.Is(err, storage.ErrPortfolioReviewConflict) {
		t.Fatal("stale writer", err)
	}
	if held.Problem != "" || held.Snapshot.ReservationVersion != 1 || held.Plan.Snapshot.Kalshi.PendingMicros != f.Allocation.CostMicros || held.Plan.KalshiMicros != 0 || held.Plan.Decisions[0].Reasons[0] != "already_committed" || held.Owners["claim-"+claim.Terms.ApprovalSHA256].OpportunityID != pos.ID() {
		t.Fatal(held)
	}
	original, err := ReadPortfolioReview(ctx, s, b, "estimate-3")
	if err != nil || original.Plan.KalshiMicros != f.Allocation.CostMicros || original.Snapshot.ReservationVersion != 0 {
		t.Fatal(original, err)
	}
	if len(run("expired", signal.Proposal.ExpiresAt).Inputs) != 1 || len(run("next", signal.Proposal.ExpiresAt).Inputs) != 0 {
		t.Fatal("expiry boundary")
	}
}

func TestPortfolioReviewNativeHandoff(t *testing.T) {
	ctx := t.Context()
	s := &cycleStore{Memory: storage.NewMemory()}
	b, at := reservationFixture(t, s)
	recordLongshotMarket(t, s, at)
	k := routeReview(t, s, b, at, "taker", 1_000_000)
	sig, err := RetainKalshiSignal(ctx, s, b, k.Recipe.Spec(), k.Decision, k.Terms, at)
	if err != nil {
		t.Fatal(err)
	}
	f, err := PrepareKalshiEntry(ctx, s, b, k, at)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := f.ApprovalSHA256()
	if err != nil {
		t.Fatal(err)
	}
	pos, err := RouteKalshiEntry(ctx, s, b, k, at, hash, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	if pos.ID() != sig.Proposal.Opportunity.ID {
		t.Fatal("route changed opportunity")
	}
	check := func(id string, at time.Time, pending, deployed int64) {
		t.Helper()
		r, err := ReviewPortfolio(ctx, s, b, id, ShadowEvent, at, k.Policy, nil)
		if err != nil {
			t.Fatal(err)
		}
		capital := r.Plan.Snapshot.Kalshi
		if r.Problem != "" || len(r.Owners) != 1 || capital.PendingMicros != pending || capital.DeployedMicros != deployed || r.Plan.Decisions[0].Reasons[0] != "already_committed" {
			t.Fatal(r)
		}
	}
	check("pending", at, f.Allocation.CostMicros, 0)
	fixture := kalshiRouteFixture{cycleStore: s, b: b, at: at, review: k}
	fixture.depth(t, "0.03")
	next := at.Add(2 * time.Second)
	fixture.cycle(t, next)
	check("filled", next, 0, 972100)
}

func TestPortfolioReviewUnknownCommitment(t *testing.T) {
	m, b, at := portfolioFixture(t)
	s := &cycleStore{Memory: m}
	recordLongshotMarket(t, s, at)
	k := routeReview(t, s, b, at, "taker", 75_000_000)
	sig, err := RetainKalshiSignal(t.Context(), s, b, k.Recipe.Spec(), k.Decision, k.Terms, at)
	if err != nil {
		t.Fatal(err)
	}
	recipes := map[string]kalshi.Recipe{sig.Proposal.Opportunity.StrategyVersion: k.Recipe}
	r, err := ReviewPortfolio(t.Context(), s, b, "unknown", ShadowEvent, at, k.Policy, recipes)
	if err != nil || r.Problem != "unclassified_commitment" || r.Plan.KalshiMicros != 0 || r.Plan.Decisions[0].Reasons[0] != r.Problem {
		t.Fatal(r, err)
	}
}
