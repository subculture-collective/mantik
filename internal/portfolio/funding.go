package portfolio

import (
	"math/big"

	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// FundedUnits checks a retained allocation against its original decision.
// The caller owns the policy and source records. Units are billionths of a
// share or whole contracts, matching the position journal.
func (a Allocation) FundedUnits(d tradeproposal.Decision) (int64, bool) {
	o, q := d.Proposal.Opportunity, a.Quantity
	if a.Check != d || d.Status != tradeproposal.Eligible || d != tradeproposal.Evaluate(d.At, d.Proposal, d.Evidence, d.Quote) ||
		a.Comparison.Opportunity != o || a.Comparison.EvidenceID != d.Evidence.ID ||
		!named(a.Comparison.Basis) || a.Comparison.NetEdgeBPS <= 0 || a.FeeQuoteID != d.Quote.ID ||
		a.FeeBoundMicros < 0 || a.CostMicros <= a.FeeBoundMicros ||
		a.StockRiskMicros < 0 || a.RiskMicros < 0 ||
		q.Units < 0 || q.Units > d.Proposal.Quantity.Units || q.Nanos < 0 || q.Nanos >= nanos {
		return 0, false
	}
	if a.StockRiskMicros != 0 || a.RiskMicros != 0 {
		if o.Market.Venue == tradeproposal.AlpacaPaper {
			risk, ok := StockLossMicros(a.StockRiskMicros, q, a.FeeBoundMicros)
			if !ok || risk != a.RiskMicros {
				return 0, false
			}
		} else if a.StockRiskMicros != 0 || a.RiskMicros != a.CostMicros {
			return 0, false
		}
	}
	// Reprice the exact funded slice using the allocator's own fee, lot,
	// minimum order and rounding rules. This does not re-rank the proposals.
	check := Allocation{Check: d, FeeBoundMicros: a.FeeBoundMicros}
	units := quantityNanos(q)
	depth := big.NewInt(units)
	step := int64(1)
	if o.Market.Venue != tradeproposal.AlpacaPaper {
		step = nanos
		units = q.Units
	}
	check.size([]*limit{{name: "funded", left: a.CostMicros}}, depth, step)
	return units, check.Status == a.Status && check.Quantity == q && check.CostMicros == a.CostMicros
}
