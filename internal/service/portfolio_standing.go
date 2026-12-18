package service

import (
	"context"
	"reflect"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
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

// PortfolioRecurrence permits entries only during the selected daily venue
// windows. Start and End remain the owner's explicit, half-open outer bounds.
type PortfolioRecurrence struct {
	Stock  bool `json:"stock"`
	Kalshi bool `json:"kalshi"`
}

// validRecurrence reports whether the optional recurring declaration is valid.
// A nil declaration is the valid legacy exact-window form.
func (s PortfolioSchedule) validRecurrence() bool {
	return s.Recurrence == nil || s.Recurrence.Stock || s.Recurrence.Kalshi
}

// window returns the active half-open authorization window for venue. No
// recurrence keeps the legacy exact Start/End behavior. An empty venue is for
// preflight before a winning venue is known; it accepts either active venue.
func (s PortfolioSchedule) window(at time.Time, venue string) (start, end time.Time, ok bool) {
	if at.IsZero() || s.Start.IsZero() || !s.End.After(s.Start) {
		return time.Time{}, time.Time{}, false
	}
	at = at.UTC()
	if s.Recurrence == nil {
		return s.Start, s.End, !at.Before(s.Start) && at.Before(s.End)
	}
	if !s.validRecurrence() {
		return time.Time{}, time.Time{}, false
	}
	if venue == "" {
		if start, end, ok = s.window(at, "stock"); ok {
			return start, end, true
		}
		return s.window(at, "kalshi")
	}
	switch venue {
	case "stock":
		if !s.Recurrence.Stock {
			return time.Time{}, time.Time{}, false
		}
		local := exchangecalendar.NewYork(at)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
		if !exchangecalendar.At(at).Session(day) {
			return time.Time{}, time.Time{}, false
		}
		zone := local.Location()
		start = time.Date(local.Year(), local.Month(), local.Day(), 9, 30, 0, 0, zone).UTC()
		closeHour := 16
		if nyseEarlyClose(day) {
			closeHour = 13
		}
		end = time.Date(local.Year(), local.Month(), local.Day(), closeHour, 0, 0, 0, zone).UTC()
	case "kalshi":
		if !s.Recurrence.Kalshi {
			return time.Time{}, time.Time{}, false
		}
		local := exchangecalendar.NewYork(at)
		start = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).UTC()
		end = start.In(local.Location()).AddDate(0, 0, 1).UTC()
	default:
		return time.Time{}, time.Time{}, false
	}
	if start.Before(s.Start) {
		start = s.Start
	}
	if end.After(s.End) {
		end = s.End
	}
	return start, end, start.Before(end) && !at.Before(start) && at.Before(end)
}

// entryExpiry keeps an entry proposal inside the current venue window. It does
// not limit the separate ExitBy in a position plan, which can span sessions.
func (s PortfolioSchedule) entryExpiry(at, expires time.Time, venue string) (time.Time, bool) {
	_, end, ok := s.window(at, venue)
	if !ok || !expires.After(at) {
		return time.Time{}, false
	}
	if expires.After(end) {
		expires = end
	}
	return expires, expires.After(at)
}

func nyseEarlyClose(day time.Time) bool { return exchangecalendar.EarlyClose(day) }

// Omitting a spending cap cannot turn it off. Both independently pinned
// schedules must explicitly select the managed loss budget.
func (p StandingPolicy) lossLimitsOnly() bool {
	return p.Schedule.Managed != nil && p.Schedule.Managed.LossLimitsOnly
}

func (p StandingPolicy) validSessionLimit() bool {
	if p.lossLimitsOnly() {
		return p.MaxSessionMicros == 0 && p.Schedule.Managed.valid(p.Schedule)
	}
	return p.MaxSessionMicros > 0 && p.MaxSessionMicros <= p.Schedule.Policy.RemainingRiskMicros
}

func (p StandingPolicy) permits(s PortfolioSchedule, r PortfolioReview, d PortfolioDispatch) bool {
	windowStart, windowEnd, active := s.window(r.Snapshot.At, d.Plan.Market.Venue)
	if !reflect.DeepEqual(p.Schedule, s) || !p.validSessionLimit() ||
		s.Managed != nil && r.Policy.Entry == nil ||
		!active || !winningOpportunity(r.Plan, d.OpportunityID) {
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
		a.CostMicros > 0 && a.CostMicros <= rule.MaxEntryMicros && (a.CostMicros <= p.MaxSessionMicros || p.lossLimitsOnly()) &&
		!proposal.ProposedAt.Before(windowStart) && proposal.ProposedAt.Before(windowEnd) && rule.MaxHolding > 0 && d.Plan.ExitBy.After(r.Snapshot.At) &&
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
	at      time.Time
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
	venue := scheduleVenue(next.Command.Terms.Venue)
	if s.policy.Schedule.Recurrence != nil {
		start, end := portfolioNewYorkDay(s.at)
		if venue == "" || next.At.Before(start) || !next.At.Before(end) {
			return false
		}
	}
	_, _, active := s.policy.Schedule.window(next.At, venue)
	if !active || next.Command.ExpectedVersion != s.version {
		return false
	}
	return next.Command.Terms.AmountMicros == s.cost && s.fits(rows)
}

// Check before binding a position, then check again under the writer lock.
func (s standingStore) fits(rows []portfolio.Record) bool {
	if int64(len(rows)) != s.version || s.cost <= 0 {
		return false
	}
	if s.policy.lossLimitsOnly() {
		return s.policy.validSessionLimit() && s.cost <= s.policy.Schedule.Policy.RemainingRiskMicros
	}
	return s.cost <= s.sessionLeft(rows)
}

// Released reservations still count against gross spending for the session.
func (s standingStore) sessionLeft(rows []portfolio.Record) int64 {
	left := s.policy.MaxSessionMicros
	start, end := s.policy.Schedule.Start, s.policy.Schedule.End
	if s.policy.Schedule.Recurrence != nil {
		if s.at.IsZero() {
			return 0
		}
		start, end = portfolioNewYorkDay(s.at)
	}
	for _, r := range rows {
		if r.Command.Kind != "reserve" || r.At.Before(start) || !r.At.Before(end) {
			continue
		}
		amount := r.Command.Terms.AmountMicros
		if amount <= 0 || amount > left {
			return 0
		}
		left -= amount
	}
	return left
}

func scheduleVenue(venue portfolio.Venue) string {
	switch venue {
	case portfolio.Stocks:
		return "stock"
	case portfolio.Kalshi:
		return "kalshi"
	default:
		return ""
	}
}

// portfolioNewYorkDay deliberately derives the daily cap from retained record
// times, rather than a process counter, so a restart or replay cannot reset it.
func portfolioNewYorkDay(at time.Time) (time.Time, time.Time) {
	local := exchangecalendar.NewYork(at)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	return start.UTC(), start.AddDate(0, 0, 1).UTC()
}
