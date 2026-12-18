package service

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// automaticDispatch derives instructions only for the first funded winner.
// An earlier journal entry is still useful for replay, but cannot by itself
// authorize a purchase after its source or estimate has disappeared.
func automaticDispatch(ctx context.Context, store PortfolioRuntimeStore, review PortfolioReview, in PortfolioInbox, policy StandingPolicy) (PortfolioDispatch, error) {
	for _, a := range review.Plan.Decisions {
		if a.Status != "allocated" && a.Status != "reduced" {
			continue
		}
		for _, row := range review.Inputs {
			if row.Signal.Proposal.Opportunity.ID != a.Check.Proposal.Opportunity.ID {
				continue
			}
			if row.Problem != "" || row.Signal.Proposal != a.Check.Proposal || row.Estimate == nil ||
				!in.includesEstimate(*row.Estimate) || !in.includes(row.Signal) {
				return PortfolioDispatch{}, errPortfolioDispatch
			}
			return winnerInstruction(ctx, store, row, a, policy, review.Snapshot.At)
		}
		return PortfolioDispatch{}, errPortfolioDispatch
	}
	return PortfolioDispatch{}, nil
}

func winnerInstruction(ctx context.Context, store PortfolioRuntimeStore, row PortfolioInput, a portfolio.Allocation, policy StandingPolicy, at time.Time) (PortfolioDispatch, error) {
	p := row.Signal.Proposal
	o := p.Opportunity
	rule, ok := policy.Strategies[o.StrategyID]
	if !ok || rule.StrategyVersion != o.StrategyVersion || rule.MaxHolding <= 0 || rule.PlanVersion == "" || rule.Sleeve == "" {
		return PortfolioDispatch{}, errPortfolioDispatch
	}
	plan := pr.Plan{Version: rule.PlanVersion, ThesisID: p.Plan.ThesisID, StopMicros: p.Plan.InvalidateAtMicros, ExitBy: p.Plan.ExitBy,
		MaxHolding: rule.MaxHolding, MaxQuoteAge: p.MaxQuoteAge, MaxSignalAge: p.MaxEvidenceAge}
	d := PortfolioDispatch{OpportunityID: o.ID, Sleeve: rule.Sleeve, Terms: dispatchTerms(p)}
	switch {
	case row.Screen != nil:
		if !row.screenValid(at) || policy.Schedule.Screen == nil || !policy.Schedule.Screen.approves(*row.Screen) {
			return PortfolioDispatch{}, errPortfolioDispatch
		}
		plan.Market = pr.Market{Venue: "stock", Instrument: o.Market.Instrument, Side: "long"}
		plan.TargetMicros = row.Screen.target()
		plan.MaxHolding = min(plan.MaxHolding, row.Screen.Model.MaxHolding, plan.ExitBy.Sub(p.ProposedAt))
		d.Session = row.Screen.Session
	case row.Signal.Stock != nil:
		c := *row.Signal.Stock
		src, err := store.PaperDecisionSources(ctx, c.ID, evaluateOwnedPaperDecision)
		if err != nil || src.Decision.SHA256 != p.EvidenceID || src.Decision.Command != c {
			return PortfolioDispatch{}, errPortfolioDispatch
		}
		safety := src.Basis.Strategy.Command.Definition.Safety
		plan.Market = pr.Market{Venue: "stock", Instrument: o.Market.Instrument, Side: "long"}
		plan.TargetMicros = safety.TargetCents * 10_000
		plan.MaxHolding = min(plan.MaxHolding, time.Duration(safety.MaxHoldingSeconds)*time.Second)
		d.Session, err = portfolioSession(ctx, store, c.RegistrationID, at)
		if err != nil || p.ExpiresAt.After(d.Session.CloseAt) {
			return PortfolioDispatch{}, errPortfolioDispatch
		}
	case row.Signal.Kalshi != nil:
		plan.Market = pr.Market{Venue: "kalshi", Instrument: o.Market.Instrument, Side: o.Market.Side}
	default:
		return PortfolioDispatch{}, errPortfolioDispatch
	}
	units, ok := a.FundedUnits(a.Check)
	if !ok {
		return PortfolioDispatch{}, errPortfolioDispatch
	}
	// A weakened thesis can request one cumulative half reduction. The
	// position reviewer clips this to inventory and accounts for pending exits.
	plan.TrimQuantity = units / 2
	d.Plan = plan
	return d, nil
}

