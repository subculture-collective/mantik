package service

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// KalshiRouteStore has only retained data and paper journals. There is no
// venue client, order submission interface or scheduler.
type KalshiRouteStore interface {
	kalshi.CycleStore
	kalshi.PaperBookStore
	storage.ReservationStore
	storage.PositionReviews
}

var _ KalshiRouteStore = (*storage.Postgres)(nil)

// KalshiEntryReview supplies a retained single-leg decision, its pretrade
// cost and the other candidates competing under the same policy.
type KalshiEntryReview struct {
	Recipe    kalshi.Recipe
	Decision  kalshi.RecipeDecision
	Terms     ShadowTerms
	Cost      ShadowCost
	Plan      pr.Plan
	Policy    portfolio.Policy
	Owners    map[string]portfolio.Attribution
	Others    []portfolio.Candidate
	authorize func() error
}

// KalshiFunding is the immutable input to the approval hash. The original
// decision remains intact even when the planner reduces the contract count.
type KalshiFunding struct {
	Portfolio            PortfolioBinding
	SnapshotSHA256       string
	Version, BookVersion int64
	Decision             kalshi.RecipeDecision
	Sources              kalshi.EntryEvidence
	Cost                 ShadowCost
	Allocation           portfolio.Allocation
	Position             pr.Binding
	DispatchBefore       time.Time
}

var errKalshiRoute = errors.New("disabled, stale or unfunded Kalshi simulation")

// PrepareKalshiEntry checks and sizes one entry without claiming cash.
// Only this explicit path can evaluate a noncrossing post-only bid.
func PrepareKalshiEntry(ctx context.Context, store KalshiRouteStore, b PortfolioBinding, r KalshiEntryReview, at time.Time) (KalshiFunding, error) {
	var none KalshiFunding
	if store == nil || r.Recipe == nil || r.Policy.ID != b.PolicyVersion || r.Policy.Budget != b.Budget {
		return none, errKalshiRoute
	}
	at = at.UTC()
	spec := r.Recipe.Spec()
	signal, err := ShadowKalshi(spec, r.Decision, r.Terms)
	if err != nil {
		return none, err
	}
	// Detach the single approved intent from the caller's recipe slice.
	in := r.Decision.Intents[0]
	if in.Maker != nil {
		q := *in.Maker
		in.Maker = &q
	}
	r.Decision.Intents = []kalshi.RecipeIntent{in}
	snap, err := ReadReservedPortfolio(ctx, store, b, at)
	if err != nil {
		return none, err
	}
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		return none, err
	}
	if book.Version() != snap.Kalshi.Version {
		return none, kalshi.ErrPaperBookStale
	}
	src, err := book.CheckPortfolioEntry(ctx, store, b.KalshiSleeveID, r.Recipe, r.Decision, at)
	if err != nil {
		return none, err
	}
	p := signal.proposal
	p.PostOnly = signal.postOnly
	o, c := p.Opportunity, r.Cost
	if err := src.CheckCurrent(ctx, store, o.Market.Instrument, at); err != nil {
		return none, err
	}
	closeAt, err := time.Parse(time.RFC3339, src.CloseTime)
	if err != nil || p.Plan.ExitBy.After(closeAt) || c.ID == "" || c.SourceID != o.ID || c.QuoteID != src.BookSHA256 ||
		c.ObservedAt.Before(src.BookAt) || c.ObservedAt.Before(p.ProposedAt) || c.AvailableAt.Before(c.ObservedAt) ||
		c.AvailableAt.After(at) || c.FeeBoundMicros != r.Decision.Intents[0].FeeBoundMicros {
		return none, errKalshiRoute
	}
	candidate := portfolio.Candidate{
		Proposal:   p,
		Evidence:   tp.Evidence{Observation: tp.Observation{ID: p.EvidenceID, ObservedAt: p.ProposedAt, AvailableAt: p.ProposedAt}, Opportunity: o, SupportsEntry: true},
		Quote:      tp.Quote{Observation: tp.Observation{ID: src.BookSHA256, ObservedAt: src.BookAt, AvailableAt: src.BookAt}, Market: o.Market, Tradable: true, BidMicros: src.BidMicros, AskMicros: src.AskMicros, AskQuantity: src.AskQuantity},
		Comparison: portfolio.Comparison{Opportunity: o, EvidenceID: p.EvidenceID, Basis: c.Basis, NetEdgeBPS: c.NetEdgeBPS},
		FeeQuoteID: c.QuoteID, FeeBoundMicros: c.FeeBoundMicros,
	}
	plan, err := portfolio.AllocatePaper(at, r.Policy, []portfolio.Statement{snap.Stocks.Statement, snap.Kalshi.Statement}, r.Owners, append([]portfolio.Candidate{candidate}, r.Others...))
	if err != nil {
		return none, err
	}
	for _, a := range plan.Decisions {
		if a.Check.Proposal.Opportunity != o || a.Quantity.Units <= 0 {
			continue
		}
		hash, err := strategygate.Hash(a)
		if err != nil {
			return none, err
		}
		pos := pr.Binding{Book: b.KalshiBookID, Sleeve: b.KalshiSleeveID, Allocation: hash, Decision: a.Check, Plan: r.Plan, KalshiContracts: a.Quantity.Units}
		if _, err := (pr.History{Binding: pos}).Advance(pr.Tick{At: at}, nil); err != nil {
			return none, err
		}
		// ApplyPortfolioReservation checks the exclusive deadline under lock.
		until := p.ExpiresAt
		for _, end := range []time.Time{p.ProposedAt.Add(p.MaxEvidenceAge), src.BookAt.Add(p.MaxQuoteAge), src.MarketAt.Add(spec.Safety.MaxMarketAge), at.Add(b.Budget.MaxAge)} {
			if end.Before(until) {
				until = end.Add(time.Nanosecond)
			}
		}
		return KalshiFunding{b, snap.SHA256, snap.ReservationVersion, book.Version(), r.Decision, src, c, a, pos, until}, nil
	}
	return none, errKalshiRoute
}

