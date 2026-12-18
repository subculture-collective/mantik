// Package positionreview reassesses one open paper position without placing
// orders, changing its entry plan or granting exposure.
package positionreview

import (
	"strings"
	"time"
)

// StockUnitsPerShare sets the unit for all stock fills, trims and results.
// Kalshi quantities count whole contracts.
const StockUnitsPerShare int64 = 1_000_000_000

// Market identifies the held asset. A Kalshi bid is for the owned outcome.
type Market struct {
	Venue, Instrument, Side string
}

// Plan is the frozen entry decision. Version identifies these exact terms.
// ExitBy and MaxHolding are independent deadlines. At least one is required.
// Zero TargetMicros or AllocationBidMicros disables that optional threshold.
type Plan struct {
	Version, ThesisID                     string
	Market                                Market
	StopMicros, TargetMicros              int64
	ExitBy                                time.Time
	MaxHolding, MaxQuoteAge, MaxSignalAge time.Duration
	TrimQuantity, AllocationBidMicros     int64
}

// Position is a reconciled snapshot of cumulative actual fills and outstanding
// unfilled exit units for one plan. FirstFillAt never advances on partial fills.
type Position struct {
	PlanVersion                  string
	FirstFillAt, LastFillAt      time.Time
	Entered, Exited, PendingExit int64
	// Settled counts contracts retired by an official result, separately from sales.
	Settled int64 `json:",omitempty"`
	// Triggered retains a prior protective obligation until fully closed.
	Triggered Protection
}

// Open counts units still held, including pending exits.
func (p Position) Open() int64 { return p.Entered - p.Exited - p.Settled }

// Evidence identifies a source and when its observation became knowable.
type Evidence struct {
	ID                      string
	ObservedAt, AvailableAt time.Time
}

// Quote supplies the held side's bid in integer microdollars.
type Quote struct {
	Evidence
	Market    Market
	BidMicros int64
}

// Signal reports the original thesis as intact, weakened or invalidated.
// It cannot supply a quantity or change an exit condition.
type Signal struct {
	Evidence
	PlanVersion, ThesisID, State string
}

// Protection is an exit obligation independent of discretionary recommendations.
type Protection string

const (
	EntryOutsidePlan Protection = "entry_outside_plan"
	Deadline         Protection = "holding_deadline"
	Stop             Protection = "stop_loss"
	Target           Protection = "profit_target"
	Invalidation     Protection = "thesis_invalidated"
)

// Action is a recommendation only.
type Action string

const (
	Unavailable       Action = "unavailable"
	Hold              Action = "hold"
	Reduce            Action = "reduce"
	Exit              Action = "exit"
	RequestAllocation Action = "request_allocation"
)

// Result keeps a due protection visible even when no new exit is possible.
// Quantity is exclusively the number of additional units to close.
type Result struct {
	Action     Action
	Reason     string
	Protection Protection
	Quantity   int64
}

func (m Market) validPrice(price int64) bool {
	if price <= 0 || strings.TrimSpace(m.Instrument) == "" {
		return false
	}
	switch m.Venue {
	case "stock":
		return m.Side == "long" && price%10_000 == 0
	case "kalshi":
		return (m.Side == "yes" || m.Side == "no") && price < 1_000_000
	default:
		return false
	}
}

func (e Evidence) current(after, at time.Time, maxAge time.Duration) bool {
	return strings.TrimSpace(e.ID) != "" && e.ObservedAt.After(after) &&
		!e.AvailableAt.Before(e.ObservedAt) && !e.AvailableAt.After(at) &&
		maxAge > 0 && !e.ObservedAt.Before(at.Add(-maxAge))
}

