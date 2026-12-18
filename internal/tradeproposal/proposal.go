// Package tradeproposal checks whether a paper entry can still be considered
// for funding. It cannot allocate capital, place orders or establish a fill.
package tradeproposal

import (
	"strings"
	"time"
)

// Version identifies the proposal contract and its decision rules.
const Version = "paper-trade-proposal-v1"

// Market identifies a long entry. Side is "buy" for Alpaca paper stocks or
// the outcome being bought ("yes" or "no") for simulated Kalshi contracts.
type Market struct {
	Venue      string
	Instrument string
	Side       string
}

// Supported paper venues.
const (
	AlpacaPaper = "alpaca_paper"
	KalshiSim   = "kalshi_sim"
)

// Opportunity pins the strategy and market to which the signal applies.
type Opportunity struct {
	ID              string
	StrategyID      string
	StrategyVersion string
	Market          Market
}

// Plan invalidates the thesis at or below a held-side bid and requires
// exit by a fixed deadline even if that threshold is never reached.
type Plan struct {
	ThesisID           string
	InvalidateAtMicros int64
	ExitBy             time.Time
}

// Quantity preserves the stock distributor's nine decimal places. Kalshi
// contracts must have zero Nanos. The two parts never have opposite signs.
type Quantity struct {
	Units int64
	Nanos int64
}

func (q Quantity) valid(venue string) bool {
	if q.Units < 0 || q.Units > 1_000_000 || q.Nanos < 0 || q.Nanos >= 1_000_000_000 {
		return false
	}
	if q.Nanos == 0 {
		return q.Units > 0
	}
	return venue == AlpacaPaper && q.Units < 1_000_000
}

// Proposal requests shares or whole contracts within inclusive price bounds.
// Prices are USD millionths per unit. Entry expires at ExpiresAt.
type Proposal struct {
	// PostOnly is a Kalshi bid at MaxPriceMicros. The displayed ask
	// remains market evidence and cannot be taken by this order.
	PostOnly       bool `json:",omitempty"`
	Version        string
	Opportunity    Opportunity
	EvidenceID     string
	ProposedAt     time.Time
	ExpiresAt      time.Time
	MaxEvidenceAge time.Duration
	MaxQuoteAge    time.Duration
	MinPriceMicros int64
	MaxPriceMicros int64
	Quantity       Quantity
	Plan           Plan
}

// Observation references a retained source and when it became knowable.
type Observation struct {
	ID          string
	ObservedAt  time.Time
	AvailableAt time.Time
}

// Evidence is the strategy's pre-trade assessment of the opportunity.
type Evidence struct {
	Observation
	Opportunity   Opportunity
	SupportsEntry bool
}

// Quote contains the current executable terms for the selected side only.
// The caller supplies normalized prices and displayed whole units at the ask.
type Quote struct {
	Observation
	Market      Market
	Tradable    bool
	BidMicros   int64
	AskMicros   int64
	AskQuantity int64
}

// Status distinguishes a missed window from invalid terms and missing data.
type Status string

const (
	Eligible    Status = "eligible"
	Rejected    Status = "rejected"
	Expired     Status = "expired"
	Unavailable Status = "unavailable"
)

// Decision retains the inputs by value for replay. Eligible grants no authority.
type Decision struct {
	At       time.Time
	Proposal Proposal
	Evidence Evidence
	Quote    Quote
	Status   Status
	Reason   string
}