// Match the calendar capture selected by current coverage. Never synthesize
// a session from a weekday or assume an ordinary close on an early-close day.
func portfolioSession(ctx context.Context, store PortfolioRuntimeStore, registration string, at time.Time) (alpaca.Session, error) {
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		return alpaca.Session{}, err
	}
	report, err := inspectFeedCoverage(feed, registration, at)
	cal := report.Evidence.Session
	if err != nil || !report.OperationalEvidenceSatisfied || !report.Evidence.Quote.RegularSessionEligible || cal.Status != "open" || cal.CaptureID == "" {
		return alpaca.Session{}, errPortfolioDispatch
	}
	var selected alpaca.Session
	for _, rec := range feed.Records {
		if rec.RegistrationID != registration {
			continue
		}
		var raw alpaca.Recording
		if json.Unmarshal(rec.Recording, &raw) != nil {
			return alpaca.Session{}, storage.ErrEvidenceInvalid
		}
		if raw.CaptureID != cal.CaptureID || !raw.ReceivedAt.Equal(cal.ReceivedAt) {
			continue
		}
		result, err := alpaca.Normalize(raw)
		if err != nil {
			return alpaca.Session{}, err
		}
		for _, s := range result.Sessions {
			if s.Date == cal.Date && s.OpenAt.Equal(cal.OpenAt) && s.CloseAt.Equal(cal.CloseAt) {
				if selected.InputID != "" && selected != s {
					return alpaca.Session{}, errPortfolioDispatch
				}
				selected = s
			}
		}
	}
	if selected.InputID == "" {
		return alpaca.Session{}, errPortfolioDispatch
	}
	return selected, nil
}

func (w *PortfolioRuntime) inputs(ctx context.Context, store PortfolioRuntimeStore, at time.Time) (PortfolioInbox, error) {
	var out PortfolioInbox
	if d := w.schedule.Discovery; d != nil {
		var err error
		out, err = discoverPortfolio(ctx, store, w.schedule, *d, at)
		if err != nil {
			return PortfolioInbox{}, err
		}
	}
	if w.screen != nil {
		out.Screen = w.screen.inputs(at, w.schedule)
	}
	if w.schedule.Discovery != nil || w.screen != nil {
		return out, nil
	}
	if w.inbox != nil {
		return w.inbox()
	}
	return PortfolioInbox{}, nil
}

func (w *PortfolioRuntime) limits(ctx context.Context) (portfolio.Policy, error) {
	return w.size(ctx, w.schedule)
}
func (w *PortfolioRuntime) size(ctx context.Context, s PortfolioSchedule) (portfolio.Policy, error) {
	if s.Sizing == nil {
		return s.Policy, nil
	}
	// The broker timestamps live reads with wall time. Historical portfolio
	// replay uses the exact reduced policy retained by ReviewPortfolio.
	account, err := w.capacity(ctx, s)
	if err != nil {
		return portfolio.Policy{}, err
	}
	return SizedPortfolioPolicy(s.Policy, account, time.Now().UTC(), *s.Sizing)
}

func (w *PortfolioRuntime) capacity(ctx context.Context, s PortfolioSchedule) (alpaca.PaperAccountStatus, error) {
	started := time.Now()
	account, err := w.trader.PortfolioCapacity(ctx)
	if err != nil || account.AccountID != s.Binding.BrokerAccountID || time.Since(started) > s.Binding.Budget.MaxAge {
		return alpaca.PaperAccountStatus{}, errRuntime
	}
	return account, nil
}

func (in PortfolioInbox) includes(s PortfolioSignal) bool {
	if slices.ContainsFunc(in.Screen, func(i PortfolioInput) bool { return reflect.DeepEqual(i.Signal, s) }) {
		return true
	}
	if s.Stock != nil {
		return slices.ContainsFunc(in.Stocks, func(row PortfolioStockSignal) bool { return row.DecisionID == s.Stock.ID })
	}
	return s.Kalshi != nil && slices.ContainsFunc(in.Kalshi, func(k PortfolioKalshiSignal) bool {
		return k.RecipeID == s.Proposal.Opportunity.StrategyVersion && reflect.DeepEqual(k.Decision, *s.Kalshi)
	})
}

func (in PortfolioInbox) includesEstimate(c PortfolioEstimate) bool {
	return slices.ContainsFunc(in.Screen, func(i PortfolioInput) bool { return reflect.DeepEqual(i.Estimate, &c) }) || slices.ContainsFunc(in.Estimates, func(e PortfolioEstimate) bool { return reflect.DeepEqual(e, c) })
}
