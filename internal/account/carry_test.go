package account

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// carryBook applies fills and deposits to a $3,000 margin book. Borrow and
// financing cost 0.1% a day, so $1,000 costs $1 a day.
type carryBook struct {
	t     *testing.T
	state CappedState
	marks map[string]string
	fills int
}

func newCarryBook(t *testing.T) *carryBook {
	t.Helper()
	cfg := DefaultCappedConfig("carry-book", "broker", Margin, carryDay(1, 5))
	cfg.OpeningCash, cfg.FinancingRate = "3000", "0.365"
	cfg.BorrowRates = map[string]string{"SPY": "0.365"}
	s, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &carryBook{t: t, state: s, marks: map[string]string{"SPY": "100", "QQQ": "100"}}
}

func carryDay(month time.Month, day int) time.Time {
	return time.Date(2026, month, day, 15, 0, 0, 0, time.UTC)
}

func (b *carryBook) apply(c BookCommand) {
	b.t.Helper()
	s, err := ApplyCappedCommand(b.state, c)
	if err != nil {
		b.t.Fatalf("%s %s: %v", c.ID, c.Kind, err)
	}
	b.state = s
}

func (b *carryBook) trade(at time.Time, side, symbol, quantity string) {
	b.t.Helper()
	b.fills++
	id := fmt.Sprintf("order-%d", b.fills)
	o := BookOrder{ID: id, Symbol: symbol, Quantity: quantity, Limit: "100", Fee: "0", Side: side, At: at}
	b.apply(BookCommand{ID: "reserve-" + id, Kind: "reserve", At: at, Order: &o, Marks: b.marks})
	b.apply(BookCommand{ID: "bind-" + id, Kind: "bind", At: at, OrderID: id, VenueOrderID: "venue-" + id})
	f := BookFill{ID: "fill-" + id, OrderID: id, VenueOrderID: "venue-" + id, Symbol: symbol, Quantity: quantity, Price: "100", Fee: "0", Side: side, SourceSHA256: strings.Repeat("a", 64), At: at}
	b.apply(BookCommand{ID: f.ID, Kind: "fill", At: at, Fill: &f, Marks: b.marks})
}

// deposit applies the scheduled $500 slot that falls on the given day.
func (b *carryBook) deposit(at time.Time) {
	b.t.Helper()
	due, err := b.state.Config.DueDeposits(at)
	if err != nil || len(due) == 0 {
		b.t.Fatal("no scheduled deposit", err)
	}
	b.apply(due[len(due)-1])
}

func (b *carryBook) expect(at time.Time, borrow, financing string) {
	b.t.Helper()
	snap, err := SnapshotCapped(b.state, b.marks, at)
	if err != nil {
		b.t.Fatal(err)
	}
	if snap.BorrowFees != borrow || snap.FinancingInterest != financing {
		b.t.Fatalf("at %s borrow=%q financing=%q, want %q and %q", at.Format(time.DateOnly), snap.BorrowFees, snap.FinancingInterest, borrow, financing)
	}
}

func TestBorrowClockRestartsAfterACover(t *testing.T) {
	b := newCarryBook(t)
	b.trade(carryDay(1, 5), "sell", "SPY", "10")
	b.trade(carryDay(1, 7), "buy", "SPY", "10")
	b.trade(carryDay(4, 7), "sell", "SPY", "10")
	// Two days on the first short and one on the second; flat days cost nothing.
	b.expect(carryDay(4, 8), "3.000000000", "")
}

func TestBorrowAccruesAcrossADeposit(t *testing.T) {
	b := newCarryBook(t)
	b.trade(carryDay(1, 5), "sell", "SPY", "10")
	b.deposit(carryDay(1, 9))
	b.expect(carryDay(1, 30), "25.000000000", "")
	b.trade(carryDay(1, 30), "buy", "SPY", "10")
	b.expect(carryDay(1, 30), "25.000000000", "")
}

// Sale proceeds offset the debit from their settlement date, even when the
// book's next financial event is weeks later.
func TestFinancingStopsWhenProceedsSettle(t *testing.T) {
	b := newCarryBook(t)
	b.trade(carryDay(1, 5), "buy", "SPY", "30")
	b.trade(carryDay(1, 20), "sell", "SPY", "30")
	b.trade(carryDay(1, 20), "buy", "QQQ", "30")
	// An observation after settlement must not hide the financed day.
	b.apply(BookCommand{ID: "observe", Kind: "risk_observe", At: carryDay(1, 22), Marks: b.marks})
	b.expect(carryDay(2, 20), "", "3.000000000")
	b.deposit(carryDay(2, 20))
	b.expect(carryDay(2, 20), "", "3.000000000")
}

func TestOwnerBookReconcilesBorrowAndFinancing(t *testing.T) {
	b := newCarryBook(t)
	b.trade(carryDay(1, 5), "sell", "SPY", "10")
	b.trade(carryDay(1, 7), "buy", "SPY", "10")
	b.trade(carryDay(1, 12), "buy", "QQQ", "40")
	b.trade(carryDay(1, 14), "sell", "QQQ", "10")
	at := carryDay(1, 14)
	b.expect(at, "2.000000000", "2.004000000")
	v, err := ReadOwnerBook(b.state, at)
	if err != nil {
		t.Fatal(err)
	}
	e := v.Execution
	if e.BorrowFees != "2" || e.FinancingInterest != "2.004" || e.CashDelta != "-3000" || e.ReconciledCash != "-4.004" || e.Validate(v.Cash) != nil {
		t.Fatalf("%+v cash=%s", e, v.Cash)
	}
	for _, charge := range []string{"", "1", "-2"} {
		bad := *e
		bad.BorrowFees = charge
		if bad.Validate(v.Cash) == nil {
			t.Fatal("unreconciled borrow fee accepted", charge)
		}
	}
}
