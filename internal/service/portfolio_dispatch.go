package service

import (
	"context"
	"errors"
	"reflect"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

var errPortfolioDispatch = errors.New("portfolio dispatch is disabled, stale, or inconsistent")

// PortfolioDispatch is the private, explicit instruction for one reviewed
// opportunity. The approval is deliberately separate from its terms so an
// operator can prepare, inspect, and then authorize the exact current winner.
// authorize is installed only by the runtime after reading its private gate.
type PortfolioDispatch struct {
	ReviewID, OpportunityID, ApprovalSHA256 string
	Sleeve                                  string
	Terms                                   ShadowTerms
	Plan                                    pr.Plan
	Session                                 alpaca.Session `json:",omitempty"`

	authorize func() error
}

func (d PortfolioDispatch) valid() bool {
	return paperaccount.ID.MatchString(d.ReviewID) && d.OpportunityID != "" && d.Sleeve != "" &&
		d.Terms.ExpiresAt.After(time.Time{}) && d.Plan.Version != "" && d.Plan.Market.Instrument != ""
}

func dispatchInput(r PortfolioReview, d PortfolioDispatch) (PortfolioInput, error) {
	if !d.valid() || r.ID != d.ReviewID || r.Problem != "" {
		return PortfolioInput{}, errPortfolioDispatch
	}
	for _, in := range r.Inputs {
		if in.Signal.Proposal.Opportunity.ID != d.OpportunityID {
			continue
		}
		p := in.Signal.Proposal
		if in.Problem != "" || p.ExpiresAt != d.Terms.ExpiresAt || p.MaxEvidenceAge != d.Terms.MaxEvidenceAge ||
			p.MaxQuoteAge != d.Terms.MaxQuoteAge || p.MinPriceMicros != d.Terms.MinPriceMicros || p.Plan != d.Terms.Plan ||
			!dispatchPlanMatches(p, d.Plan) {
			return PortfolioInput{}, errPortfolioDispatch
		}
		return in, nil
	}
	return PortfolioInput{}, errPortfolioDispatch
}

func dispatchAllocation(p portfolio.Plan, id string) (portfolio.Allocation, error) {
	for _, a := range p.Decisions {
		if a.Check.Proposal.Opportunity.ID == id && (a.Status == "allocated" || a.Status == "reduced") && (a.Quantity.Units > 0 || a.Quantity.Nanos > 0) {
			return a, nil
		}
	}
	return portfolio.Allocation{}, errPortfolioDispatch
}

func dispatchPlanMatches(p tp.Proposal, plan pr.Plan) bool {
	market := pr.Market{Instrument: p.Opportunity.Market.Instrument}
	switch p.Opportunity.Market.Venue {
	case tp.AlpacaPaper:
		market.Venue, market.Side = "stock", "long"
	case tp.KalshiSim:
		market.Venue, market.Side = "kalshi", p.Opportunity.Market.Side
	}
	return market == plan.Market && plan.ThesisID == p.Plan.ThesisID && plan.StopMicros == p.Plan.InvalidateAtMicros &&
		plan.ExitBy.Equal(p.Plan.ExitBy) && plan.Version != ""
}

// sameDispatchAllocation intentionally compares the funded commitment rather
// than observation clocks. A new quote may only proceed if it preserves the
// selected winner's executable terms and exact funded size.
func sameDispatchAllocation(a, b portfolio.Allocation) bool {
	return a.RiskMicros == b.RiskMicros && a.StockRiskMicros == b.StockRiskMicros && a.Status == b.Status && a.Quantity == b.Quantity && a.CostMicros == b.CostMicros &&
		a.FeeBoundMicros == b.FeeBoundMicros && a.FeeQuoteID == b.FeeQuoteID &&
		a.Check.Proposal.Opportunity == b.Check.Proposal.Opportunity &&
		a.Check.Proposal.Quantity == b.Check.Proposal.Quantity &&
		a.Check.Proposal.MinPriceMicros == b.Check.Proposal.MinPriceMicros &&
		a.Check.Proposal.MaxPriceMicros == b.Check.Proposal.MaxPriceMicros &&
		a.Comparison == b.Comparison
}

func dispatchTerms(p tp.Proposal) ShadowTerms {
	return ShadowTerms{ExpiresAt: p.ExpiresAt, MaxEvidenceAge: p.MaxEvidenceAge, MaxQuoteAge: p.MaxQuoteAge,
		MinPriceMicros: p.MinPriceMicros, Plan: p.Plan}
}

func dispatchStockReview(ctx context.Context, store PortfolioRuntimeStore, r PortfolioReview, d PortfolioDispatch) (StockReview, error) {
	in, err := dispatchInput(r, d)
	if err != nil {
		return StockReview{}, err
	}
	result := StockReview{OpportunityID: d.OpportunityID, Sleeve: d.Sleeve, Session: d.Session, Plan: d.Plan}
	if in.Screen != nil {
		if !in.screenValid(r.Snapshot.At) || d.Session != in.Screen.Session {
			return StockReview{}, errPortfolioDispatch
		}
		result.screen = &in
		if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
			result.stress = map[string]int64{}
			for _, row := range r.Inputs {
				result.stress[row.Signal.Proposal.Opportunity.ID] = row.stockRisk()
			}
		}
	} else {
		if in.Signal.Stock == nil {
			return StockReview{}, errPortfolioDispatch
		}
		src, err := store.PaperDecisionSources(ctx, in.Signal.Stock.ID, evaluateOwnedPaperDecision)
		if err != nil {
			return StockReview{}, err
		}
		signal, err := ShadowStock(src.Decision, src.Basis.Strategy, dispatchTerms(in.Signal.Proposal))
		if err != nil || signal.proposal != in.Signal.Proposal {
			return StockReview{}, errPortfolioDispatch
		}
		result.Strategy = src.Basis.Strategy
	}
	shadow := ShadowReview{Trigger: r.Trigger, At: r.Snapshot.At, Policy: r.Policy, Owners: r.Owners}
	for _, row := range r.Inputs {
		if row.Problem != "" || row.Estimate == nil || row.Estimate.FeeBoundMicros == nil {
			continue
		}
		s := ShadowSignal{proposal: row.Signal.Proposal, postOnly: row.Signal.Proposal.PostOnly}
		shadow.Deliveries = append(shadow.Deliveries, ShadowDelivery{Signal: s, ReceivedAt: row.Signal.ReceivedAt})
		shadow.Quotes = append(shadow.Quotes, row.Quote)
		shadow.Costs = append(shadow.Costs, ShadowCost{Observation: row.Estimate.Observation, SourceID: row.Estimate.SourceID, QuoteID: row.Estimate.QuoteID,
			Basis: row.Estimate.Basis, NetEdgeBPS: row.Estimate.NetEdgeBPS, FeeBoundMicros: *row.Estimate.FeeBoundMicros})
	}
	result.ShadowReview = shadow
	return result, nil
}

