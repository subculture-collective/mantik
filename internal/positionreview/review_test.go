package positionreview

import (
	"math"
	"testing"
	"time"
)

// All times, terms and observations are synthetic.
type fixture struct {
	at     time.Time
	plan   Plan
	pos    Position
	bid    Quote
	signal Signal
}

func stock() fixture {
	at := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	first := at.Add(-30 * time.Minute)
	m := Market{"stock", "FIX", "long"}
	return fixture{
		at: at,
		plan: Plan{
			Version: "plan-v1", ThesisID: "thesis-1", Market: m,
			StopMicros: 90_000_000, TargetMicros: 120_000_000,
			MaxHolding: time.Hour, MaxQuoteAge: time.Minute, MaxSignalAge: 5 * time.Minute,
			TrimQuantity: 4, AllocationBidMicros: 110_000_000,
		},
		pos:    Position{PlanVersion: "plan-v1", FirstFillAt: first, LastFillAt: first, Entered: 10},
		bid:    Quote{Evidence{"book", at.Add(-time.Minute), at}, m, 105_000_000},
		signal: Signal{Evidence{"signal", at.Add(-5 * time.Minute), at}, "plan-v1", "thesis-1", "intact"},
	}
}

func (f fixture) check(t *testing.T, want Result) {
	t.Helper()
	for range 2 {
		if got := Review(f.at, f.plan, f.pos, f.bid, f.signal); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

func TestProtection(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*fixture)
		want Protection
	}{
		{"stop without signal", func(f *fixture) { f.bid.BidMicros = f.plan.StopMicros; f.signal = Signal{} }, Stop},
		{"target over allocation", func(f *fixture) { f.bid.BidMicros = f.plan.TargetMicros }, Target},
		{"target over trim", func(f *fixture) { f.bid.BidMicros = f.plan.TargetMicros; f.signal.State = "weakened" }, Target},
		{"invalidation over allocation", func(f *fixture) { f.bid.BidMicros = f.plan.AllocationBidMicros; f.signal.State = "invalidated" }, Invalidation},
		{"stop over invalidation", func(f *fixture) { f.bid.BidMicros = f.plan.StopMicros; f.signal.State = "invalidated" }, Stop},
		{"first fill deadline over stop and invalidation", func(f *fixture) {
			f.pos.FirstFillAt = f.at.Add(-f.plan.MaxHolding)
			f.bid.BidMicros = f.plan.StopMicros
			f.signal.State = "invalidated"
		}, Deadline},
		{"target despite missing discretionary terms", func(f *fixture) {
			f.plan.MaxSignalAge = 0
			f.plan.AllocationBidMicros = -1
			f.bid.BidMicros = f.plan.TargetMicros
		}, Target},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stock()
			f.pos.Exited, f.pos.PendingExit = 2, 3
			tc.edit(&f)
			f.check(t, Result{Action: Exit, Reason: string(tc.want), Protection: tc.want, Quantity: 5})
		})
	}
}

func TestProtectionWithoutPriceAndAfterRecovery(t *testing.T) {
	f := stock()
	f.signal.State = "invalidated"
	f.bid = Quote{}
	f.check(t, Result{Action: Unavailable, Reason: "bid_unavailable", Protection: Invalidation})

	f = stock()
	f.pos.FirstFillAt = f.at.Add(-f.plan.MaxHolding)
	f.bid.ObservedAt = f.bid.ObservedAt.Add(-time.Nanosecond)
	f.signal = Signal{}
	f.check(t, Result{Action: Unavailable, Reason: "bid_unavailable", Protection: Deadline})

	f = stock()
	f.bid.BidMicros = f.plan.StopMicros
	f.pos.PendingExit = f.pos.Entered
	f.check(t, Result{Action: Unavailable, Reason: "exit_pending", Protection: Stop})
	// Two units filled and the rest of the exit expired. The price recovered.
	f.pos.Triggered = Stop
	f.pos.PendingExit, f.pos.Exited = 0, 2
	f.bid.BidMicros = f.plan.AllocationBidMicros
	f.check(t, Result{Action: Exit, Reason: "stop_loss", Protection: Stop, Quantity: 8})
}

