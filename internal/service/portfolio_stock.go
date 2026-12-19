package service

import (
	"errors"
	"math"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
)

var errStockCapital = errors.New("unsupported or inexact stock capital")

// Only used on decimals already validated by the native capped-book replay.
func stockDecimal(v string) *big.Rat {
	n, _ := new(big.Rat).SetString(v)
	return n
}

func stockMicros(v *big.Rat) (int64, bool) {
	m := new(big.Rat).Mul(v, big.NewRat(1_000_000, 1))
	return m.Num().Int64(), m.Sign() >= 0 && m.IsInt() && m.Num().IsInt64()
}

// Only round amounts derived from fills. Authorized limits, original
// reservations and fees must remain exactly representable.
func stockMicrosFloor(v *big.Rat) (int64, bool) {
	return roundedStockMicros(v, false)
}

func stockMicrosCeil(v *big.Rat) (int64, bool) {
	return roundedStockMicros(v, true)
}

func roundedStockMicros(v *big.Rat, up bool) (int64, bool) {
	m := new(big.Rat).Mul(v, big.NewRat(1_000_000, 1))
	n := new(big.Int).Quo(m.Num(), m.Denom())
	if up && !m.IsInt() {
		n.Add(n, big.NewInt(1))
	}
	return n.Int64(), v.Sign() >= 0 && n.IsInt64()
}

type stockClaim struct {
	order                    account.BookOrder
	filled, paid, cost, open big.Rat
}

// Apply fills in economic order, including entry fees in open cost. On a
// sale, release the same fraction of each entry's cost (average basis).
func stockClaims(events []account.BookCommand) ([]*stockClaim, int64, error) {
	return replayClaims(events, nil)
}

func replayClaims(events []account.BookCommand, record func(account.BookFill, *big.Rat) error) ([]*stockClaim, int64, error) {
	var claims []*stockClaim
	byID := map[string]*stockClaim{}
	var fills []account.BookFill
	for _, c := range events {
		switch c.Kind {
		case "reserve", "portfolio_reserve":
			claim := &stockClaim{order: *c.Order}
			claims = append(claims, claim)
			byID[c.Order.ID] = claim
		case "fill":
			fills = append(fills, *c.Fill)
		}
	}
	slices.SortStableFunc(fills, func(a, b account.BookFill) int { return a.At.Compare(b.At) })
	positions := map[string]*big.Rat{}
	var fees big.Rat
	for _, f := range fills {
		claim := byID[f.OrderID]
		q, fee := stockDecimal(f.Quantity), stockDecimal(f.Fee)
		gross := new(big.Rat).Mul(q, stockDecimal(f.Price))
		if _, ok := stockMicrosCeil(gross); !ok {
			return nil, 0, errStockCapital
		}
		if _, ok := stockMicros(fee); !ok {
			return nil, 0, errStockCapital
		}
		claim.filled.Add(&claim.filled, q)
		claim.paid.Add(&claim.paid, fee)
		fees.Add(&fees, fee)
		pos := positions[f.Symbol]
		if pos == nil {
			pos = new(big.Rat)
			positions[f.Symbol] = pos
		}
		if f.Side == "buy" {
			gross.Add(gross, fee)
			claim.cost.Add(&claim.cost, gross)
			claim.open.Add(&claim.open, q)
			pos.Add(pos, q)
			continue
		}
		if pos.Cmp(q) < 0 {
			return nil, 0, errStockCapital
		}
		var released big.Rat
		left := new(big.Rat).Quo(new(big.Rat).Sub(pos, q), pos)
		for _, c := range claims {
			if c.order.Symbol == f.Symbol && c.cost.Sign() > 0 {
				if record != nil {
					released.Add(&released, &c.cost)
				}
				c.cost.Mul(&c.cost, left)
				// Release the selling plan's risk only. Average-cost
				// accounting still releases book capital pro rata.
				if c.order.AllocationID == claim.order.AllocationID && c.order.StrategyID == claim.order.StrategyID && c.order.SleeveID == claim.order.SleeveID {
					c.open.Sub(&c.open, q)
				}
				if record != nil {
					released.Sub(&released, &c.cost)
				}
			}
		}
		if record != nil {
			gross.Sub(gross, fee)
			if err := record(f, gross.Sub(gross, &released)); err != nil {
				return nil, 0, err
			}
		}
		pos.Sub(pos, q)
	}
	paid, ok := stockMicros(&fees)
	if !ok {
		return nil, 0, errStockCapital
	}
	return claims, paid, nil
}