// checkDispatchStockCurrent rejects a newer winning quote before either the
// reservation or the checked broker POST. It stays outside the pinned approval
// hash so a wall-clock change cannot turn one reviewed entry into another.
func checkDispatchStockCurrent(ctx context.Context, store PortfolioRuntimeStore, r PortfolioReview, d PortfolioDispatch, at time.Time) error {
	in, err := dispatchInput(r, d)
	if err == nil && in.Screen != nil && d.authorize != nil && in.screenValid(at) {
		return nil
	}
	if err != nil || in.Signal.Stock == nil || in.Estimate == nil || in.Estimate.FeeBoundMicros == nil {
		return errPortfolioDispatch
	}
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		return err
	}
	fresh := PortfolioInput{Signal: in.Signal}
	fresh.stockQuote(ctx, feed, at.UTC())
	if fresh.Problem != "" || fresh.Quote != in.Quote || fresh.Quote.ID != in.Estimate.QuoteID || in.Estimate.AvailableAt.After(at) {
		return errPortfolioDispatch
	}
	return nil
}

func dispatchKalshiReview(r PortfolioReview, d PortfolioDispatch, recipes map[string]kalshi.Recipe) (KalshiEntryReview, error) {
	in, err := dispatchInput(r, d)
	if err != nil || in.Signal.Kalshi == nil || in.Kalshi == nil || in.Estimate == nil || in.Estimate.FeeBoundMicros == nil {
		return KalshiEntryReview{}, errPortfolioDispatch
	}
	recipe := recipes[in.Signal.Proposal.Opportunity.StrategyVersion]
	if recipe == nil {
		return KalshiEntryReview{}, errPortfolioDispatch
	}
	cost := ShadowCost{Observation: in.Estimate.Observation, SourceID: in.Estimate.SourceID, QuoteID: in.Estimate.QuoteID,
		Basis: in.Estimate.Basis, NetEdgeBPS: in.Estimate.NetEdgeBPS, FeeBoundMicros: *in.Estimate.FeeBoundMicros}
	others := make([]portfolio.Candidate, 0, len(r.Inputs)-1)
	for _, other := range r.Inputs {
		if other.Signal.Proposal.Opportunity.ID == d.OpportunityID || other.Problem != "" || other.Estimate == nil || other.Estimate.FeeBoundMicros == nil {
			continue
		}
		p, e := other.Signal.Proposal, other.Estimate
		var stress int64
		if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
			stress = other.stockRisk()
		}
		others = append(others, portfolio.Candidate{Proposal: p, Quote: other.Quote, StockRiskMicros: stress,
			Evidence:   tp.Evidence{Observation: tp.Observation{ID: p.EvidenceID, ObservedAt: p.ProposedAt, AvailableAt: p.ProposedAt}, Opportunity: p.Opportunity, SupportsEntry: true},
			Comparison: portfolio.Comparison{Opportunity: p.Opportunity, EvidenceID: e.EvidenceID, Basis: e.Basis, NetEdgeBPS: e.NetEdgeBPS}, FeeQuoteID: e.QuoteID, FeeBoundMicros: *e.FeeBoundMicros})
	}
	return KalshiEntryReview{Recipe: recipe, Decision: *in.Signal.Kalshi, Terms: dispatchTerms(in.Signal.Proposal), Cost: cost,
		Plan: d.Plan, Policy: r.Policy, Owners: r.Owners, Others: others}, nil
}

