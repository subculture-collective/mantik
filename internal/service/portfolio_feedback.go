package service

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// FeedbackPolicy is a prospective declaration for one strategy version and
// paper sleeve. Limits apply exclusively to later entries.
type FeedbackPolicy struct {
	ID, Book, Sleeve, StrategyID, StrategyVersion string
	Venue                                         portfolio.Venue
	DeclaredAt                                    time.Time
	CapMicros, ReducedCapMicros                   int64
	MinClosed, SuspendLosses, RecoveryWins        int
	CutDrawdownMicros, RetireDrawdownMicros       int64
}

func (p FeedbackPolicy) valid(at time.Time) bool {
	for _, id := range []string{p.ID, p.Book, p.Sleeve, p.StrategyID, p.StrategyVersion} {
		if id == "" || strings.TrimSpace(id) != id {
			return false
		}
	}
	return (p.Venue == portfolio.Stocks || p.Venue == portfolio.Kalshi) &&
		!p.DeclaredAt.IsZero() && !at.Before(p.DeclaredAt) &&
		p.CapMicros > p.ReducedCapMicros && p.ReducedCapMicros > 0 &&
		p.MinClosed > 0 && p.SuspendLosses > 0 && p.RecoveryWins > 0 &&
		p.CutDrawdownMicros > 0 && p.RetireDrawdownMicros > p.CutDrawdownMicros
}

// PositionOutcome separates realized net of paid fees from the remaining
// inventory's unrealized result. Nil means there is no usable held-side bid.
type PositionOutcome struct {
	OpportunityID, AllocationID       string
	FirstFillAt, ClosedAt, ReviewedAt time.Time
	Exposure                          time.Duration
	FeesMicros, RealizedMicros        int64
	MarkedMicros                      *int64
}

// BudgetFeedback is advisory. No minimum sample, recovery or profit can
// increase the ceiling, grant qualification or restrict protective exits.
type BudgetFeedback struct {
	Policy                                             FeedbackPolicy
	At                                                 time.Time
	Positions                                          []PositionOutcome
	Closed, ConsecutiveLosses, ConsecutiveWins         int
	ClosedNetMicros, DrawdownMicros, MaxDrawdownMicros int64
	Recommendation                                     string
	FutureEntryCapMicros                               int64
	RecoveryReview                                     bool
}

// ReviewPaperBudget replays detached owner evidence through at. The caller
// supplies the complete histories and original allocation rows by reference.
func ReviewPaperBudget(at time.Time, p FeedbackPolicy, book storage.PositionBook, histories []pr.History, allocations map[string]portfolio.Allocation) (BudgetFeedback, error) {
	if !p.valid(at) {
		return BudgetFeedback{}, errors.New("invalid paper feedback policy")
	}
	source, err := feedbackSource(at, p, book)
	if err != nil {
		return BudgetFeedback{}, err
	}
	var rows []PositionOutcome
	seen := map[string]bool{}
	for _, h := range histories {
		b := h.Binding
		o := b.Decision.Proposal.Opportunity
		if b.Book != p.Book || b.Sleeve != p.Sleeve || o.StrategyID != p.StrategyID || o.StrategyVersion != p.StrategyVersion ||
			b.Plan.Market.Venue != source.venue || b.Decision.At.Before(p.DeclaredAt) || b.Decision.At.After(at) {
			continue
		}
		n := 0
		for n < len(h.Records) && !h.Records[n].Tick.At.After(at) {
			n++
		}
		h.Records = h.Records[:n]
		if n == 0 {
			continue
		}
		units, ok := allocations[b.Allocation].FundedUnits(b.Decision)
		if !ok || seen[b.ID()] || h.Records[n-1].Position.Entered > units {
			return BudgetFeedback{}, pr.ErrHistory
		}
		seen[b.ID()] = true
		effects, err := source.effects(h)
		if err != nil {
			return BudgetFeedback{}, err
		}
		if err = h.Validate(effects); err != nil {
			return BudgetFeedback{}, err
		}
		// Official payouts are not reviewed sales.
		if pos := h.Records[n-1].Position; pos.Entered == 0 || pos.Settled != 0 {
			continue
		}
		row, _, err := source.measure(h, at)
		if err != nil {
			return BudgetFeedback{}, err
		}
		rows = append(rows, row)
	}
	return replayFeedback(at, p, rows)
}

func replayFeedback(at time.Time, p FeedbackPolicy, rows []PositionOutcome) (BudgetFeedback, error) {
	// A late close joins the series only when its review becomes available.
	slices.SortFunc(rows, func(a, b PositionOutcome) int {
		return cmp.Or(a.ReviewedAt.Compare(b.ReviewedAt), cmp.Compare(a.OpportunityID, b.OpportunityID))
	})
	r := BudgetFeedback{At: at, Policy: p, Positions: rows, Recommendation: "insufficient_evidence", FutureEntryCapMicros: p.CapMicros}
	var peak int64
	for _, x := range rows {
		if x.ClosedAt.IsZero() {
			continue
		}
		net := x.RealizedMicros
		if net > 0 && r.ClosedNetMicros > math.MaxInt64-net || net < 0 && r.ClosedNetMicros < math.MinInt64-net {
			return BudgetFeedback{}, errors.New("paper feedback net overflow")
		}
		r.Closed++
		r.ClosedNetMicros += net
		peak = max(peak, r.ClosedNetMicros)
		if r.ClosedNetMicros < peak-math.MaxInt64 {
			return BudgetFeedback{}, errors.New("paper feedback drawdown overflow")
		}
		r.DrawdownMicros = peak - r.ClosedNetMicros
		r.MaxDrawdownMicros = max(r.MaxDrawdownMicros, r.DrawdownMicros)
		if net < 0 {
			r.ConsecutiveLosses++
		} else {
			r.ConsecutiveLosses = 0
		}
		if net > 0 {
			r.ConsecutiveWins++
		} else {
			r.ConsecutiveWins = 0
		}
		switch {
		case r.MaxDrawdownMicros >= p.RetireDrawdownMicros:
			r.Recommendation, r.FutureEntryCapMicros = "retire", 0
		case r.Recommendation == "suspend" || r.ConsecutiveLosses >= p.SuspendLosses:
			r.Recommendation, r.FutureEntryCapMicros = "suspend", 0
		case r.MaxDrawdownMicros >= p.CutDrawdownMicros:
			r.Recommendation, r.FutureEntryCapMicros = "reduce", p.ReducedCapMicros
		case r.Closed >= p.MinClosed:
			r.Recommendation = "hold"
		}
	}
	r.RecoveryReview = (r.Recommendation == "reduce" || r.Recommendation == "suspend") &&
		r.Closed >= p.MinClosed && r.ConsecutiveWins >= p.RecoveryWins && r.DrawdownMicros == 0
	return r, nil
}