func (c *stockClaim) commitment(pending bool) (portfolio.Commitment, error) {
	o := c.order
	q, limit, fee := stockDecimal(o.Quantity), stockDecimal(o.Limit), stockDecimal(o.Fee)
	original := new(big.Rat).Set(fee)
	if o.Side == "buy" {
		original.Add(original, new(big.Rat).Mul(q, limit))
	}
	var remainder big.Rat
	if pending {
		remainder.Sub(fee, &c.paid)
		if o.Side == "buy" {
			q.Sub(q, &c.filled)
			remainder.Add(&remainder, q.Mul(q, limit))
		}
	}
	total, ok := stockMicros(original)
	// Round the outstanding claim once, assigning any shared microdollar
	// to pending cash. Rounding both sides up could exceed the original
	// reservation on a partial fill at the limit.
	held, supported := stockMicrosCeil(&remainder)
	used, valid := stockMicrosCeil(new(big.Rat).Add(&remainder, &c.cost))
	if !ok || !supported || !valid || used > total || held > used || c.cost.Sign() < 0 {
		return portfolio.Commitment{}, errStockCapital
	}
	return portfolio.Commitment{ID: "stock-" + o.ID, OriginalMicros: total, PendingMicros: held, DeployedMicros: used - held, ReleasedMicros: total - used}, nil
}

func checkPortfolioStockRole(s account.CappedState) error {
	if s.Config.FundingMode != account.BalanceFunded {
		return errStockCapital
	}
	for _, c := range s.Events {
		if account.IsStrategyPlan(c) || c.Qualification != nil || c.ModelFill != nil {
			return errors.New("experimental stock book")
		}
		if c.Kind == "rebalance" && c.Rebalance != nil {
			for _, sleeve := range c.Rebalance.Sleeves {
				if sleeve.Stage == "forward_only" || sleeve.Stage == "probe" {
					return errors.New("experimental stock sleeve")
				}
			}
		}
	}
	return nil
}

func stockCapital(s account.CappedState, at time.Time, maxAge time.Duration) (portfolio.Statement, int64, error) {
	if err := checkPortfolioStockRole(s); err != nil {
		return portfolio.Statement{}, 0, err
	}
	marks, err := account.PortfolioMarksWithin(s, at, maxAge)
	if errors.Is(err, account.ErrPortfolioMarkUnavailable) {
		return portfolio.Statement{}, 0, account.ErrPortfolioMarkUnavailable
	}
	if err != nil {
		return portfolio.Statement{}, 0, errors.New("stock replay or current marks unavailable")
	}
	snap, balance, settledCash, err := account.SnapshotCappedExact(s, marks, at)
	if err != nil {
		return portfolio.Statement{}, 0, errors.New("stock snapshot unavailable")
	}
	claims, fees, err := stockClaims(s.Events)
	if err != nil {
		return portfolio.Statement{}, 0, err
	}
	total, ok := stockMicrosFloor(balance)
	settled, valid := stockMicrosFloor(settledCash)
	if _, exact := stockMicros(stockDecimal(s.Config.OpeningCash)); !exact || !ok || !valid || settledCash.Cmp(balance) > 0 {
		return portfolio.Statement{}, 0, errStockCapital
	}
	cash := &portfolio.Balance{SettledMicros: settled, AvailableMicros: settled, UnsettledMicros: total - settled, NetCapitalMicros: total}
	st := portfolio.Statement{Venue: portfolio.Stocks, AccountID: s.Config.BrokerAccountID, Currency: "USD", AsOf: at, Balance: cash, Commitments: []portfolio.Commitment{}}
	pending := map[string]bool{}
	for _, o := range snap.Pending {
		pending[o.ID] = true
	}
	for _, c := range claims {
		row, err := c.commitment(pending[c.order.ID])
		if err != nil || row.PendingMicros > cash.AvailableMicros || row.DeployedMicros > math.MaxInt64-cash.NetCapitalMicros {
			return portfolio.Statement{}, 0, errStockCapital
		}
		if row.OriginalMicros == 0 { // fee-free sale
			continue
		}
		st.Commitments = append(st.Commitments, row)
		cash.AvailableMicros -= row.PendingMicros
		cash.NetCapitalMicros += row.DeployedMicros
	}
	if snap.Halted || snap.Risk.Kill || snap.Risk.Paused || snap.Risk.ReduceOnly {
		cash.LockedMicros, cash.AvailableMicros = cash.AvailableMicros, 0
	}
	return st, fees, nil
}