// preparePortfolioDispatch returns the approval hash for the exact winner at
// the current clock. It writes nothing and contacts no external venue.
func preparePortfolioDispatch(ctx context.Context, store PortfolioRuntimeStore, review PortfolioReview, instruction PortfolioDispatch, recipes map[string]kalshi.Recipe, trader *alpaca.PaperTrader, now func() time.Time) (string, error) {
	if store == nil || now == nil || !instruction.valid() || review.ID != instruction.ReviewID || !winningOpportunity(review.Plan, instruction.OpportunityID) {
		return "", errPortfolioDispatch
	}
	recorded, err := ReadPortfolioReview(ctx, store, review.Snapshot.Binding, instruction.ReviewID)
	if err != nil || !reflect.DeepEqual(recorded, review) {
		return "", errPortfolioDispatch
	}
	in, err := dispatchInput(review, instruction)
	if err != nil {
		return "", err
	}
	switch {
	case in.Signal.Stock != nil || in.Screen != nil:
		if trader == nil || instruction.Session.InputID == "" || instruction.Plan.Market.Venue != "stock" {
			return "", errPortfolioDispatch
		}
		s := StockSupervisor{Store: store, Binding: review.Snapshot.Binding, Trader: trader, Now: now,
			Current: func(context.Context) (StockReview, error) {
				return dispatchStockReview(ctx, store, review, instruction)
			}}
		e, err := s.Prepare(ctx)
		if err != nil {
			return "", err
		}
		if !sameDispatchAllocation(e.Funding, mustAllocation(review.Plan, instruction.OpportunityID)) {
			return "", errPortfolioDispatch
		}
		return e.SHA256, nil
	case in.Signal.Kalshi != nil:
		if instruction.Plan.Market.Venue != "kalshi" || instruction.Sleeve != review.Snapshot.Binding.KalshiSleeveID {
			return "", errPortfolioDispatch
		}
		r, err := dispatchKalshiReview(review, instruction, recipes)
		if err != nil {
			return "", err
		}
		f, err := PrepareKalshiEntry(ctx, store, review.Snapshot.Binding, r, review.Snapshot.At)
		if err != nil || !sameDispatchAllocation(f.Allocation, mustAllocation(review.Plan, instruction.OpportunityID)) {
			return "", errPortfolioDispatch
		}
		return f.ApprovalSHA256()
	default:
		return "", errPortfolioDispatch
	}
}

