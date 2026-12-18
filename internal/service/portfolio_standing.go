package service

import (
	"context"
	"reflect"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// StandingPolicy is independent of the evidence inbox. An owner pins the
// complete launch schedule and approved strategy versions for one window.
type StandingPolicy struct {
	Schedule         PortfolioSchedule
	Strategies       map[string]StandingRule
	MaxSessionMicros int64
}

// StandingRule limits a single paper entry including its full fee allowance.
type StandingRule struct {
	StrategyVersion, Sleeve, PlanVersion string
	MinNetEdgeBPS, MaxEntryMicros        int64
	MaxHolding                           time.Duration
}

func (p StandingPolicy) permits(s PortfolioSchedule, r PortfolioReview, d PortfolioDispatch) bool {
	if !reflect.DeepEqual(p.Schedule, s) || p.MaxSessionMicros <= 0 || p.MaxSessionMicros > s.Policy.RemainingRiskMicros ||
		r.Snapshot.At.Before(s.Start) || !r.Snapshot.At.Before(s.End) || !winningOpportunity(r.Plan, d.OpportunityID) {
		return false
	}
	a, err := dispatchAllocation(r.Plan, d.OpportunityID)
	if err != nil {
		return false
	}
	proposal := a.Check.Proposal
	o := proposal.Opportunity
	rule, ok := p.Strategies[o.StrategyID]
	return ok && rule.StrategyVersion != "" && rule.StrategyVersion == o.StrategyVersion &&
		rule.Sleeve != "" && rule.Sleeve == d.Sleeve && rule.PlanVersion != "" && rule.PlanVersion == d.Plan.Version &&
		rule.MinNetEdgeBPS > 0 && a.Comparison.NetEdgeBPS >= rule.MinNetEdgeBPS &&
		a.CostMicros > 0 && a.CostMicros <= rule.MaxEntryMicros && a.CostMicros <= p.MaxSessionMicros &&
		!proposal.ProposedAt.Before(s.Start) && rule.MaxHolding > 0 && d.Plan.ExitBy.After(r.Snapshot.At) &&
		d.Plan.ExitBy.Sub(r.Snapshot.At) <= rule.MaxHolding
}

// Gate the actual reserve append under the same locks as the native books.
// Counting original commitments also charges ambiguous and released orders.
// Existing reservations, reconciliation and exits are never blocked here.
type standingStore struct {
	PortfolioRuntimeStore
	policy  StandingPolicy
	version int64
	cost    int64
}

func (s standingStore) PortfolioReservations(ctx context.Context, id, stock, sim string, write storage.ReservationWriter) ([]portfolio.Record, error) {
	if write == nil {
		return s.PortfolioRuntimeStore.PortfolioReservations(ctx, id, stock, sim, nil)
	}
	return s.PortfolioRuntimeStore.PortfolioReservations(ctx, id, stock, sim, func(rows []portfolio.Record, books storage.PortfolioBooks) (portfolio.Record, error) {
		next, err := write(rows, books)
		if err == nil && next.Command.Kind == "reserve" && !s.admits(rows, next) {
			return portfolio.Record{}, errRuntime
		}
		return next, err
	})
}

func (s standingStore) admits(rows []portfolio.Record, next portfolio.Record) bool {
	window := s.policy.Schedule
	if next.At.Before(window.Start) || !next.At.Before(window.End) || next.Command.ExpectedVersion != s.version {
		return false
	}
	return next.Command.Terms.AmountMicros == s.cost && s.fits(rows)
}

// Check before binding a position, then check again under the writer lock.
func (s standingStore) fits(rows []portfolio.Record) bool {
	if int64(len(rows)) != s.version || s.cost <= 0 {
		return false
	}
	left := s.policy.MaxSessionMicros
	for _, r := range rows {
		if r.Command.Kind != "reserve" || r.At.Before(s.policy.Schedule.Start) {
			continue
		}
		amount := r.Command.Terms.AmountMicros
		if amount <= 0 || amount > left {
			return false
		}
		left -= amount
	}
	return s.cost <= left
}
