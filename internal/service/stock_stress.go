package service

import (
	"math"
	"math/big"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Use only completed bars from the model's own point-in-time cut. Stress
// the stop with at least one average true range, the worst downside gap
// in that window, or 1%, whichever is larger. This is a sizing assumption,
// not a guarantee about the price of a protective sale.
func stockStressBPS(bars []modelBar) int64 {
	if len(bars) < 2 {
		return 0
	}
	n := min(len(bars)-1, 20)
	var sum, gap int64
	for i := len(bars) - n; i < len(bars); i++ {
		b, prev := bars[i], bars[i-1].close
		if prev <= 0 {
			return 0
		}
		width := max(b.high, prev) - min(b.low, prev)
		if width >= prev || prev > math.MaxInt64/10001 {
			return 10000
		}
		sum += (width*10000 + prev - 1) / prev
		gap = max(gap, (max(0, prev-b.open)*10000+prev-1)/prev)
	}
	return max(100, gap, (sum+int64(n)-1)/int64(n))
}

// The price risk includes a stressed exit, two spreads for slippage and
// an exit fee. The allocator separately charges the whole entry fee bound.
func (i PortfolioInput) stockRisk() int64 {
	if i.Screen == nil || i.Screen.OrderCeilingMicros <= 0 {
		return 0
	}
	m, q := i.Screen.Model, i.Quote
	ask, stop := q.AskMicros, i.Signal.Proposal.Plan.InvalidateAtMicros
	if m.StressBPS < 100 || m.StressBPS > 10000 || stop < 1 || stop >= ask || q.BidMicros <= stop || q.BidMicros > ask || ask > math.MaxInt64/100000 {
		return 0
	}
	spread := max(ask-q.BidMicros, (m.Config.SpreadBPS*ask+9999)/10000)
	return min(ask, ask-stop+2*spread+((m.StressBPS+m.Config.FeeBPS)*ask+9999)/10000)
}

// An unmatched or legacy position never gets a discount. Pending claims
// carry the original loss. Release risk with actual fills and cancellations,
// retaining the entire fee allowance until the exposure disappears.
func retainedStockRisk(b pr.Binding, c *stockClaim, pending bool) int64 {
	if b.StockRiskMicros <= 0 || b.StockNanos <= 0 {
		return 0
	}
	nanos := b.StockNanos
	if c != nil {
		if c.order.ID != b.EntryID() || c.order.Side != "buy" || c.order.AllocationID != b.Allocation || c.order.StrategyID != b.Decision.Proposal.Opportunity.StrategyID || c.order.Symbol != b.Plan.Market.Instrument {
			return 0
		}
		var q big.Rat
		q.Set(&c.open)
		if pending {
			q.Add(&q, new(big.Rat).Sub(stockDecimal(c.order.Quantity), &c.filled))
		}
		q.Mul(&q, big.NewRat(pr.StockUnitsPerShare, 1))
		var whole, rem big.Int
		whole.QuoRem(q.Num(), q.Denom(), &rem)
		if rem.Sign() > 0 {
			whole.Add(&whole, big.NewInt(1))
		}
		if !whole.IsInt64() || whole.Sign() <= 0 || whole.Int64() > nanos {
			return 0
		}
		nanos = whole.Int64()
	}
	loss, ok := portfolio.StockLossMicros(b.StockRiskMicros, tp.Quantity{Units: nanos / pr.StockUnitsPerShare, Nanos: nanos % pr.StockUnitsPerShare}, b.StockFeeMicros)
	if !ok {
		return 0
	}
	return loss
}
