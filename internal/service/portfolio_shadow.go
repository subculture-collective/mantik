package service

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// ShadowTrigger describes the wakeup only. It never identifies an opportunity.
type ShadowTrigger string

const (
	ShadowEvent   ShadowTrigger = "event"
	ShadowTimer   ShadowTrigger = "timer"
	maxShadowRows               = 256
)

// ShadowDelivery timestamps the first time this consumer could see a signal.
type ShadowDelivery struct {
	Signal     ShadowSignal
	ReceivedAt time.Time
}

// ShadowCost is a retained pretrade estimate for this source at this quote.
// Its fee bound covers any size up to the full proposal.
type ShadowCost struct {
	tradeproposal.Observation
	SourceID, QuoteID, Basis   string
	NetEdgeBPS, FeeBoundMicros int64
}

// ShadowReview supplies new evidence and current limits at one injected clock.
type ShadowReview struct {
	Trigger    ShadowTrigger
	At         time.Time
	Policy     portfolio.Policy
	Owners     map[string]portfolio.Attribution
	Deliveries []ShadowDelivery
	Quotes     []tradeproposal.Quote
	Costs      []ShadowCost
}

// ShadowTiming keeps the original clocks even when a delayed entry has expired.
type ShadowTiming struct {
	SourceAt, ReceivedAt, EvaluatedAt, ExpiresAt time.Time
	Cost                                         tradeproposal.Observation
}

// ShadowReadback records one comparison. Timing is keyed by opportunity ID.
type ShadowReadback struct {
	Trigger        ShadowTrigger
	SnapshotSHA256 string
	Timing         map[string]ShadowTiming
	Plan           portfolio.Plan
}

// ShadowCycle is a bounded, single-consumer observation window. Its zero
// value is disabled. Only evidence is retained, never an allocation.
type ShadowCycle struct {
	binding PortfolioBinding
	at      time.Time
	sources map[string]ShadowDelivery
	quotes  map[string]tradeproposal.Quote
	costs   map[string]ShadowCost
}

// NewShadowCycle opts into manual reviews for one binding. It starts no worker.
func NewShadowCycle(binding PortfolioBinding) *ShadowCycle {
	return &ShadowCycle{binding: binding, sources: make(map[string]ShadowDelivery),
		quotes: make(map[string]tradeproposal.Quote), costs: make(map[string]ShadowCost)}
}

func (s *ShadowCycle) ingest(r ShadowReview) error {
	for _, d := range r.Deliveries {
		p := d.Signal.proposal
		if d.ReceivedAt.After(r.At) || p.ProposedAt.After(r.At) {
			continue
		}
		id := p.Opportunity.ID
		d.ReceivedAt = d.ReceivedAt.UTC()
		if id == "" || d.ReceivedAt.Before(p.ProposedAt) {
			return errors.New("invalid shadow source or receipt")
		}
		if prev, ok := s.sources[id]; ok {
			if prev.Signal != d.Signal {
				return errors.New("conflicting shadow source")
			}
			if !d.ReceivedAt.Before(prev.ReceivedAt) {
				continue
			}
		}
		s.sources[id] = d
	}
	for _, q := range r.Quotes {
		if q.AvailableAt.After(r.At) || q.ObservedAt.After(r.At) {
			continue
		}
		if err := retainShadow(s.quotes, &q.Observation, &q); err != nil {
			return err
		}
	}
	for _, c := range r.Costs {
		if c.AvailableAt.After(r.At) || c.ObservedAt.After(r.At) {
			continue
		}
		if err := retainShadow(s.costs, &c.Observation, &c); err != nil {
			return err
		}
	}
	if len(s.sources) > maxShadowRows || len(s.quotes) > maxShadowRows || len(s.costs) > maxShadowRows {
		return errors.New("shadow evidence window full")
	}
	return nil
}

func retainShadow[T comparable](rows map[string]T, o *tradeproposal.Observation, row *T) error {
	o.ObservedAt, o.AvailableAt = o.ObservedAt.UTC(), o.AvailableAt.UTC()
	if o.ID == "" || strings.TrimSpace(o.ID) != o.ID || o.ObservedAt.IsZero() || o.AvailableAt.Before(o.ObservedAt) {
		return errors.New("invalid shadow observation")
	}
	if old, ok := rows[o.ID]; ok && old != *row {
		return errors.New("conflicting shadow observation")
	}
	rows[o.ID] = *row
	return nil
}