// ApprovalSHA256 identifies this exact funded review, including the selected
// books and native sources. The caller retains and authorizes it separately.
func (f KalshiFunding) ApprovalSHA256() (string, error) { return strategygate.Hash(f) }

// RouteKalshiEntry is opt-in by exact approval. Rebuild the review from
// retained inputs so a changed plan, quote, book or allocation fails closed.
func RouteKalshiEntry(ctx context.Context, store KalshiRouteStore, b PortfolioBinding, r KalshiEntryReview, at time.Time, approval string, clock func() time.Time) (pr.Binding, error) {
	var none pr.Binding
	if approval == "" || clock == nil {
		return none, errKalshiRoute
	}
	f, err := PrepareKalshiEntry(ctx, store, b, r, at)
	if err != nil {
		return none, err
	}
	if hash, err := f.ApprovalSHA256(); err != nil || hash != approval {
		return none, errKalshiRoute
	}
	pos := f.Position
	now := clock().UTC()
	if now.Before(at) || !now.Before(f.DispatchBefore) {
		return none, errKalshiRoute
	}
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		return none, err
	}
	if book.Version() != f.BookVersion {
		return none, kalshi.ErrPaperBookStale
	}
	if err := f.Sources.CheckCurrent(ctx, store, pos.Plan.Market.Instrument, now); err != nil {
		return none, err
	}
	if _, err := ReviewPaperPosition(ctx, store, pos, 0, pr.Tick{At: pos.Decision.At}, nil); err != nil {
		return none, err
	}
	id := pos.EntryID()
	claim := portfolio.ReservationCommand{Kind: "reserve", ID: "reserve-" + id, OpportunityID: pos.ID(), ExpectedVersion: f.Version,
		Terms: portfolio.Terms{Venue: portfolio.Kalshi, OrderID: id, ApprovalSHA256: approval, SnapshotSHA256: f.SnapshotSHA256, SnapshotAt: at, ExpiresAt: f.DispatchBefore, AmountMicros: f.Allocation.CostMicros}}
	if _, err := ApplyPortfolioReservation(ctx, store, b, claim, clock); err != nil {
		return pos, err
	}
	next := portfolio.ReservationCommand{Kind: "dispatch", ID: "dispatch-" + id, OpportunityID: pos.ID(), ExpectedVersion: f.Version + 1}
	err = f.Sources.CheckCurrent(ctx, store, pos.Plan.Market.Instrument, clock().UTC())
	var dispatch portfolio.Record
	if err == nil {
		dispatch, err = ApplyPortfolioReservation(ctx, store, b, next, clock)
	}
	if err != nil {
		// A lost dispatch receipt cannot be cancelled. The journal rejects
		// cancellation unless this exact claim is still undispatched.
		next.Kind, next.ID = "cancel", "cancel-"+id
		rows, readErr := store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, nil)
		if readErr != nil {
			return pos, errors.Join(err, readErr)
		}
		next.ExpectedVersion = int64(len(rows))
		_, cancelErr := ApplyPortfolioReservation(ctx, store, b, next, clock)
		return pos, errors.Join(err, cancelErr)
	}
	// From dispatch onward an absent order is ambiguous. Never release the
	// claim or resubmit. Native replay takes over once the append is visible.
	// The dispatch lock may have waited beyond the last quote read.
	if err := f.Sources.CheckCurrent(ctx, store, pos.Plan.Market.Instrument, dispatch.At); err != nil {
		return pos, err
	}
	in := f.Decision.Intents[0]
	q := kalshi.MakerIntent{Active: true, PostOnly: in.PostOnly, MarketSHA256: f.Sources.MarketSHA256, EventSHA256: f.Sources.EventSHA256, BookSHA256: f.Sources.BookSHA256, FeeSourceSHA256: f.Sources.SeriesSHA256 + "/" + f.Sources.EventSHA256}
	if in.Maker != nil {
		q = *in.Maker
	}
	q.PortfolioApproval, q.RecipeOrderID, q.MinPriceMicros = approval, in.Order.ID, pos.Decision.Proposal.MinPriceMicros
	q.EventTicker, q.CloseTime = f.Sources.EventTicker, f.Sources.CloseTime
	in.Order.ID, in.Order.At, in.Order.Contracts = id, dispatch.At, f.Allocation.Quantity.Units
	in.ReservedMicros, in.ExpiresAt = f.Allocation.CostMicros, pos.Decision.Proposal.ExpiresAt
	q.Order, q.ReservedMicros, q.ExpiresAt, q.FeeBoundMicros = in.Order, in.ReservedMicros, in.ExpiresAt, in.FeeBoundMicros
	in.Maker = &q
	if r.authorize != nil {
		if err := r.authorize(); err != nil {
			return pos, err
		}
		// The authorization callback can wait on evidence or broker reads.
		// Refuse a stale simulator order even after a successful permission check.
		latest := clock().UTC()
		if latest.Before(dispatch.At) || !latest.Before(f.DispatchBefore) {
			return pos, errKalshiRoute
		}
		if err := f.Sources.CheckCurrent(ctx, store, pos.Plan.Market.Instrument, latest); err != nil {
			return pos, err
		}
	}
	if err := book.PlaceIntent(pos.Sleeve, in, q.MarketSHA256, q.EventSHA256, q.BookSHA256); err != nil {
		return pos, err
	}
	return pos, book.Save(ctx, store)
}
