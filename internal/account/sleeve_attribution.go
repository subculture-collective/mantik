package account

import (
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
)

// TrialOrder links a reservation to its own rebalance and broker activities.
type TrialOrder struct {
	Order  BookOrder                  `json:"order"`
	Status string                     `json:"status"`
	Filled string                     `json:"filled"`
	Target *allocation.TargetDecision `json:"target,omitempty"`
	Fills  []BookFill                 `json:"fills"`
}

// SleeveAttribution covers the sleeve lifetime, including orders after promotion.
type SleeveAttribution struct {
	Orders     []TrialOrder      `json:"orders"`
	Fees       string            `json:"fees"`
	Realized   string            `json:"realized_usd,omitempty"`
	Unrealized string            `json:"unrealized_usd,omitempty"`
	MarkedAt   time.Time         `json:"marked_at,omitzero"`
	Marks      map[string]string `json:"marks,omitempty"`
	Gap        string            `json:"gap,omitempty"`
}

// attachAttribution runs only after replay has validated reservations and fills.
func attachAttribution(s CappedState, r *bookReplay, records map[string]SleeveRecord) {
	fills := map[string][]BookFill{}
	bySleeve := map[string][]BookFill{}
	var mark BookCommand
	for _, e := range s.Events {
		if e.Kind == "fill" {
			id := r.orders[e.Fill.OrderID].order.SleeveID
			bySleeve[id] = append(bySleeve[id], *e.Fill)
			fills[e.Fill.OrderID] = append(fills[e.Fill.OrderID], *e.Fill)
		}
		if e.Kind == "rebalance" || e.Kind == "risk_observe" {
			mark = e
		}
	}
	var request *allocation.RebalanceRequest
	for _, e := range s.Events {
		if e.Kind == "rebalance" {
			request = e.Rebalance
		}
		if e.Kind != "portfolio_reserve" && e.Kind != "reserve" {
			continue
		}
		o := r.orders[e.Order.ID]
		v := records[o.order.SleeveID]
		if v.Attribution == nil {
			v.Attribution = &SleeveAttribution{}
		}
		row := TrialOrder{Order: o.order, Filled: exactBookDecimal(o.filled), Fills: fills[o.order.ID], Status: "open"}
		full, _ := bookRat(o.order.Quantity)
		if o.filled.Cmp(full) == 0 {
			row.Status = "filled"
		} else if o.released {
			row.Status = "closed"
		}
		if request != nil && request.ID == o.order.AllocationID {
			for _, t := range request.Targets {
				if t.SleeveID == o.order.SleeveID {
					row.Target = &t.Decision
					break
				}
			}
		}
		v.Attribution.Orders = append(v.Attribution.Orders, row)
		records[o.order.SleeveID] = v
	}
	for id, v := range records {
		if v.Attribution != nil {
			v.Attribution.value(mark, bySleeve[id])
		}
	}
}

// Use average cost including entry fees. Never use the order limit as a mark.
func (a *SleeveAttribution) value(mark BookCommand, fills []BookFill) {
	slices.SortStableFunc(fills, func(x, y BookFill) int { return x.At.Compare(y.At) })
	fees, realized, unrealized := new(big.Rat), new(big.Rat), new(big.Rat)
	type position struct{ qty, cost big.Rat }
	positions := map[string]*position{}
	for _, f := range fills {
		q, _ := bookRat(f.Quantity)
		price, _ := bookRat(f.Price)
		fee, _ := bookRat(f.Fee)
		fees.Add(fees, fee)
		gross := new(big.Rat).Mul(q, price)
		p := positions[f.Symbol]
		if p == nil {
			p = &position{}
			positions[f.Symbol] = p
		}
		if f.Side == "buy" {
			p.qty.Add(&p.qty, q)
			p.cost.Add(&p.cost, gross.Add(gross, fee))
			continue
		}
		if p.qty.Cmp(q) < 0 {
			a.Gap = "short_position_or_missing_basis"
			continue
		}
		basis := new(big.Rat).Mul(&p.cost, q)
		basis.Quo(basis, &p.qty)
		realized.Add(realized, gross.Sub(gross, fee).Sub(gross, basis))
		p.qty.Sub(&p.qty, q)
		p.cost.Sub(&p.cost, basis)
	}
	a.Fees = exactBookDecimal(fees)
	if len(fills) == 0 {
		a.Gap = "no_fills"
		return
	}
	if a.Gap != "" {
		return
	}
	a.Realized = realized.FloatString(9)
	marks := map[string]string{}
	for symbol, p := range positions {
		if p.qty.Sign() == 0 {
			continue
		}
		price, err := bookRat(mark.Marks[symbol])
		if err != nil || price.Sign() <= 0 || mark.At.Before(fills[len(fills)-1].At) {
			a.Gap = "missing_or_pre_fill_mark"
			return
		}
		marks[symbol] = mark.Marks[symbol]
		unrealized.Add(unrealized, price.Mul(price, &p.qty).Sub(price, &p.cost))
	}
	if len(marks) > 0 {
		a.MarkedAt = mark.At
		a.Marks = marks
	}
	a.Unrealized = unrealized.FloatString(9)
}
