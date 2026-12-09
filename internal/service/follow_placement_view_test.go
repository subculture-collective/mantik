package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

func placementFor(clientID, qty string) socialwatch.FollowPlacement {
	return socialwatch.FollowPlacement{ClientOrderID: clientID, Quantity: qty}
}

func TestDeriveFollowPlacementStatus(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	state := previewTestState(t, at, false) // buy-1 filled quantity 2

	filled, status := DeriveFollowPlacementStatus(state, placementFor("buy-1", "2"))
	if filled != "2.000000000" || status != "filled" {
		t.Fatalf("filled = %q %q", filled, status)
	}
	filled, status = DeriveFollowPlacementStatus(state, placementFor("buy-1", "5"))
	if status != "partially_filled" {
		t.Fatalf("partial = %q %q", filled, status)
	}
	filled, status = DeriveFollowPlacementStatus(state, placementFor("missing", "1"))
	if filled != "0.000000000" || status != "unknown" {
		t.Fatalf("unknown = %q %q", filled, status)
	}

	rejected := state
	rejected.Events = append(append([]account.BookCommand{}, state.Events...), account.BookCommand{ID: "reject-buy-1", Kind: "reject", OrderID: "buy-1"})
	if _, status := DeriveFollowPlacementStatus(rejected, placementFor("buy-1", "2")); status != "rejected" {
		t.Fatalf("rejected status = %q", status)
	}
}
