package account

import (
	"errors"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
)

// ForwardBindings returns the first retained declaration for each sleeve.
// A later request cannot silently detach a running sleeve from its clocks. A
// window that concluded aborted_operational releases its sleeve, so the next
// declared window can bind it (#167).
func ForwardBindings(s CappedState) map[string]string {
	out := map[string]string{}
	for _, e := range s.Events {
		if AbortedWindow(e) {
			delete(out, e.Qualification.SleeveID)
		}
		if IsStrategyPlan(e) && e.Incubation != nil {
			for sleeve, id := range e.Incubation.ForwardDeclarations {
				if out[sleeve] == "" {
					out[sleeve] = id
				}
			}
		}
	}
	return out
}

// AbortedWindow reports whether an event concluded a forward window that
// collected no usable evidence, leaving its sleeve free for a new window.
func AbortedWindow(e BookCommand) bool {
	return e.Kind == "qualification" && e.Qualification != nil && e.Qualification.Status == "aborted_operational"
}

// ForwardHoldingOpened derives the oldest continuously open exposure clock from
// owned fills. Adding/reducing a position cannot reset it; only fully flattening
// the sleeve resets it. This is deliberately conservative across assets.
func ForwardHoldingOpened(s CappedState, sleeve string, at time.Time) (time.Time, error) {
	orders := map[string]bool{}
	fills := []BookFill{}
	for _, e := range s.Events {
		if e.At.After(at) {
			return time.Time{}, errors.New("forward clock precedes retained book state")
		}
		if e.Kind == "portfolio_reserve" && e.Order != nil && e.Order.SleeveID == sleeve {
			orders[e.Order.ID] = true
		}
		if e.Kind != "fill" || e.Fill == nil || !orders[e.Fill.OrderID] {
			continue
		}
		f := e.Fill
		if f.At.After(at) {
			return time.Time{}, errors.New("forward fill is in the future")
		}
		fills = append(fills, *f)
	}
	// Sync receipts can discover an earlier execution after a later one. Keep
	// receipt checks above, but derive continuous exposure in economic order.
	// Equal execution clocks retain their original receipt order.
	slices.SortStableFunc(fills, func(a, b BookFill) int { return a.At.Compare(b.At) })
	positions := map[string]*big.Rat{}
	var opened time.Time
	for _, f := range fills {
		q, err := bookRat(f.Quantity)
		if err != nil {
			return time.Time{}, err
		}
		if f.Side == "sell" {
			q.Neg(q)
		}
		if positions[f.Symbol] == nil {
			positions[f.Symbol] = new(big.Rat)
		}
		positions[f.Symbol].Add(positions[f.Symbol], q)
		flat := true
		for _, v := range positions {
			if v.Sign() != 0 {
				flat = false
			}
		}
		if flat {
			opened = time.Time{}
		} else if opened.IsZero() {
			opened = f.At
		}
	}
	return opened, nil
}

// ActiveSleeves lists the sleeves that hold shares in any symbol or have an
// order that can still fill. A sleeve not listed is flat and has nothing open.
func ActiveSleeves(s CappedState) (map[string]bool, error) {
	r, e := replay(s)
	if e != nil {
		return nil, e
	}
	held, out := map[string]*big.Rat{}, map[string]bool{}
	for _, o := range r.orders {
		full, e := bookRat(o.order.Quantity)
		if e != nil {
			return nil, e
		}
		if !o.released && o.filled.Cmp(full) < 0 {
			out[o.order.SleeveID] = true
		}
		key := o.order.SleeveID + "/" + o.order.Symbol
		if held[key] == nil {
			held[key] = new(big.Rat)
		}
		if o.order.Side == "sell" {
			held[key].Sub(held[key], o.filled)
		} else {
			held[key].Add(held[key], o.filled)
		}
	}
	for _, o := range r.orders {
		if held[o.order.SleeveID+"/"+o.order.Symbol].Sign() != 0 {
			out[o.order.SleeveID] = true
		}
	}
	return out, nil
}

// SleeveRecord sums up one sleeve's record in a book: the cycles it took part
// in, its orders, what it holds and its last target and budget. It is a
// readout of the journal, which stays the record itself.
type SleeveRecord struct {
	Attribution *SleeveAttribution           `json:"attribution,omitempty"`
	Cycles      int                          `json:"cycles"`
	FirstCycle  time.Time                    `json:"first_cycle"`
	LastCycle   time.Time                    `json:"last_cycle"`
	Orders      int                          `json:"orders"`
	OpenOrders  int                          `json:"open_orders"`
	Fills       int                          `json:"fills"`
	Holdings    map[string]string            `json:"holdings"`
	Target      *allocation.TargetDecision   `json:"target,omitempty"`
	Allocation  *allocation.SleeveAllocation `json:"allocation,omitempty"`
}

// SleeveRecords returns every sleeve's record in the book.
func SleeveRecords(s CappedState) (map[string]SleeveRecord, error) {
	r, e := replay(s)
	if e != nil {
		return nil, e
	}
	out := map[string]SleeveRecord{}
	get := func(id string) SleeveRecord {
		v, ok := out[id]
		if !ok {
			v.Holdings = map[string]string{}
		}
		return v
	}
	held := map[string]map[string]*big.Rat{}
	for _, e := range s.Events {
		if e.Incubation == nil {
			continue
		}
		for _, sleeve := range e.Incubation.Rebalance.Sleeves {
			v := get(sleeve.ID)
			v.Cycles++
			if v.FirstCycle.IsZero() {
				v.FirstCycle = e.At
			}
			v.LastCycle = e.At
			out[sleeve.ID] = v
		}
	}
	for _, e := range s.Events {
		if e.Fill == nil {
			continue
		}
		if o := r.orders[e.Fill.OrderID]; o != nil {
			v := get(o.order.SleeveID)
			v.Fills++
			out[o.order.SleeveID] = v
		}
	}
	for _, o := range r.orders {
		full, e := bookRat(o.order.Quantity)
		if e != nil {
			return nil, e
		}
		v := get(o.order.SleeveID)
		v.Orders++
		if !o.released && o.filled.Cmp(full) < 0 {
			v.OpenOrders++
		}
		out[o.order.SleeveID] = v
		if held[o.order.SleeveID] == nil {
			held[o.order.SleeveID] = map[string]*big.Rat{}
		}
		q := held[o.order.SleeveID][o.order.Symbol]
		if q == nil {
			q = new(big.Rat)
			held[o.order.SleeveID][o.order.Symbol] = q
		}
		if o.order.Side == "sell" {
			q.Sub(q, o.filled)
		} else {
			q.Add(q, o.filled)
		}
	}
	for id, symbols := range held {
		v := out[id]
		for symbol, q := range symbols {
			if q.Sign() != 0 {
				v.Holdings[symbol] = q.FloatString(9)
			}
		}
		out[id] = v
	}
	for id, t := range r.targets {
		v := get(id)
		copy := t
		v.Target = &copy
		out[id] = v
	}
	if r.distribution != nil {
		for _, a := range r.distribution.Sleeves {
			v := get(a.SleeveID)
			copy := a
			v.Allocation = &copy
			out[a.SleeveID] = v
		}
	}
	attachAttribution(s, r, out)
	return out, nil
}