// Review uses only the supplied snapshot at the injected review time. Callers
// retain a returned protection across reviews, even if the bid recovers.
func Review(at time.Time, plan Plan, pos Position, bid Quote, signal Signal) Result {
	if at.IsZero() || strings.TrimSpace(plan.Version) == "" || pos.PlanVersion != plan.Version ||
		strings.TrimSpace(plan.ThesisID) == "" || plan.MaxHolding < 0 || (plan.MaxHolding == 0 && plan.ExitBy.IsZero()) || plan.MaxQuoteAge <= 0 ||
		!plan.Market.validPrice(plan.StopMicros) ||
		(plan.TargetMicros != 0 && (!plan.Market.validPrice(plan.TargetMicros) || plan.StopMicros >= plan.TargetMicros)) {
		return Result{Action: Unavailable, Reason: "invalid_plan"}
	}
	if pos.Entered < 0 || pos.Exited < 0 || pos.Exited > pos.Entered ||
		pos.Settled < 0 || pos.Settled != 0 && (plan.Market.Venue != "kalshi" || pos.Settled != pos.Entered-pos.Exited) ||
		pos.PendingExit < 0 || pos.PendingExit > pos.Open() {
		return Result{Action: Unavailable, Reason: "invalid_quantity"}
	}
	if pos.Open() == 0 {
		return Result{Action: Unavailable, Reason: "no_position"}
	}
	if pos.FirstFillAt.IsZero() || pos.LastFillAt.Before(pos.FirstFillAt) || pos.LastFillAt.After(at) {
		return Result{Action: Unavailable, Reason: "invalid_fill_time"}
	}

	free := pos.Open() - pos.PendingExit
	priced := bid.Market == plan.Market && plan.Market.validPrice(bid.BidMicros) &&
		bid.current(pos.FirstFillAt, at, plan.MaxQuoteAge)
	current := signal.PlanVersion == plan.Version && signal.ThesisID == plan.ThesisID &&
		signal.current(pos.FirstFillAt, at, plan.MaxSignalAge)

	due := pos.Triggered
	switch due {
	case EntryOutsidePlan:
		if plan.Market.Venue != "stock" {
			return Result{Action: Unavailable, Reason: "invalid_protection"}
		}
		priced = priced && !bid.ObservedAt.Before(pos.LastFillAt)
	case Deadline, Stop, Target, Invalidation:
		// Already triggered. A later quote or thesis cannot undo it.
	case "":
		switch {
		case !plan.ExitBy.IsZero() && !at.Before(plan.ExitBy),
			plan.MaxHolding > 0 && !at.Before(pos.FirstFillAt.Add(plan.MaxHolding)):
			due = Deadline
		case priced && bid.BidMicros <= plan.StopMicros:
			due = Stop
		case priced && plan.TargetMicros > 0 && bid.BidMicros >= plan.TargetMicros:
			due = Target
		case current && signal.State == "invalidated":
			due = Invalidation
		}
	default:
		return Result{Action: Unavailable, Reason: "invalid_protection"}
	}
	switch {
	case free == 0:
		return Result{Action: Unavailable, Reason: "exit_pending", Protection: due}
	case !priced:
		return Result{Action: Unavailable, Reason: "bid_unavailable", Protection: due}
	case due != "":
		return Result{Action: Exit, Reason: string(due), Protection: due, Quantity: free}
	case !current:
		return Result{Action: Unavailable, Reason: "signal_unavailable"}
	}

	switch signal.State {
	case "weakened":
		// TrimQuantity is cumulative. Never trim twice on repeated evidence.
		if plan.TrimQuantity <= 0 {
			return Result{Action: Unavailable, Reason: "trim_unspecified"}
		}
		remaining := plan.TrimQuantity - pos.Exited - pos.PendingExit
		if remaining <= 0 {
			return Result{Action: Hold, Reason: "trim_covered"}
		}
		return Result{Action: Reduce, Reason: "thesis_weakened", Quantity: min(remaining, free)}
	case "intact":
		if pos.PendingExit > 0 {
			return Result{Action: Hold, Reason: "exit_pending"}
		}
		if plan.AllocationBidMicros != 0 {
			if !plan.Market.validPrice(plan.AllocationBidMicros) || plan.AllocationBidMicros <= plan.StopMicros ||
				(plan.TargetMicros > 0 && plan.AllocationBidMicros >= plan.TargetMicros) {
				return Result{Action: Unavailable, Reason: "invalid_allocation_threshold"}
			}
			if bid.BidMicros >= plan.AllocationBidMicros {
				return Result{Action: RequestAllocation, Reason: "allocation_threshold"}
			}
		}
		return Result{Action: Hold, Reason: "thesis_intact"}
	default:
		return Result{Action: Unavailable, Reason: "signal_unavailable"}
	}
}
