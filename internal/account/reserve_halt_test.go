package account

import (
	"strings"
	"testing"
	"time"
)

// A halted book takes a plain reservation only when it reduces what the order's
// own sleeve holds.
func TestHaltedBookReservesOnlyBoundedReductions(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	prices := map[string]string{"SPY": "100"}
	s, err := NewCappedState(DefaultCappedConfig("book", "broker", Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	order := func(id, sleeve, side, quantity string, reduceOnly bool) BookCommand {
		return BookCommand{ID: "reserve-" + id, Kind: "reserve", At: at, Marks: prices, Order: &BookOrder{ID: id, Symbol: "SPY", Quantity: quantity, Limit: "100", Side: side, Fee: "0", AllocationID: "a", SleeveID: sleeve, StrategyID: "s", ReduceOnly: reduceOnly, At: at}}
	}
	for _, sleeve := range []string{"follow", "other"} {
		for _, c := range []BookCommand{
			order(sleeve, sleeve, "buy", "1", false),
			{ID: "bind-" + sleeve, Kind: "bind", At: at, OrderID: sleeve, VenueOrderID: "venue-" + sleeve},
			{ID: "fill-" + sleeve, Kind: "fill", At: at, Marks: prices, Fill: &BookFill{ID: "fill-" + sleeve, OrderID: sleeve, VenueOrderID: "venue-" + sleeve, Symbol: "SPY", Quantity: "1", Price: "100", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at}},
		} {
			if s, err = ApplyCappedCommand(s, c); err != nil {
				t.Fatal(c.ID, err)
			}
		}
	}
	if s, err = ApplyCappedCommand(s, BookCommand{ID: "halt", Kind: "halt", At: at}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]BookCommand{
		"buy":                    order("x", "follow", "buy", "0.1", false),
		"buy called reduce only": order("x", "follow", "buy", "0.1", true),
		"sell not marked":        order("x", "follow", "sell", "1", false),
		"more than held":         order("x", "follow", "sell", "1.5", true),
		"sleeve that holds none": order("x", "empty", "sell", "0.5", true),
	} {
		if _, err := ApplyCappedCommand(s, c); err == nil {
			t.Error("halted book accepted", name)
		}
	}
	if s, err = ApplyCappedCommand(s, order("first", "follow", "sell", "0.6", true)); err != nil {
		t.Fatal("halt stopped a bounded reduction", err)
	}
	if _, err = ApplyCappedCommand(s, order("second", "follow", "sell", "0.6", true)); err == nil {
		t.Fatal("two open sells exceed the holding")
	}
	for sleeve, want := range map[string]string{"follow": "0.400000000", "other": "1.000000000", "empty": "0.000000000"} {
		if got, err := SleeveAvailable(s, sleeve, "SPY"); err != nil || got.FloatString(9) != want {
			t.Error(sleeve, got, err)
		}
	}
}
