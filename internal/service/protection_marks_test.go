package service

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
)

// heldBook holds two stocks, each priced when it was bought.
func heldBook(t *testing.T, at time.Time) account.CappedState {
	t.Helper()
	cfg := account.CappedConfig{ID: "main-stock", SharedParent: "parent-stock", BrokerAccountID: "paper", Type: account.Cash, FundingMode: account.BalanceFunded, OpeningCash: "700", DepositAmount: "0", OpenedAt: at}
	state, err := account.NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	terms := account.ManagedOrderTerms{PortfolioID: "managed-portfolio", PolicyVersion: "managed-policy", StockLimitMicros: 700_000_000, StrategyLimitMicros: 200_000_000, PositionLimitMicros: 50_000_000}
	marks := map[string]string{"AAA": "100", "BBB": "40"}
	apply := func(c account.BookCommand) {
		t.Helper()
		if state, err = account.ApplyCappedCommand(state, c); err != nil {
			t.Fatal(err)
		}
	}
	apply(account.BookCommand{ID: "observe", Kind: "risk_observe", At: at, Marks: marks})
	for i, symbol := range []string{"AAA", "BBB"} {
		id := "entry-" + symbol
		o := account.BookOrder{ID: id, AllocationID: "allocation-" + symbol, SleeveID: "managed-alpha", StrategyID: "alpha", Symbol: symbol, Quantity: "0.5", Limit: marks[symbol], Fee: "0", Side: "buy", At: at}
		apply(account.BookCommand{ID: "reserve-" + id, Kind: "reserve", At: at, Order: &o, Marks: marks, Managed: &terms})
		apply(account.BookCommand{ID: "bind-" + id, Kind: "bind", At: at, OrderID: id, VenueOrderID: "venue-" + symbol})
		apply(account.BookCommand{ID: "fill-" + id, Kind: "fill", At: at, Marks: marks, Fill: &account.BookFill{ID: "fill-" + id, OrderID: id, VenueOrderID: "venue-" + symbol, Symbol: symbol, Quantity: "0.5", Price: marks[symbol], Fee: "0", Side: "buy", SourceSHA256: strings.Repeat(string(rune('a'+i)), 64), At: at}})
	}
	return state
}

// One holding without a current quote must not fail the book sync that
// every screen shares. Its last retained mark values the book; the marks
// that did arrive are kept.
func TestBookMarksFillHoldingsWithoutAQuote(t *testing.T) {
	at := time.Date(2026, 12, 23, 14, 31, 0, 0, time.UTC)
	state := heldBook(t, at)
	later := at.Add(10 * time.Minute)
	current := map[string]string{"AAA": "101"}
	if _, err := account.SnapshotCapped(state, current, later); err == nil {
		t.Fatal("fixture: a missing mark should fail the snapshot")
	}
	marks := bookMarks(state, current)
	if _, err := account.SnapshotCapped(state, marks, later); err != nil {
		t.Fatal("holding without a quote still unpriced:", err)
	}
	if marks["AAA"] != "101" || marks["BBB"] != "40" || current["BBB"] != "" {
		t.Fatal("wrong marks", marks, current)
	}
}
