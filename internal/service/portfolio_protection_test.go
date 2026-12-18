package service

import (
	"errors"
	"testing"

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
