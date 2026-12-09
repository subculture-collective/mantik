package account

import (
	"strings"
	"testing"
	"time"
)

// TestBorrowAccrualInLedger covers Epic L #256 ledger economics: declared
// borrow rates accrue on shorts between financial events and through the
// snapshot clock, partial covers accrue on the remainder, and the totals
// surface as their own snapshot cost lines.
func TestBorrowAccrualInLedger(t *testing.T) {
	at := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	cfg := DefaultCappedConfig("borrow-book", "broker", Margin, at)
	cfg.OpeningCash = "3000"
	cfg.BorrowRates = map[string]string{"SPY": "0.365"}
	s, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(c BookCommand) {
		t.Helper()
		s, err = ApplyCappedCommand(s, c)
		if err != nil {
			t.Fatalf("%s %s: %v", c.ID, c.Kind, err)
		}
	}
	marks := map[string]string{"SPY": "100"}
	sell := BookOrder{ID: "short", Symbol: "SPY", Quantity: "10", Limit: "100", Fee: "0.01", Side: "sell", AllocationID: "allocation", SleeveID: "sleeve", StrategyID: "strategy", At: at}
	apply(BookCommand{ID: sell.ID, Kind: "reserve", At: at, Order: &sell, Marks: marks})
	apply(BookCommand{ID: "bind-short", Kind: "bind", At: at, OrderID: sell.ID, VenueOrderID: "venue-short"})
	fill := BookFill{ID: "short-fill", OrderID: sell.ID, VenueOrderID: "venue-short", Symbol: "SPY", Quantity: "10", Price: "100", Fee: "0.01", Side: "sell", SourceSHA256: strings.Repeat("a", 64), At: at.Add(time.Hour)}
	apply(BookCommand{ID: fill.ID, Kind: "fill", At: fill.At, Fill: &fill, Marks: marks})

	// Three civil days after the short fill: 10 × $100 × 36.5% × 3/365 = $3.
	snap, err := SnapshotCapped(s, marks, time.Date(2026, 1, 8, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if snap.BorrowFees != "3.000000000" || snap.BorrowFeesBySymbol["SPY"] != "3.000000000" {
		t.Fatalf("borrow lines = %q %v", snap.BorrowFees, snap.BorrowFeesBySymbol)
	}
	if snap.Cash != "3996.990000000" {
		t.Fatalf("cash = %s, want proceeds minus fee minus borrow", snap.Cash)
	}

	// Partial cover on Jan 7: two days on -10 ($2), then one day on -6 ($0.60).
	buyAt := time.Date(2026, 1, 7, 15, 0, 0, 0, time.UTC)
	buy := BookOrder{ID: "cover", Symbol: "SPY", Quantity: "4", Limit: "100", Fee: "0.01", Side: "buy", AllocationID: "allocation", SleeveID: "sleeve", StrategyID: "strategy", At: buyAt}
	apply(BookCommand{ID: buy.ID, Kind: "reserve", At: buyAt, Order: &buy, Marks: marks})
	apply(BookCommand{ID: "bind-cover", Kind: "bind", At: buyAt, OrderID: buy.ID, VenueOrderID: "venue-cover"})
	cover := BookFill{ID: "cover-fill", OrderID: buy.ID, VenueOrderID: "venue-cover", Symbol: "SPY", Quantity: "4", Price: "100", Fee: "0.01", Side: "buy", SourceSHA256: strings.Repeat("b", 64), At: buyAt.Add(time.Hour)}
	apply(BookCommand{ID: cover.ID, Kind: "fill", At: cover.At, Fill: &cover, Marks: marks})

	snap, err = SnapshotCapped(s, marks, time.Date(2026, 1, 8, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if snap.BorrowFees != "2.600000000" || snap.Positions["SPY"] != "-6.000000000" || snap.Cash != "3597.380000000" {
		t.Fatalf("after cover: fees=%s pos=%v cash=%s", snap.BorrowFees, snap.Positions, snap.Cash)
	}
}

func TestBorrowTermsValidation(t *testing.T) {
	at := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	for name, rates := range map[string]map[string]string{
		"negative rate": {"SPY": "-0.05"},
		"bad symbol":    {"spy": "0.05"},
		"bad rate text": {"SPY": "five"},
	} {
		cfg := DefaultCappedConfig("borrow-book", "broker", Margin, at)
		cfg.BorrowRates = rates
		if _, err := NewCappedState(cfg); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// No terms declared: a long-only book snapshots with no borrow lines.
	cfg := DefaultCappedConfig("borrow-book", "broker", Margin, at)
	s, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := SnapshotCapped(s, map[string]string{}, at)
	if err != nil || snap.BorrowFees != "" || snap.BorrowFeesBySymbol != nil {
		t.Fatalf("empty borrow lines = %+v err=%v", snap, err)
	}
}

// TestFinancingAccrualInLedger covers Epic L #257 ledger economics: a
// declared financing rate accrues on debit settled cash as its own cost
// line, distinct from borrow fees.
func TestFinancingAccrualInLedger(t *testing.T) {
	at := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	cfg := DefaultCappedConfig("fin-book", "broker", Margin, at)
	cfg.OpeningCash = "3000"
	cfg.FinancingRate = "0.365"
	s, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(c BookCommand) {
		t.Helper()
		s, err = ApplyCappedCommand(s, c)
		if err != nil {
			t.Fatalf("%s %s: %v", c.ID, c.Kind, err)
		}
	}
	marks := map[string]string{"SPY": "100"}
	buy := BookOrder{ID: "levered", Symbol: "SPY", Quantity: "40", Limit: "100", Fee: "0", Side: "buy", AllocationID: "allocation", SleeveID: "sleeve", StrategyID: "strategy", At: at}
	apply(BookCommand{ID: buy.ID, Kind: "reserve", At: at, Order: &buy, Marks: marks})
	apply(BookCommand{ID: "bind-levered", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: "venue-levered"})
	fill := BookFill{ID: "levered-fill", OrderID: buy.ID, VenueOrderID: "venue-levered", Symbol: "SPY", Quantity: "40", Price: "100", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("c", 64), At: at.Add(time.Hour)}
	apply(BookCommand{ID: fill.ID, Kind: "fill", At: fill.At, Fill: &fill, Marks: marks})

	// Debit is $1,000 (bought $4,000 on $3,000): 3 days at 36.5% = $3.
	snap, err := SnapshotCapped(s, marks, time.Date(2026, 1, 8, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if snap.FinancingInterest != "3.000000000" || snap.Cash != "-1003.000000000" || snap.BorrowFees != "" {
		t.Fatalf("financing = %q cash = %s borrow = %q", snap.FinancingInterest, snap.Cash, snap.BorrowFees)
	}
}

func TestFinancingConfigValidation(t *testing.T) {
	at := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	cfg := DefaultCappedConfig("fin-book", "broker", Cash, at)
	cfg.MaxGrossLeverage = "1.5"
	if _, err := NewCappedState(cfg); err == nil {
		t.Fatal("cash book with leverage above 1.0 accepted")
	}
	cfg = DefaultCappedConfig("fin-book", "broker", Margin, at)
	cfg.FinancingRate = "-0.05"
	if _, err := NewCappedState(cfg); err == nil {
		t.Fatal("negative financing rate accepted")
	}
	cfg = DefaultCappedConfig("fin-book", "broker", Margin, at)
	cfg.MaxGrossLeverage = "0"
	if _, err := NewCappedState(cfg); err == nil {
		t.Fatal("zero leverage ceiling accepted")
	}
}