// Evaluate checks one proposal at an injected instant. It returns the first
// blocking reason, with expiry taking precedence over refreshed market data.
func Evaluate(at time.Time, p Proposal, e Evidence, q Quote) Decision {
	at = at.UTC()
	result := func(status Status, reason string) Decision {
		return Decision{At: at, Proposal: p, Evidence: e, Quote: q, Status: status, Reason: reason}
	}
	o := p.Opportunity
	m := o.Market
	switch {
	case at.IsZero():
		return result(Unavailable, "missing_decision_time")
	case p.Version != Version:
		return result(Rejected, "unsupported_version")
	case !validID(o.ID) || !validID(o.StrategyID) || !validID(o.StrategyVersion) || !validID(m.Instrument) || !validID(p.EvidenceID):
		return result(Rejected, "invalid_identity")
	case m.Venue != AlpacaPaper && m.Venue != KalshiSim:
		return result(Rejected, "unsupported_venue")
	case m.Venue == AlpacaPaper && m.Side != "buy", m.Venue == KalshiSim && m.Side != "yes" && m.Side != "no":
		return result(Rejected, "unsupported_side")
	case p.ProposedAt.IsZero() || p.ExpiresAt.IsZero() || !p.ExpiresAt.UTC().After(p.ProposedAt):
		return result(Rejected, "invalid_entry_window")
	case at.Before(p.ProposedAt):
		return result(Unavailable, "future_proposal")
	case !at.Before(p.ExpiresAt):
		return result(Expired, "entry_expired")
	case p.MaxEvidenceAge <= 0 || p.MaxQuoteAge <= 0:
		return result(Rejected, "invalid_age_limits")
	case !p.Quantity.valid(m.Venue):
		return result(Rejected, "invalid_quantity")
	case !m.validPrice(p.MinPriceMicros) || !m.validPrice(p.MaxPriceMicros) || p.MinPriceMicros > p.MaxPriceMicros:
		return result(Rejected, "invalid_price_bounds")
	case !validID(p.Plan.ThesisID) || !m.validPrice(p.Plan.InvalidateAtMicros) ||
		p.Plan.InvalidateAtMicros >= p.MinPriceMicros || p.Plan.ExitBy.IsZero() || !p.Plan.ExitBy.UTC().After(p.ExpiresAt):
		return result(Rejected, "invalid_exit_plan")
	}

	if reason := e.observationProblem(at, p.MaxEvidenceAge); reason != "" {
		return result(Unavailable, reason+"_evidence")
	}
	switch {
	case e.ID != p.EvidenceID || e.Opportunity != o:
		return result(Rejected, "evidence_identity_conflict")
	case e.AvailableAt.UTC().After(p.ProposedAt):
		return result(Rejected, "evidence_after_proposal")
	case !e.SupportsEntry:
		return result(Rejected, "unsupported_entry")
	}

	if reason := q.observationProblem(at, p.MaxQuoteAge); reason != "" {
		return result(Unavailable, reason+"_quote")
	}
	switch {
	case q.Market != m:
		return result(Rejected, "quote_identity_conflict")
	case !q.Tradable:
		return result(Unavailable, "market_unavailable")
	case !m.validPrice(q.BidMicros) || !m.validPrice(q.AskMicros) || q.BidMicros > q.AskMicros:
		return result(Unavailable, "invalid_quote")
	case q.BidMicros <= p.Plan.InvalidateAtMicros:
		return result(Rejected, "thesis_invalidated")
	case p.PostOnly && (m.Venue != KalshiSim || p.MaxPriceMicros >= q.AskMicros):
		return result(Rejected, "invalid_post_only_bid")
	case !p.PostOnly && (q.AskMicros < p.MinPriceMicros || q.AskMicros > p.MaxPriceMicros):
		return result(Rejected, "price_outside_bounds")
	case q.AskQuantity < p.Quantity.Units || (q.AskQuantity == p.Quantity.Units && p.Quantity.Nanos > 0):
		return result(Unavailable, "insufficient_depth")
	default:
		return result(Eligible, "actionable")
	}
}

func validID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id
}

func (m Market) validPrice(micros int64) bool {
	if m.Venue == KalshiSim {
		return micros > 0 && micros < 1_000_000
	}
	// The stock paper fill method accepts 1 through 100,000,000 cents.
	return micros > 0 && micros <= 1_000_000_000_000 && micros%10_000 == 0
}

func (o Observation) observationProblem(at time.Time, maxAge time.Duration) string {
	switch {
	case !validID(o.ID) || o.ObservedAt.IsZero() || o.AvailableAt.IsZero():
		return "missing"
	case o.AvailableAt.UTC().Before(o.ObservedAt):
		return "invalid"
	case o.AvailableAt.After(at):
		return "future"
	case o.ObservedAt.Before(at.Add(-maxAge)):
		return "stale"
	default:
		return ""
	}
}