// A delayed older observation cannot supersede a newer market. Use immutable
// IDs to break exact clock ties independently of delivery and map order.
func newerShadow(a, b tradeproposal.Observation) bool {
	if !a.ObservedAt.Equal(b.ObservedAt) {
		return a.ObservedAt.After(b.ObservedAt)
	}
	if !a.AvailableAt.Equal(b.AvailableAt) {
		return a.AvailableAt.After(b.AvailableAt)
	}
	return a.ID > b.ID
}

func (s *ShadowCycle) candidates(at time.Time) ([]portfolio.Candidate, map[string]ShadowTiming) {
	quotes := make(map[tradeproposal.Market]tradeproposal.Quote)
	for _, q := range s.quotes {
		if newerShadow(q.Observation, quotes[q.Market].Observation) {
			quotes[q.Market] = q
		}
	}
	costs := make(map[string]ShadowCost)
	for _, c := range s.costs {
		p := s.sources[c.SourceID].Signal.proposal
		q := quotes[p.Opportunity.Market]
		if q.ID == "" || c.QuoteID != q.ID || c.ObservedAt.Before(q.AvailableAt) || c.ObservedAt.Before(p.ProposedAt) {
			continue
		}
		if newerShadow(c.Observation, costs[c.SourceID].Observation) {
			costs[c.SourceID] = c
		}
	}
	timing := make(map[string]ShadowTiming)
	batch := make([]portfolio.Candidate, 0, len(s.sources))
	for id, d := range s.sources {
		p, cost := d.Signal.proposal, costs[id]
		o := p.Opportunity
		timing[id] = ShadowTiming{SourceAt: p.ProposedAt, ReceivedAt: d.ReceivedAt, EvaluatedAt: at, ExpiresAt: p.ExpiresAt, Cost: cost.Observation}
		batch = append(batch, portfolio.Candidate{
			Proposal: p, Quote: quotes[o.Market],
			Evidence: tradeproposal.Evidence{Opportunity: o, SupportsEntry: !d.Signal.postOnly, Observation: tradeproposal.Observation{
				ID: p.EvidenceID, ObservedAt: p.ProposedAt, AvailableAt: p.ProposedAt}},
			Comparison: portfolio.Comparison{Opportunity: o, EvidenceID: p.EvidenceID, Basis: cost.Basis, NetEdgeBPS: cost.NetEdgeBPS},
			FeeQuoteID: cost.QuoteID, FeeBoundMicros: cost.FeeBoundMicros,
		})
	}
	return batch, timing
}

// Review rechecks all sources against the latest visible terms and a fresh
// read of both books. Failed reviews publish no plan and advance no state.
func (s *ShadowCycle) Review(ctx context.Context, store PortfolioReader, r ShadowReview) (ShadowReadback, error) {
	r.At = r.At.UTC()
	if s == nil || s.sources == nil || (r.Trigger != ShadowEvent && r.Trigger != ShadowTimer) ||
		r.At.IsZero() || r.At.Before(s.at) || r.Policy.ID != s.binding.PolicyVersion || r.Policy.Budget != s.binding.Budget ||
		len(r.Deliveries) > maxShadowRows || len(r.Quotes) > maxShadowRows || len(r.Costs) > maxShadowRows {
		return ShadowReadback{}, errors.New("disabled or invalid shadow review")
	}
	next := ShadowCycle{binding: s.binding, at: r.At, sources: maps.Clone(s.sources), quotes: maps.Clone(s.quotes), costs: maps.Clone(s.costs)}
	if err := next.ingest(r); err != nil {
		return ShadowReadback{}, err
	}
	read, err := ReadPortfolioSnapshot(ctx, store, s.binding, r.At)
	if err != nil {
		return ShadowReadback{}, err
	}
	batch, timing := next.candidates(r.At)
	books := []portfolio.Statement{read.Stocks.Statement, read.Kalshi.Statement}
	plan, err := portfolio.AllocatePaper(r.At, r.Policy, books, r.Owners, batch)
	if err != nil {
		return ShadowReadback{}, err
	}
	for i, d := range plan.Decisions {
		id := d.Check.Proposal.Opportunity.ID
		switch {
		case d.Check.Reason == "unsupported_entry" && next.sources[id].Signal.postOnly:
			plan.Decisions[i].Reasons = []string{"post_only_requires_maker_model"}
		case len(d.Reasons) == 1 && d.Reasons[0] == "incomparable_evidence" && timing[id].Cost.ID == "":
			plan.Decisions[i].Reasons = []string{"missing_quote_cost"}
		}
	}
	*s = next
	return ShadowReadback{Trigger: r.Trigger, SnapshotSHA256: read.SHA256, Plan: plan, Timing: timing}, nil
}