func mustAllocation(p portfolio.Plan, id string) portfolio.Allocation {
	a, _ := dispatchAllocation(p, id)
	return a
}

// dispatchPortfolio is an explicit, one-opportunity bridge. It requires a
// caller-installed authority gate and rechecks it at the stock POST boundary.
func dispatchPortfolio(ctx context.Context, store PortfolioRuntimeStore, review PortfolioReview, instruction PortfolioDispatch, recipes map[string]kalshi.Recipe, trader *alpaca.PaperTrader, now func() time.Time) error {
	if instruction.authorize == nil || instruction.ApprovalSHA256 == "" {
		return errPortfolioDispatch
	}
	hash, err := preparePortfolioDispatch(ctx, store, review, instruction, recipes, trader, now)
	if err != nil || hash != instruction.ApprovalSHA256 {
		return errPortfolioDispatch
	}
	in, err := dispatchInput(review, instruction)
	if err != nil {
		return err
	}
	switch {
	case in.Signal.Stock != nil || in.Screen != nil:
		s := StockSupervisor{Enabled: true, Store: store, Binding: review.Snapshot.Binding, Trader: trader, Now: now,
			Current: func(context.Context) (StockReview, error) {
				return dispatchStockReview(ctx, store, review, instruction)
			},
			Authorize: func(_ context.Context, got string) error {
				if got != instruction.ApprovalSHA256 {
					return errPortfolioDispatch
				}
				if err := checkDispatchStockCurrent(ctx, store, review, instruction, now()); err != nil {
					return err
				}
				return instruction.authorize()
			}}
		if review.Policy.Entry != nil && review.Policy.Entry.StockRisk {
			limited, ok := store.(standingStore)
			if !ok || in.Screen == nil {
				return errPortfolioDispatch
			}
			schedule := limited.policy.Schedule
			if schedule.Managed == nil || !schedule.Managed.StockRisk || !schedule.Managed.valid(schedule) || schedule.Binding != s.Binding ||
				!limited.policy.permits(schedule, review, instruction) || !schedule.Screen.approves(*in.Screen) || in.Screen.OrderCeilingMicros != schedule.Screen.StockLimitMicros {
				return errPortfolioDispatch
			}
			o := in.Signal.Proposal.Opportunity
			stock := review.Policy.Groups[schedule.Sizing.StockGroup]
			strategy := min(stock, review.Policy.Strategies[o.StrategyID])
			position := review.Policy.Instruments[portfolio.Instrument{Venue: portfolio.Stocks, Symbol: o.Market.Instrument}].LimitMicros
			s.managed = &account.ManagedOrderTerms{PortfolioID: s.Binding.Budget.ID, PolicyVersion: s.Binding.PolicyVersion,
				StockLimitMicros: stock, StrategyLimitMicros: strategy,
				PositionLimitMicros: min(strategy, position)}
		}
		_, err = s.Route(ctx)
		return err
	case in.Signal.Kalshi != nil:
		if err := instruction.authorize(); err != nil {
			return err
		}
		r, err := dispatchKalshiReview(review, instruction, recipes)
		if err != nil {
			return err
		}
		r.authorize = instruction.authorize
		_, err = RouteKalshiEntry(ctx, store, review.Snapshot.Binding, r, review.Snapshot.At, instruction.ApprovalSHA256, now)
		return err
	default:
		return errPortfolioDispatch
	}
}
