package tradeproposal

import (
	"testing"
	"time"
)

func fixture(venue, side string) (time.Time, Proposal, Evidence, Quote) {
	at := time.Date(2026, 1, 5, 16, 0, 0, 0, time.UTC)
	market := Market{venue, "SYN", side}
	price, tick := int64(10_000_000), int64(10_000)
	if venue == KalshiSim {
		market.Instrument = "SYN-EVENT-A"
		price, tick = 420_123, 1
	}
	p := Proposal{
		Version: Version, Opportunity: Opportunity{"op-1", "synthetic", "v1", market},
		EvidenceID: "signal-1", ProposedAt: at.Add(-time.Second), ExpiresAt: at.Add(time.Minute),
		MaxEvidenceAge: 2 * time.Minute, MaxQuoteAge: time.Second,
		MinPriceMicros: price - tick, MaxPriceMicros: price + tick, Quantity: Quantity{Units: 3},
		Plan: Plan{ThesisID: "thesis-1", InvalidateAtMicros: price - 5*tick, ExitBy: at.Add(time.Hour)},
	}
	e := Evidence{
		Observation: Observation{p.EvidenceID, at.Add(-3 * time.Second), p.ProposedAt},
		Opportunity: p.Opportunity, SupportsEntry: true,
	}
	q := Quote{
		Observation: Observation{"quote-1", at.Add(-time.Second), at},
		Market:      market, Tradable: true, BidMicros: price - 2*tick, AskMicros: price, AskQuantity: p.Quantity.Units,
	}
	return at, p, e, q
}

func check(t *testing.T, d Decision, status Status, reason string) {
	t.Helper()
	if d.Status != status || d.Reason != reason {
		t.Fatalf("got %s (%s), want %s (%s)", d.Status, d.Reason, status, reason)
	}
}

func TestReplay(t *testing.T) {
	for _, market := range []struct {
		venue, side string
		tick        int64
	}{
		{AlpacaPaper, "buy", 10_000},
		{KalshiSim, "yes", 1},
		{KalshiSim, "no", 1},
	} {
		t.Run(market.side, func(t *testing.T) {
			at, p, e, q := fixture(market.venue, market.side)
			original := Evaluate(at, p, e, q)
			check(t, original, Eligible, "actionable")
			if original.At != at || original.Proposal != p || original.Evidence != e || original.Quote != q {
				t.Fatal("decision lost its pre-trade inputs")
			}

			// Later observations cannot change the retained decision.
			q.Observation = Observation{"quote-2", p.ExpiresAt.Add(-time.Second), p.ExpiresAt.Add(-time.Nanosecond)}
			for _, price := range []int64{p.MinPriceMicros, p.MaxPriceMicros} {
				q.AskMicros = price
				check(t, Evaluate(q.AvailableAt, p, e, q), Eligible, "actionable")
			}
			check(t, Evaluate(p.ExpiresAt, p, e, q), Expired, "entry_expired")
			for _, price := range []int64{p.MinPriceMicros - market.tick, p.MaxPriceMicros + market.tick} {
				q.AskMicros = price
				check(t, Evaluate(q.AvailableAt, p, e, q), Rejected, "price_outside_bounds")
				check(t, Evaluate(p.ExpiresAt.Add(time.Hour), p, e, q), Expired, "entry_expired")
			}
			if replay := Evaluate(original.At, original.Proposal, original.Evidence, original.Quote); replay != original {
				t.Fatalf("replay changed decision: %+v", replay)
			}
		})
	}
}

func TestObservationClocks(t *testing.T) {
	for _, source := range []string{"quote", "evidence"} {
		t.Run(source, func(t *testing.T) {
			at, p, e, q := fixture(AlpacaPaper, "buy")
			o, age := &q.Observation, p.MaxQuoteAge
			if source == "evidence" {
				o, age = &e.Observation, p.MaxEvidenceAge
			}
			o.ObservedAt = at.Add(-age)
			check(t, Evaluate(at, p, e, q), Eligible, "actionable")
			o.ObservedAt = o.ObservedAt.Add(-time.Nanosecond)
			check(t, Evaluate(at, p, e, q), Unavailable, "stale_"+source)
			o.AvailableAt = at.Add(time.Nanosecond)
			check(t, Evaluate(at, p, e, q), Unavailable, "future_"+source)
			o.ObservedAt = o.AvailableAt
			check(t, Evaluate(at, p, e, q), Unavailable, "future_"+source)
			o.AvailableAt = at
			check(t, Evaluate(at, p, e, q), Unavailable, "invalid_"+source)
			*o = Observation{}
			check(t, Evaluate(at, p, e, q), Unavailable, "missing_"+source)
		})
	}
}

