package positionreview

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Binding is finalized before reservation. EntryID commits the future order to
// the complete decision, allocation and plan, including all optional terms.
type Binding struct {
	// StockNanos fixes the funded quantity without changing the proposal.
	// Older journals omit it and use the full requested quantity.
	StockNanos int64 `json:",omitempty"`
	// Per-share stressed loss and the entry fee bound, pinned before reservation.
	StockRiskMicros int64 `json:",omitempty"`
	StockFeeMicros  int64 `json:",omitempty"`

	Book, Sleeve, Allocation string
	Decision                 tradeproposal.Decision
	Plan                     Plan
	// KalshiContracts pins the funded size without rewriting the requested
	// quantity. Legacy entries omit it and use the full request.
	KalshiContracts int64 `json:",omitempty"`
}

// EntryID returns the client ID for this exact paper entry.
func (b Binding) EntryID() string {
	raw, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("entry-%x", sha256.Sum256(raw))[:38]
}

// ID allows only one history per opportunity, including after closure.
func (b Binding) ID() string { return b.Decision.Proposal.Opportunity.ID }

func identifier(s string) bool { return s != "" && s == strings.TrimSpace(s) }

func (b Binding) capacity() int64 {
	q := b.Decision.Proposal.Quantity
	if b.Plan.Market.Venue == "stock" {
		if b.StockNanos != 0 {
			return b.StockNanos
		}
		return q.Units*StockUnitsPerShare + q.Nanos
	}
	if b.KalshiContracts != 0 {
		return b.KalshiContracts
	}
	return q.Units
}

func (b Binding) valid() bool {
	d, p := b.Decision, b.Plan
	a := d.Proposal
	m := a.Opportunity.Market
	if b.StockFeeMicros < 0 || b.StockRiskMicros == 0 && b.StockFeeMicros != 0 ||
		b.StockRiskMicros != 0 && (b.StockNanos <= 0 || b.StockRiskMicros < 1 || b.StockRiskMicros > d.Quote.AskMicros || b.StockRiskMicros < d.Quote.AskMicros-p.StopMicros) {
		return false
	}
	if b.StockNanos != 0 && (m.Venue != tradeproposal.AlpacaPaper || b.StockNanos < 1 ||
		b.StockNanos > a.Quantity.Units*StockUnitsPerShare+a.Quantity.Nanos) {
		return false
	}
	market := Market{"kalshi", m.Instrument, m.Side}
	if m.Venue == tradeproposal.AlpacaPaper {
		market = Market{"stock", m.Instrument, "long"}
	}
	if b.KalshiContracts != 0 && (m.Venue != tradeproposal.KalshiSim || b.KalshiContracts < 1 || b.KalshiContracts > a.Quantity.Units) {
		return false
	}
	return d.Status == tradeproposal.Eligible && d == tradeproposal.Evaluate(d.At, a, d.Evidence, d.Quote) &&
		identifier(b.Book) && identifier(b.Sleeve) && identifier(b.Allocation) && b.EntryID() != "" &&
		identifier(p.Version) && p.Market == market && p.ThesisID == a.Plan.ThesisID &&
		p.StopMicros == a.Plan.InvalidateAtMicros && p.ExitBy.Equal(a.Plan.ExitBy) &&
		p.MaxHolding >= 0 && p.MaxSignalAge > 0 && p.MaxQuoteAge > 0 && p.MaxQuoteAge <= a.MaxQuoteAge &&
		p.TrimQuantity >= 0 && p.TrimQuantity <= b.capacity() &&
		(p.TargetMicros == 0 || p.validBid(p.TargetMicros) && p.TargetMicros > p.StopMicros) &&
		(p.AllocationBidMicros == 0 || p.validBid(p.AllocationBidMicros) && p.AllocationBidMicros > p.StopMicros &&
			(p.TargetMicros == 0 || p.AllocationBidMicros < p.TargetMicros))
}

// Effect comes from the replayed owner book. A terminal record releases only
// that order's unfilled balance. Source binds the original fill evidence.
type Effect struct {
	ID, OrderID, Source string
	At, AvailableAt     time.Time
	Quantity            int64
	Terminal            bool
	BelowFloor          bool `json:",omitempty"`
	Settlement          bool `json:",omitempty"`
}

// Tick is an injected review clock and optional new observations. An empty
// tick after binding requires new book evidence or a due timer.
type Tick struct {
	At     time.Time
	Bid    Quote
	Signal Signal
}

// Reduction is a durable safety request, never a fill or submission receipt.
type Reduction struct {
	ID                    string
	At                    time.Time
	Quantity, LimitMicros int64
}

