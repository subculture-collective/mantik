package service

import (
	"errors"
	"testing"
	"time"

	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestProtectPortfolioRetainsBoundStockReductionWithoutFreshNativeBid(t *testing.T) {
	store := &cycleStore{Memory: storage.NewMemory()}
	fixture, venue, _ := protectionFixture(t, store, false)

	err := protectPortfolio(t.Context(), store, fixture.Binding, fixture.Trader, fixture.Now)
	if !errors.Is(err, errStockProtection) {
		t.Fatal("missing fresh-bid refusal", err)
	}
	if len(venue.sells) != 0 {
		t.Fatalf("missing bid submitted %d protective sales", len(venue.sells))
	}
	history, err := store.ReviewPosition(t.Context(), fixture.entry.Position, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := history.Records[len(history.Records)-1].Request.ID; got == "" {
		t.Fatal("lost retained protective request")
	}
}

func TestProtectPortfolioRetainsObligationWithoutTrader(t *testing.T) {
	store := &cycleStore{Memory: storage.NewMemory()}
	fixture, venue, _ := protectionFixture(t, store, false)

	err := protectPortfolio(t.Context(), store, fixture.Binding, nil, fixture.Now)
	if !errors.Is(err, errPortfolioProtection) {
		t.Fatal("missing unavailable-trader error", err)
	}
	if len(venue.sells) != 0 {
		t.Fatalf("unavailable trader submitted %d protective sales", len(venue.sells))
	}
	history, err := store.ReviewPosition(t.Context(), fixture.entry.Position, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := history.Records[len(history.Records)-1].Request.ID; got == "" {
		t.Fatal("lost retained protective request")
	}
}

// Route binds an entry before it claims funds. When the claim then fails,
// the binding stays with no reservation and nothing at the broker. It has
// nothing to protect and must not fail every later protection pass.
func TestProtectPortfolioSkipsEntryThatNeverClaimed(t *testing.T) {
	store := &cycleStore{Memory: storage.NewMemory()}
	f := stockFixtureWithBroker(t, store, nil)
	b := f.entry.Position
	if _, err := ReviewPaperPosition(t.Context(), store, b, 0, pr.Tick{At: f.review.At}, nil); err != nil {
		t.Fatal(err)
	}
	f.now = f.review.At.Add(time.Second)
	if err := protectPortfolio(t.Context(), store, f.Binding, f.Trader, f.Now); err != nil {
		t.Fatal("unclaimed binding failed protection:", err)
	}
	if n := f.posts.Load(); n != 0 {
		t.Fatalf("unclaimed binding sent %d orders", n)
	}
}
