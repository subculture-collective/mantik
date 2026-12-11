package service

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

// Another open sell in the follow sleeve hides a placement's shares from what it
// may sell now, but does not finish it: if that sell is cancelled the shares
// are still held and still need their exit. Only a sale that fills does.
func TestFollowPlacementFinishedIgnoresOtherOpenSells(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	prices := map[string]string{"SPY": "100"}
	s, err := account.NewCappedState(account.DefaultCappedConfig("book", "broker", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	apply := func(cs ...account.BookCommand) {
		t.Helper()
		for _, c := range cs {
			if s, err = account.ApplyCappedCommand(s, c); err != nil {
				t.Fatal(c.ID, err)
			}
		}
	}
	order := func(id, side string, reduceOnly bool) account.BookCommand {
		return account.BookCommand{ID: "reserve-" + id, Kind: "reserve", At: at, Marks: prices, Order: &account.BookOrder{ID: id, Symbol: "SPY", Quantity: "5", Limit: "100", Side: side, Fee: "0", AllocationID: "a", SleeveID: followSleeve, StrategyID: "s", ReduceOnly: reduceOnly, At: at}}
	}
	fill := func(id, side string) []account.BookCommand {
		return []account.BookCommand{
			{ID: "bind-" + id, Kind: "bind", At: at, OrderID: id, VenueOrderID: "venue-" + id},
			{ID: "fill-" + id, Kind: "fill", At: at, Marks: prices, Fill: &account.BookFill{ID: "fill-" + id, OrderID: id, VenueOrderID: "venue-" + id, Symbol: "SPY", Quantity: "5", Price: "100", Fee: "0", Side: side, SourceSHA256: strings.Repeat("a", 64), At: at}},
			{ID: "release-" + id, Kind: "release", At: at, OrderID: id, VenueOrderID: "venue-" + id},
		}
	}
	placement := socialwatch.FollowPlacement{ID: "placement", ClientOrderID: "entry", Symbol: "SPY", Side: "buy"}
	finished := func() bool {
		t.Helper()
		progress, err := followExitProgressOf(s, placement)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := followPlacementFinished(s, placement, progress)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	apply(order("entry", "buy", false))
	apply(fill("entry", "buy")...)
	if finished() {
		t.Fatal("a held placement is finished")
	}
	apply(order("copied-sale", "sell", true))
	if progress, _ := followExitProgressOf(s, placement); !progress.done() {
		t.Fatal("fixture: the open sell should leave nothing to sell now")
	}
	if finished() {
		t.Fatal("an open sell that may be cancelled finished the placement")
	}
	apply(fill("copied-sale", "sell")...)
	if !finished() {
		t.Fatal("a placement whose shares were sold is not finished")
	}
}
