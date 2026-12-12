package account

import (
	"errors"
	"math/big"
	"slices"
	"time"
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
