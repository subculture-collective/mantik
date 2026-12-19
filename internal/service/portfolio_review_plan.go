package service

import (
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Rebuild solely from the retained pretrade cut. Unknown ownership blocks
// the whole comparison since any candidate might share that exposure.
func (r PortfolioReview) allocate() (portfolio.Plan, error) {
	s := r.Snapshot
	books := []portfolio.Statement{s.Stocks.Statement, s.Kalshi.Statement}
	var batch []portfolio.Candidate
	var blocked []portfolio.Allocation
	for _, in := range r.Inputs {
		p := in.Signal.Proposal
		o := p.Opportunity
		evidence := tp.Evidence{Observation: tp.Observation{ID: p.EvidenceID, ObservedAt: p.ProposedAt, AvailableAt: p.ProposedAt}, Opportunity: o, SupportsEntry: true}
		c := portfolio.Candidate{Proposal: p, Quote: in.Quote, Evidence: evidence}
		if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
			c.StockRiskMicros = in.stockRisk()
		}
		problem := in.Problem
		cost := in.Estimate
		switch {
		case problem != "":
		case r.Problem != "":
			problem = r.Problem
		case cost == nil:
			problem = "missing_quote_cost"
		case cost.FeeBoundMicros == nil:
			problem = "missing_fee_bound"
		case in.Signal.Kalshi != nil && *cost.FeeBoundMicros != in.Signal.Kalshi.Intents[0].FeeBoundMicros:
			problem = "invalid_fee_bound"
		default:
			c.Comparison = portfolio.Comparison{Opportunity: o, EvidenceID: cost.EvidenceID, Basis: cost.Basis, NetEdgeBPS: cost.NetEdgeBPS}
			c.FeeQuoteID, c.FeeBoundMicros = cost.QuoteID, *cost.FeeBoundMicros
		}
		if problem != "" {
			blocked = append(blocked, portfolio.Allocation{Check: tp.Evaluate(s.At, p, evidence, in.Quote), Status: "deferred", Reasons: []string{problem}})
			continue
		}
		batch = append(batch, c)
	}
	if r.Problem != "" {
		return portfolio.Plan{PolicyID: r.Policy.ID, Snapshot: *s.Capital, Decisions: blocked, IdleMicros: s.Capital.UncommittedMicros, RemainingRiskMicros: r.Policy.RemainingRiskMicros}, nil
	}
	plan, err := portfolio.AllocatePaper(s.At, r.Policy, books, r.Owners, batch)
	if err != nil {
		return portfolio.Plan{}, err
	}
	plan.Decisions = append(plan.Decisions, blocked...)
	return plan, nil
}