func TestTrimAcrossPartialFills(t *testing.T) {
	f := stock()
	original := f.plan
	f.signal.State = "weakened"
	f.pos.Entered = 3
	f.check(t, Result{Action: Reduce, Reason: "thesis_weakened", Quantity: 3})
	f.pos.Entered = 8
	f.pos.LastFillAt = f.at.Add(-10 * time.Minute)
	f.pos.Exited, f.pos.PendingExit = 1, 2
	f.check(t, Result{Action: Reduce, Reason: "thesis_weakened", Quantity: 1})
	f.pos.PendingExit++
	f.check(t, Result{Action: Hold, Reason: "trim_covered"})
	f.pos.PendingExit, f.pos.Exited = 0, 4
	f.check(t, Result{Action: Hold, Reason: "trim_covered"})
	if f.plan != original {
		t.Fatal("review changed entry plan")
	}
}

func TestContinuingWinner(t *testing.T) {
	f := stock()
	f.check(t, Result{Action: Hold, Reason: "thesis_intact"})
	f.bid.BidMicros = f.plan.AllocationBidMicros
	f.check(t, Result{Action: RequestAllocation, Reason: "allocation_threshold"})
	f.pos.PendingExit = 1
	f.check(t, Result{Action: Hold, Reason: "exit_pending"})
	f.pos.PendingExit = 0
	f.plan.AllocationBidMicros = 0
	f.check(t, Result{Action: Hold, Reason: "thesis_intact"})
}

func TestAbstain(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		edit         func(*fixture)
	}{
		{"unfilled", "no_position", func(f *fixture) { f.pos.Entered = 0 }},
		{"flat", "no_position", func(f *fixture) { f.pos.Exited = 10 }},
		{"exit reserved", "exit_pending", func(f *fixture) { f.pos.PendingExit = 10 }},
		{"negative", "invalid_quantity", func(f *fixture) { f.pos.PendingExit = -1 }},
		{"oversold", "invalid_quantity", func(f *fixture) { f.pos.Exited = 11 }},
		{"overcommitted", "invalid_quantity", func(f *fixture) { f.pos.Entered = math.MaxInt64; f.pos.Exited = 1; f.pos.PendingExit = math.MaxInt64 }},
		{"future fill", "invalid_fill_time", func(f *fixture) { f.pos.LastFillAt = f.at.Add(time.Nanosecond) }},
		{"unknown trigger", "invalid_protection", func(f *fixture) { f.pos.Triggered = "unknown" }},
		{"wrong plan", "invalid_plan", func(f *fixture) { f.pos.PlanVersion = "other" }},
		{"short", "invalid_plan", func(f *fixture) { f.plan.Market.Side = "short" }},
		{"unsupported venue", "invalid_plan", func(f *fixture) { f.plan.Market.Venue = "other" }},
		{"unpriced", "bid_unavailable", func(f *fixture) { f.bid.BidMicros = 0 }},
		{"fractional cent", "bid_unavailable", func(f *fixture) { f.bid.BidMicros++ }},
		{"wrong stock", "bid_unavailable", func(f *fixture) { f.bid.Market.Instrument = "OTHER" }},
		{"stale stop", "bid_unavailable", func(f *fixture) {
			f.bid.BidMicros = f.plan.StopMicros
			f.bid.ObservedAt = f.bid.ObservedAt.Add(-time.Nanosecond)
		}},
		{"at first fill", "bid_unavailable", func(f *fixture) { f.plan.MaxQuoteAge = time.Hour; f.bid.ObservedAt = f.pos.FirstFillAt }},
		{"future bid", "bid_unavailable", func(f *fixture) { f.bid.AvailableAt = f.at.Add(time.Nanosecond) }},
		{"reversed clocks", "bid_unavailable", func(f *fixture) { f.bid.AvailableAt = f.bid.ObservedAt.Add(-time.Second) }},
		{"missing signal", "signal_unavailable", func(f *fixture) { f.signal = Signal{} }},
		{"unknown signal", "signal_unavailable", func(f *fixture) { f.signal.State = "buy" }},
		{"unbound", "signal_unavailable", func(f *fixture) { f.signal.ThesisID = "new" }},
		{"wrong version", "signal_unavailable", func(f *fixture) { f.signal.PlanVersion = "new" }},
		{"stale invalidation", "signal_unavailable", func(f *fixture) {
			f.signal.State = "invalidated"
			f.signal.ObservedAt = f.signal.ObservedAt.Add(-time.Nanosecond)
		}},
		{"future winner", "signal_unavailable", func(f *fixture) {
			f.bid.BidMicros = f.plan.AllocationBidMicros
			f.signal.AvailableAt = f.at.Add(time.Second)
		}},
		{"no trim", "trim_unspecified", func(f *fixture) { f.signal.State = "weakened"; f.plan.TrimQuantity = 0 }},
		{"invalid threshold", "invalid_allocation_threshold", func(f *fixture) { f.plan.AllocationBidMicros = f.plan.StopMicros }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stock()
			tc.edit(&f)
			f.check(t, Result{Action: Unavailable, Reason: tc.reason})
		})
	}
}

