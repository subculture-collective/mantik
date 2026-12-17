package main

import (
	"math/big"
	"regexp"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

type mark struct {
	At    time.Time
	Price string
}
type economics struct {
	PurchasesUSD, ProceedsUSD, FeesUSD, NetUSD, NetReturn string
	MatchedExcess, MatchedNetReturn, MatchedSPYReturn     *string
}

var pricePattern = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,9})?$`)

func decimal(s string) *big.Rat  { v, _ := new(big.Rat).SetString(s); return v }
func ratio(n, d *big.Rat) string { return new(big.Rat).Quo(n, d).FloatString(12) }

func outWithPairs(out report, cat socialwatch.Catalog, captures map[string]*socialwatch.CaptureRecord, books map[string][]account.BookFill, marks []mark) (report, error) {
	prices := map[time.Time]*big.Rat{}
	for _, m := range marks {
		if m.At.IsZero() || prices[m.At.UTC()] != nil || !pricePattern.MatchString(m.Price) || decimal(m.Price).Sign() <= 0 {
			return out, invalid
		}
		prices[m.At.UTC()] = decimal(m.Price)
	}
	c := &out.Copy
	c.OrderStates = map[string]int{}
	c.RejectionReasons = map[string]int{}
	accepted, decided := map[string]bool{}, map[string]bool{}
	for _, a := range cat.FollowAcceptances {
		accepted[a.ProposalID] = true
	}
	for _, p := range cat.FollowProposals {
		if captures[p.CaptureID] != nil && !accepted[p.ID] {
			c.Skipped++
		}
	}
	placed := map[string]bool{}
	for _, p := range cat.FollowPlacements {
		placed[p.AdmissionID] = true
	}
	for _, a := range cat.FollowAdmissions {
		decided[a.AcceptanceID] = true
		if r := captures[a.CaptureID]; r != nil {
			if !a.WithinBounds {
				c.Rejected++
				for _, reason := range a.Reasons {
					c.RejectionReasons[reason]++
				}
				continue
			}
			c.Admissions++
			if !placed[a.ID] {
				c.MissingPlacement++
			}
			c.AdmissionMS = append(c.AdmissionMS, a.RecordedAt.Sub(r.Source.OccurredAt).Milliseconds())
		}
	}
	for _, a := range cat.FollowAcceptances {
		if captures[a.CaptureID] != nil && !decided[a.ID] {
			c.MissingAdmission++
		}
	}
	purchases, proceeds := new(big.Rat), new(big.Rat)
	basis, fees, net := new(big.Rat), new(big.Rat), new(big.Rat)
	matched, matchedNet, spy := new(big.Rat), new(big.Rat), new(big.Rat)
	for _, p := range cat.FollowPlacements {
		r := captures[p.CaptureID]
		if r == nil {
			continue
		}
		c.Placements++
		if p.Side != "buy" || p.Symbol != r.Source.Activity.Symbol || p.PlacedAt.Before(r.RetainedAt) {
			c.Mismatches++
			continue
		}
		c.OrderStates["entry:"+p.VenueStatus]++
		for _, x := range cat.FollowExits {
			if x.PlacementID == p.ID {
				c.ExitOrders++
				c.OrderStates["exit:"+x.VenueStatus]++
				if x.Attempt > 1 {
					c.ExitRetries++
				}
			}
		}
		if _, ok := books[p.BookID]; !ok {
			c.MissingBook++
			continue
		}
		t := pair(p, cat.FollowExits, books[p.BookID])
		if !t.invalid {
			c.EntriesFilled += t.buys
			c.ExitFills += t.sales
			if t.buys > 1 || t.quantity.Sign() > 0 && t.quantity.Cmp(decimal(p.Quantity)) < 0 {
				c.PartialEntries++
			}
			if t.sales > 1 || t.sold.Sign() > 0 && t.sold.Cmp(&t.quantity) < 0 {
				c.PartialExits++
			}
			if t.sold.Sign() > 0 && t.sold.Cmp(&t.quantity) < 0 {
				c.Mismatches++
				c.MissingExit++
				continue
			}
		}
		switch {
		case t.invalid:
			c.Mismatches++
			continue
		case t.quantity.Sign() == 0:
			c.MissingEntry++
			continue
		case t.sold.Sign() == 0:
			c.MissingExit++
			continue
		case t.quantity.Cmp(&t.sold) != 0 || t.lastBuy.After(t.firstSell):
			c.Mismatches++
			continue
		}
		c.ClosedPairs++
		c.EntryMS = append(c.EntryMS, t.start.Sub(r.Source.OccurredAt).Milliseconds())
		purchases.Add(purchases, &t.purchases)
		proceeds.Add(proceeds, &t.proceeds)
		basis.Add(basis, &t.cost)
		fees.Add(fees, &t.fees)
		net.Add(net, &t.net)
		a, b := prices[t.start.UTC()], prices[t.end.UTC()]
		if a != nil && b != nil {
			c.MatchedPairs++
			matched.Add(matched, &t.cost)
			matchedNet.Add(matchedNet, &t.net)
			change := new(big.Rat).Sub(b, a)
			change.Quo(change, a)
			spy.Add(spy, change.Mul(change, &t.cost))
		}
	}
	c.MissingSPY = c.ClosedPairs - c.MatchedPairs
	if c.ClosedPairs > 0 {
		c.Economics = &economics{PurchasesUSD: purchases.FloatString(18), ProceedsUSD: proceeds.FloatString(18), FeesUSD: fees.FloatString(18), NetUSD: net.FloatString(18), NetReturn: ratio(net, basis)}
		if c.MatchedPairs > 0 {
			own, base := ratio(matchedNet, matched), ratio(spy, matched)
			excess := ratio(new(big.Rat).Sub(matchedNet, spy), matched)
			c.Economics.MatchedExcess = &excess
			c.Economics.MatchedNetReturn = &own
			c.Economics.MatchedSPYReturn = &base
		}
	}
	return out, nil
}

type trade struct {
	buys, sales                                          int
	purchases, proceeds, quantity, sold, cost, fees, net big.Rat
	start, lastBuy, firstSell, end                       time.Time
	invalid                                              bool
}

// Journal replay already binds placement to intent, admission and capture.
// Only fills of those orders in the same replayed book can contribute cash.
func pair(p socialwatch.FollowPlacement, exits []socialwatch.FollowExit, fills []account.BookFill) trade {
	var t trade
	orders := map[string]socialwatch.FollowExit{}
	for _, x := range exits {
		if x.PlacementID != p.ID {
			continue
		}
		if x.PlacementSHA256 != p.SHA256 || x.BookID != p.BookID || x.Symbol != p.Symbol || x.ClientOrderID == p.ClientOrderID || orders[x.ClientOrderID].ID != "" {
			t.invalid = true
			return t
		}
		orders[x.ClientOrderID] = x
	}
	seen := map[string]bool{}
	for _, f := range fills {
		x, exit := orders[f.OrderID]
		if !exit && f.OrderID != p.ClientOrderID {
			continue
		}
		if seen[f.ID] || f.Symbol != p.Symbol || exit && (f.Side != "sell" || f.VenueOrderID != x.VenueOrderID || f.At.Before(x.PlacedAt)) || !exit && (f.Side != "buy" || f.VenueOrderID != p.VenueOrderID || f.At.Before(p.PlacedAt)) {
			t.invalid = true
			return t
		}
		seen[f.ID] = true
		q, fee := decimal(f.Quantity), decimal(f.Fee)
		gross := new(big.Rat).Mul(q, decimal(f.Price))
		t.fees.Add(&t.fees, fee)
		if exit {
			t.sales++
			t.proceeds.Add(&t.proceeds, gross)
			t.sold.Add(&t.sold, q)
			t.net.Add(&t.net, gross)
			if t.firstSell.IsZero() || f.At.Before(t.firstSell) {
				t.firstSell = f.At
			}
			if f.At.After(t.end) {
				t.end = f.At
			}
		} else {
			t.buys++
			t.purchases.Add(&t.purchases, gross)
			t.quantity.Add(&t.quantity, q)
			t.cost.Add(&t.cost, gross)
			t.cost.Add(&t.cost, fee)
			t.net.Sub(&t.net, gross)
			if t.start.IsZero() || f.At.Before(t.start) {
				t.start = f.At
			}
			if f.At.After(t.lastBuy) {
				t.lastBuy = f.At
			}
		}
		t.net.Sub(&t.net, fee)
	}
	if t.quantity.Cmp(decimal(p.Quantity)) > 0 {
		t.invalid = true
	}
	return t
}