// Record stores the complete transition. PendingExit includes requests that
// may have been delivered before a crash.
type Record struct {
	Deferred   bool
	Tick       Tick
	Effects    []Effect
	Position   Position
	Result     Result
	NextReview time.Time
	Request    Reduction
}

// DeferReduction keeps the trigger but reserves no units if independent
// safety cannot accept a request. Fresh evidence can retry it.
func (r Record) DeferReduction() Record {
	r.Position.PendingExit -= r.Request.Quantity
	r.Deferred = true
	r.Request = Reduction{}
	return r
}

// History retains inputs for deterministic replay, starting with finalization.
type History struct {
	Binding Binding
	Records []Record
}

// ErrHistory rejects mismatched, duplicate or unordered evidence.
var ErrHistory = errors.New("invalid paper position review history")

// ErrIdle means no fill, observation or timer requires a review.
var ErrIdle = errors.New("no position review due")

type projection struct {
	Position
	bid             Quote
	signal          Signal
	next, available time.Time
	seen            map[string]bool
	pending         map[string]Reduction
}

func (s *projection) fill(b Binding, f Effect, at time.Time) error {
	if s.Settled != 0 || !identifier(f.ID) || s.seen[f.ID] || !identifier(f.Source) || f.At.IsZero() ||
		b.StockNanos == 0 && f.At.Before(s.LastFillAt) || f.AvailableAt.Before(s.available) ||
		f.AvailableAt.Before(f.At) || f.AvailableAt.After(at) {
		return ErrHistory
	}
	s.seen[f.ID] = true
	s.available = f.AvailableAt
	if f.BelowFloor && (b.StockNanos == 0 || f.OrderID != b.EntryID()) {
		return ErrHistory
	}
	if f.Settlement {
		if b.Plan.Market.Venue != "kalshi" || f.OrderID != "" || !f.Terminal || f.Quantity != 0 || s.Entered <= s.Exited {
			return ErrHistory
		}
		s.Settled = s.Entered - s.Exited
		s.PendingExit = 0
		clear(s.pending)
		return nil
	}
	if f.OrderID == b.EntryID() {
		if f.Terminal || f.Quantity <= 0 || f.Quantity > b.capacity()-s.Entered ||
			f.At.Before(b.Decision.At) {
			return ErrHistory
		}
		// The day limit was valid when submitted, but the broker can fill
		// it late, below the thesis floor, or after a prior partial exit
		// flattened the position. Keep the actual exposure under protection.
		if !f.At.Before(b.Decision.Proposal.ExpiresAt) || f.BelowFloor || s.Entered != 0 && s.Entered == s.Exited {
			if b.StockNanos == 0 {
				return ErrHistory
			}
			s.Triggered = EntryOutsidePlan
		}
		if s.Entered == 0 || f.At.Before(s.FirstFillAt) {
			s.FirstFillAt = f.At
		}
		s.Entered += f.Quantity
	} else {
		request, ok := s.pending[f.OrderID]
		if !ok || f.At.Before(request.At) || f.Quantity < 0 || f.Quantity > request.Quantity || f.Terminal != (f.Quantity == 0) {
			return ErrHistory
		}
		if f.Terminal {
			s.PendingExit -= request.Quantity
			delete(s.pending, f.OrderID)
			return nil
		}
		request.Quantity -= f.Quantity
		s.pending[f.OrderID] = request
		s.Exited += f.Quantity
		s.PendingExit -= f.Quantity
	}
	// A delayed activity can predate a fill on a different order.
	if f.At.After(s.LastFillAt) {
		s.LastFillAt = f.At
	}
	return nil
}

func (p Plan) validBid(v int64) bool { return v <= 1_000_000_000_000 && p.Market.validPrice(v) }

func (s *projection) observe(p Plan, t Tick) error {
	if q := t.Bid; q != (Quote{}) {
		if q.Market != p.Market || !p.validBid(q.BidMicros) || !identifier(q.ID) || s.seen[q.ID] ||
			!q.current(s.FirstFillAt, t.At, p.MaxQuoteAge) || !q.ObservedAt.After(s.bid.ObservedAt) || q.AvailableAt.Before(s.bid.AvailableAt) {
			return ErrHistory
		}
		s.seen[q.ID], s.bid = true, q
	}
	if v := t.Signal; v != (Signal{}) {
		if v.PlanVersion != p.Version || v.ThesisID != p.ThesisID || !identifier(v.ID) || s.seen[v.ID] ||
			!v.current(s.FirstFillAt, t.At, p.MaxSignalAge) || !v.ObservedAt.After(s.signal.ObservedAt) || v.AvailableAt.Before(s.signal.AvailableAt) ||
			(v.State != "intact" && v.State != "weakened" && v.State != "invalidated") {
			return ErrHistory
		}
		s.seen[v.ID], s.signal = true, v
	}
	return nil
}