func TestKalshiHeldSide(t *testing.T) {
	for _, side := range []string{"yes", "no"} {
		t.Run(side, func(t *testing.T) {
			f := stock()
			f.plan.Market = Market{"kalshi", "FIX-EVENT", side}
			f.plan.StopMicros, f.plan.TargetMicros, f.plan.AllocationBidMicros = 100_000, 850_001, 0
			f.bid.Market = f.plan.Market
			f.bid.BidMicros = 850_001
			f.check(t, Result{Action: Exit, Reason: "profit_target", Protection: Target, Quantity: 10})
			f.bid.BidMicros = 1_000_000
			f.check(t, Result{Action: Unavailable, Reason: "bid_unavailable"})
			f.bid.BidMicros = 90_000
			f.bid.Market.Side = map[string]string{"yes": "no", "no": "yes"}[side]
			f.check(t, Result{Action: Unavailable, Reason: "bid_unavailable"})
		})
	}
}

func TestExitConservation(t *testing.T) {
	for _, entered := range []int64{1, 3, 4, 7, math.MaxInt64} {
		for _, exited := range []int64{0, entered / 2, entered - 1} {
			open := entered - exited
			for _, pending := range []int64{0, open / 2, open - 1, open} {
				for _, state := range []string{"weakened", "invalidated"} {
					f := stock()
					f.pos.Entered, f.pos.Exited, f.pos.PendingExit = entered, exited, pending
					f.signal.State = state
					got := Review(f.at, f.plan, f.pos, f.bid, f.signal)
					want := open - pending
					if state == "weakened" {
						want = max(0, min(entered, f.plan.TrimQuantity)-(exited+pending))
					}
					if got.Quantity != want {
						t.Fatalf("%s on %+v gave %+v, want %d units", state, f.pos, got, want)
					}
					f.pos.PendingExit += got.Quantity
					f.pos.Triggered = got.Protection
					if next := Review(f.at, f.plan, f.pos, f.bid, f.signal); next.Quantity != 0 {
						t.Fatalf("repeated %s on %+v gave %+v", state, f.pos, next)
					}
				}
			}
		}
	}
}

func TestStopWithoutProfitTarget(t *testing.T) {
	f := stock()
	f.plan.TargetMicros = 0
	f.bid.BidMicros = f.plan.StopMicros
	f.check(t, Result{Action: Exit, Reason: "stop_loss", Protection: Stop, Quantity: f.pos.Entered})
	f.bid.BidMicros = f.plan.AllocationBidMicros
	f.check(t, Result{Action: RequestAllocation, Reason: "allocation_threshold"})
	f.plan.TargetMicros = f.plan.StopMicros
	f.check(t, Result{Action: Unavailable, Reason: "invalid_plan"})
}

func TestFractionalPositionAtEntryDeadline(t *testing.T) {
	f := stock()
	f.plan.TargetMicros = 0
	f.plan.ExitBy = f.at
	f.plan.MaxHolding = 0
	f.pos.Entered = StockUnitsPerShare / 8
	f.pos.Exited = 100_000_000
	f.pos.PendingExit = 24_999_999
	f.pos.LastFillAt = f.at.Add(-2 * time.Minute)
	f.plan.ExitBy = f.at.Add(time.Nanosecond)
	f.check(t, Result{Action: Hold, Reason: "exit_pending"})
	f.plan.ExitBy = f.at
	f.check(t, Result{Action: Exit, Reason: "holding_deadline", Protection: Deadline, Quantity: 1})
	f.plan.MaxHolding = time.Hour
	f.check(t, Result{Action: Exit, Reason: "holding_deadline", Protection: Deadline, Quantity: 1})
	f.plan.ExitBy = f.at.Add(time.Hour)
	f.plan.MaxHolding = f.at.Sub(f.pos.FirstFillAt)
	f.check(t, Result{Action: Exit, Reason: "holding_deadline", Protection: Deadline, Quantity: 1})
	f.plan.MaxHolding = 0
	f.plan.ExitBy = time.Time{}
	f.check(t, Result{Action: Unavailable, Reason: "invalid_plan"})
}