func TestInvalidProposal(t *testing.T) {
	at, original, e, q := fixture(AlpacaPaper, "buy")
	check(t, Evaluate(time.Time{}, original, e, q), Unavailable, "missing_decision_time")
	check(t, Evaluate(original.ProposedAt.Add(-time.Nanosecond), original, e, q), Unavailable, "future_proposal")
	for _, tc := range []struct {
		reason string
		change func(*Proposal)
	}{
		{"unsupported_version", func(p *Proposal) { p.Version = "v0" }},
		{"invalid_identity", func(p *Proposal) { p.Opportunity.StrategyVersion = " " }},
		{"unsupported_venue", func(p *Proposal) { p.Opportunity.Market.Venue = "live" }},
		{"unsupported_side", func(p *Proposal) { p.Opportunity.Market.Side = "sell" }},
		{"invalid_entry_window", func(p *Proposal) { p.ExpiresAt = p.ProposedAt }},
		{"invalid_age_limits", func(p *Proposal) { p.MaxQuoteAge = 0 }},
		{"invalid_age_limits", func(p *Proposal) { p.MaxEvidenceAge = -1 }},
		{"invalid_quantity", func(p *Proposal) { p.Quantity = Quantity{} }},
		{"invalid_quantity", func(p *Proposal) { p.Quantity = Quantity{Units: 1_000_001} }},
		{"invalid_price_bounds", func(p *Proposal) { p.MinPriceMicros = p.MaxPriceMicros + 10_000 }},
		{"invalid_price_bounds", func(p *Proposal) { p.MaxPriceMicros++ }},
		{"invalid_exit_plan", func(p *Proposal) { p.Plan = Plan{} }},
		{"invalid_exit_plan", func(p *Proposal) { p.Plan.InvalidateAtMicros = p.MinPriceMicros }},
		{"invalid_exit_plan", func(p *Proposal) { p.Plan.ExitBy = p.ExpiresAt }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			p := original
			tc.change(&p)
			check(t, Evaluate(at, p, e, q), Rejected, tc.reason)
		})
	}
	at, p, e, q := fixture(KalshiSim, "buy")
	check(t, Evaluate(at, p, e, q), Rejected, "unsupported_side")
	at, p, e, q = fixture(KalshiSim, "no")
	p.MaxPriceMicros = 1_000_000
	check(t, Evaluate(at, p, e, q), Rejected, "invalid_price_bounds")
}

func TestEvidenceBinding(t *testing.T) {
	at, p, original, q := fixture(KalshiSim, "no")
	for _, change := range []func(*Evidence){
		func(e *Evidence) { e.ID = "other" },
		func(e *Evidence) { e.Opportunity.ID = "op-2" },
		func(e *Evidence) { e.Opportunity.StrategyID = "other" },
		func(e *Evidence) { e.Opportunity.StrategyVersion = "v2" },
		func(e *Evidence) { e.Opportunity.Market.Side = "yes" },
	} {
		e := original
		change(&e)
		check(t, Evaluate(at, p, e, q), Rejected, "evidence_identity_conflict")
	}
	e := original
	e.AvailableAt = p.ProposedAt.Add(time.Nanosecond)
	check(t, Evaluate(at, p, e, q), Rejected, "evidence_after_proposal")
	original.SupportsEntry = false
	check(t, Evaluate(at, p, original, q), Rejected, "unsupported_entry")
}

func TestCurrentTerms(t *testing.T) {
	at, p, e, original := fixture(KalshiSim, "yes")
	for _, tc := range []struct {
		status Status
		reason string
		change func(*Quote)
	}{
		{Rejected, "quote_identity_conflict", func(q *Quote) { q.Market.Instrument = "SYN-EVENT-B" }},
		{Rejected, "quote_identity_conflict", func(q *Quote) { q.Market.Side = "no" }},
		{Rejected, "quote_identity_conflict", func(q *Quote) { q.Market.Venue = AlpacaPaper }},
		{Unavailable, "market_unavailable", func(q *Quote) { q.Tradable = false }},
		{Unavailable, "invalid_quote", func(q *Quote) { q.BidMicros = 0 }},
		{Unavailable, "invalid_quote", func(q *Quote) { q.BidMicros = q.AskMicros + 1 }},
		{Unavailable, "invalid_quote", func(q *Quote) { q.AskMicros = 1_000_000 }},
		{Unavailable, "insufficient_depth", func(q *Quote) { q.AskQuantity-- }},
		{Rejected, "thesis_invalidated", func(q *Quote) { q.BidMicros = p.Plan.InvalidateAtMicros }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			q := original
			tc.change(&q)
			check(t, Evaluate(at, p, e, q), tc.status, tc.reason)
		})
	}
}

func TestFractionalStockDepth(t *testing.T) {
	at, p, e, q := fixture(AlpacaPaper, "buy")
	q.AskQuantity = 1
	for _, amount := range []Quantity{{Nanos: 125_000_000}, {Nanos: 999_999_999}, {Units: 1}} {
		p.Quantity = amount
		d := Evaluate(at, p, e, q)
		check(t, d, Eligible, "actionable")
		if d.Proposal.Quantity != amount {
			t.Fatal("fraction changed in retained proposal")
		}
	}
	p.Quantity = Quantity{Units: 1, Nanos: 1}
	check(t, Evaluate(at, p, e, q), Unavailable, "insufficient_depth")
	q.AskQuantity = 2
	check(t, Evaluate(at, p, e, q), Eligible, "actionable")
	for _, amount := range []Quantity{{Units: -1, Nanos: 1}, {Units: 1, Nanos: -1}, {Nanos: 1_000_000_000}, {Units: 1_000_000, Nanos: 1}} {
		p.Quantity = amount
		check(t, Evaluate(at, p, e, q), Rejected, "invalid_quantity")
	}
	for _, side := range []string{"yes", "no"} {
		at, p, e, q := fixture(KalshiSim, side)
		p.Quantity = Quantity{Units: 1, Nanos: 1}
		check(t, Evaluate(at, p, e, q), Rejected, "invalid_quantity")
	}
}
