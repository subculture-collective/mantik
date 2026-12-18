package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestPreparePortfolioDispatchKalshi(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, at := reservationFixture(t, store)
	b.Budget.StockLimitMicros = 0
	recordLongshotMarket(t, store, at)
	k := routeReview(t, store, b, at, "taker", 1_000_000)
	signal, err := ShadowKalshi(k.Recipe.Spec(), k.Decision, k.Terms)
	if err != nil {
		t.Fatal(err)
	}
	o := signal.Opportunity()
	fee := k.Cost.FeeBoundMicros
	if _, err = RetainKalshiSignal(ctx, store, b, k.Recipe.Spec(), k.Decision, k.Terms, at); err != nil {
		t.Fatal(err)
	}
	if err = RetainPortfolioEstimate(ctx, store, b, PortfolioEstimate{Observation: k.Cost.Observation, SourceID: k.Cost.SourceID,
		EvidenceID: signal.proposal.EvidenceID, QuoteID: k.Cost.QuoteID, Basis: k.Cost.Basis, NetEdgeBPS: k.Cost.NetEdgeBPS, FeeBoundMicros: &fee}, at); err != nil {
		t.Fatal(err)
	}
	r, err := ReviewPortfolio(ctx, store, b, "review-dispatch", ShadowEvent, at, k.Policy, map[string]kalshi.Recipe{o.StrategyVersion: k.Recipe})
	if err != nil {
		t.Fatal(err)
	}
	d := PortfolioDispatch{ReviewID: r.ID, OpportunityID: o.ID, Sleeve: b.KalshiSleeveID, Terms: k.Terms, Plan: k.Plan}
	clock := func() time.Time { return at }
	approval, err := preparePortfolioDispatch(ctx, store, r, d, map[string]kalshi.Recipe{o.StrategyVersion: k.Recipe}, nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	// A preview hash does not authorize the route by itself.
	d.ApprovalSHA256 = approval
	if err = dispatchPortfolio(ctx, store, r, d, map[string]kalshi.Recipe{o.StrategyVersion: k.Recipe}, nil, clock); err == nil {
		t.Fatal("dispatch without the private authority gate succeeded")
	}
	d.authorize = func() error { return nil }
	d.ApprovalSHA256 = "different"
	if err = dispatchPortfolio(ctx, store, r, d, map[string]kalshi.Recipe{o.StrategyVersion: k.Recipe}, nil, clock); err == nil {
		t.Fatal("dispatch with a changed approval succeeded")
	}
	d.ApprovalSHA256 = approval
	if err = dispatchPortfolio(ctx, store, r, d, map[string]kalshi.Recipe{o.StrategyVersion: k.Recipe}, nil, clock); err != nil {
		t.Fatal(err)
	}
	if read := readReserved(t, store, b, at); read.ReservationVersion != 2 {
		t.Fatal(read.ReservationVersion)
	}
}