func (s *projection) step(b Binding, seq int, last time.Time, t Tick, effects []Effect) (Record, error) {
	r := Record{Tick: t, Effects: effects}
	if seq == 0 {
		if t != (Tick{At: b.Decision.At}) || len(effects) != 0 {
			return Record{}, ErrHistory
		}
		s.PlanVersion = b.Plan.Version
		r.Position = s.Position
		return r, nil
	}
	if t.At.Before(last) || t.At.IsZero() {
		return Record{}, ErrHistory
	}
	if len(effects) == 0 && t.Bid == (Quote{}) && t.Signal == (Signal{}) && (s.next.IsZero() || t.At.Before(s.next)) {
		return Record{}, ErrIdle
	}
	for _, f := range effects {
		if err := s.fill(b, f, t.At); err != nil {
			return Record{}, err
		}
	}
	// A stop or thesis invalidation can arrive while the buy is working.
	// It authorizes cancellation only. Never price a sale from a pre-fill bid.
	if b.StockNanos > 0 && s.Entered == 0 {
		if t.Bid != (Quote{}) && !t.Bid.ObservedAt.After(b.Decision.At) ||
			t.Signal != (Signal{}) && !t.Signal.ObservedAt.After(b.Decision.At) {
			return Record{}, ErrHistory
		}
		if err := s.observe(b.Plan, t); err != nil {
			return Record{}, err
		}
		switch {
		case t.Bid != (Quote{}) && t.Bid.BidMicros <= b.Plan.StopMicros:
			s.Triggered = Stop
		case t.Signal.State == "invalidated":
			s.Triggered = Invalidation
		default:
			return Record{}, ErrHistory
		}
		r.Position = s.Position
		r.Result = Result{Action: Unavailable, Reason: "no_position", Protection: s.Triggered}
		return r, nil
	}
	if s.Entered == 0 || s.Open() == 0 && (t.Bid != (Quote{}) || t.Signal != (Signal{})) {
		return Record{}, ErrHistory
	}
	if err := s.observe(b.Plan, t); err != nil {
		return Record{}, err
	}
	r.Result = Review(t.At, b.Plan, s.Position, s.bid, s.signal)
	if r.Result.Protection != "" {
		s.Triggered = r.Result.Protection
	}
	if q := r.Result.Quantity; q > 0 {
		id := fmt.Sprintf("exit-%s-%d", b.EntryID()[6:], seq)
		r.Request = Reduction{id, t.At, q, s.bid.BidMicros}
		s.pending[id] = r.Request
		s.PendingExit += q
	}
	if s.Open() > 0 && s.Triggered == "" {
		r.NextReview = b.Plan.ExitBy
		if h := b.Plan.MaxHolding; h > 0 && s.FirstFillAt.Add(h).Before(r.NextReview) {
			r.NextReview = s.FirstFillAt.Add(h)
		}
	}
	s.next = r.NextReview
	r.Position = s.Position
	return r, nil
}

// Advance replays every recorded input against the authenticated book prefix.
// Only newly observed owner effects can alter inventory or release a request.
func (h History) Advance(t Tick, book []Effect) (Record, error) {
	var s projection
	last, rest, err := s.replay(h, book)
	if err != nil {
		return Record{}, err
	}
	return s.step(h.Binding, len(h.Records), last, t, rest)
}

// Validate checks recorded transitions against a replayed owner book without
// advancing a timer or creating another request. Later effects may be unreviewed.
func (h History) Validate(book []Effect) error {
	var s projection
	_, _, err := s.replay(h, book)
	return err
}

func (s *projection) replay(h History, book []Effect) (time.Time, []Effect, error) {
	b := h.Binding
	if !b.valid() {
		return time.Time{}, nil, ErrHistory
	}
	*s = projection{seen: map[string]bool{b.Decision.Evidence.ID: true, b.Decision.Quote.ID: true}, pending: map[string]Reduction{}}
	var last time.Time
	for i, r := range h.Records {
		n := len(r.Effects)
		if n > len(book) || !slices.Equal(r.Effects, book[:n]) {
			return time.Time{}, nil, ErrHistory
		}
		got, err := s.step(b, i, last, r.Tick, r.Effects)
		if r.Deferred && got.Request.ID != "" {
			delete(s.pending, got.Request.ID)
			got = got.DeferReduction()
			s.Position = got.Position
		}
		if err != nil || got.Deferred != r.Deferred || got.Position != r.Position ||
			got.Result != r.Result || got.Request != r.Request || got.NextReview != r.NextReview {
			return time.Time{}, nil, ErrHistory
		}
		book, last = book[n:], r.Tick.At
	}
	return last, book, nil
}
