package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// PortfolioReviewStore supplies retained evidence. Reviews only append to the review journal.
type PortfolioReviewStore interface {
	storage.PortfolioReviews
	storage.ReservationStore
	storage.PaperDecisionSourceStore
	kalshi.CycleStore
	FeedEvidence(context.Context) (storage.FeedEvidenceSnapshot, error)
	PositionBindings(context.Context) ([]pr.Binding, error)
}

var _ PortfolioReviewStore = (*storage.Postgres)(nil)
var errReview = errors.New("invalid or conflicting portfolio review evidence")

// PortfolioSignal retains the native identifiers even when the proposal
// expires before the first completed comparison.
type PortfolioSignal struct {
	ReceivedAt time.Time
	Proposal   tp.Proposal
	Stock      *storage.PaperDecisionCommand
	Kalshi     *kalshi.RecipeDecision
}

// PortfolioEstimate is a pretrade observation from the bound owner. A nil
// fee is unknown. An explicit zero asserts that the full request is free.
type PortfolioEstimate struct {
	tp.Observation
	SourceID, EvidenceID, QuoteID, Basis string
	NetEdgeBPS                           int64
	FeeBoundMicros                       *int64
}

// PortfolioInput is the exact information available for one allocation.
type PortfolioInput struct {
	Screen   *ScreenEvidence `json:",omitempty"`
	Signal   PortfolioSignal
	Quote    tp.Quote
	Kalshi   *kalshi.EntryEvidence
	Estimate *PortfolioEstimate
	Problem  string
}

// PortfolioReview is a private replay. No field authorizes a reservation.
type PortfolioReview struct {
	ID       string
	Trigger  ShadowTrigger
	Snapshot PortfolioReadback
	Policy   portfolio.Policy
	Owners   map[string]portfolio.Attribution
	Inputs   []PortfolioInput
	Problem  string
	Plan     portfolio.Plan
}

type reviewEntry struct {
	SHA256   string
	Binding  PortfolioBinding
	Signal   *PortfolioSignal   `json:",omitempty"`
	Estimate *PortfolioEstimate `json:",omitempty"`
	Review   *PortfolioReview   `json:",omitempty"`
}

func readReviewEntries(ctx context.Context, store storage.PortfolioReviews, b PortfolioBinding, key string) ([]reviewEntry, storage.PortfolioReviewRow, error) {
	if store == nil || !b.valid() {
		return nil, storage.PortfolioReviewRow{}, errReview
	}
	rows, err := store.PortfolioReviewRows(ctx, b.Budget.ID, key)
	var head storage.PortfolioReviewRow
	if err != nil {
		return nil, head, err
	}
	entries := make([]reviewEntry, len(rows))
	for i, row := range rows {
		if json.Unmarshal(row.Payload, &entries[i]) != nil || entries[i].Binding != b {
			return nil, head, errReview
		}
		digest := entries[i].SHA256
		entries[i].SHA256 = ""
		want, err := strategygate.Hash(entries[i])
		if err != nil || digest != want {
			return nil, head, errReview
		}
		head = row
	}
	return entries, head, nil
}

func appendReviewEntry(ctx context.Context, store storage.PortfolioReviews, head storage.PortfolioReviewRow, key string, at, expires time.Time, e reviewEntry) error {
	if at.IsZero() || at.UnixNano() < head.AtNS || !time.Unix(0, at.UnixNano()).Equal(at) {
		return errReview
	}
	row := storage.PortfolioReviewRow{Seq: head.Seq + 1, Key: key, AtNS: at.UnixNano()}
	if !expires.IsZero() {
		row.ExpiresNS = expires.UnixNano()
		if row.ExpiresNS <= 0 || !time.Unix(0, row.ExpiresNS).Equal(expires) {
			return errReview
		}
	}
	digest, err := strategygate.Hash(e)
	if err != nil {
		return err
	}
	e.SHA256 = digest
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	row.Payload = raw
	return store.AppendPortfolioReview(ctx, e.Binding.Budget.ID, row)
}

// RetainStockSignal reads the owner-replayed decision and pinned strategy.
// Only the decision key and explicit constraints come from the caller.
func RetainStockSignal(ctx context.Context, store PortfolioReviewStore, b PortfolioBinding, id string, terms ShadowTerms, received time.Time) (PortfolioSignal, error) {
	if store == nil {
		return PortfolioSignal{}, errReview
	}
	src, err := store.PaperDecisionSources(ctx, id, evaluateOwnedPaperDecision)
	if err != nil {
		return PortfolioSignal{}, err
	}
	signal, err := ShadowStock(src.Decision, src.Basis.Strategy, terms)
	if err != nil {
		return PortfolioSignal{}, err
	}
	return retainSignal(ctx, store, b, PortfolioSignal{ReceivedAt: received.UTC(), Proposal: signal.proposal, Stock: &src.Decision.Command})
}

// RetainKalshiSignal freezes the original recipe decision. Each review
// independently reproduces it from retained observations and sleeve state.
func RetainKalshiSignal(ctx context.Context, store storage.PortfolioReviews, b PortfolioBinding, spec kalshi.RecipeSpec, d kalshi.RecipeDecision, terms ShadowTerms, received time.Time) (PortfolioSignal, error) {
	signal, err := ShadowKalshi(spec, d, terms)
	if err != nil {
		return PortfolioSignal{}, err
	}
	signal.proposal.PostOnly = signal.postOnly
	return retainSignal(ctx, store, b, PortfolioSignal{ReceivedAt: received.UTC(), Proposal: signal.proposal, Kalshi: &d})
}

func retainSignal(ctx context.Context, store storage.PortfolioReviews, b PortfolioBinding, s PortfolioSignal) (PortfolioSignal, error) {
	p := s.Proposal
	if !paperaccount.ID.MatchString(b.Budget.ID) || s.ReceivedAt.Before(p.ProposedAt) || !p.ExpiresAt.After(p.ProposedAt) {
		return PortfolioSignal{}, errReview
	}
	key := "signal/" + p.Opportunity.ID
	old, _, err := readReviewEntries(ctx, store, b, key)
	if err != nil {
		return PortfolioSignal{}, err
	}
	if len(old) > 0 {
		prev := old[0].Signal
		if prev == nil || prev.Proposal != p {
			return PortfolioSignal{}, errReview
		}
		return *prev, nil
	}
	_, head, err := readReviewEntries(ctx, store, b, "")
	if err != nil {
		return PortfolioSignal{}, err
	}
	if err = appendReviewEntry(ctx, store, head, key, s.ReceivedAt, p.ExpiresAt, reviewEntry{Binding: b, Signal: &s}); err != nil {
		return PortfolioSignal{}, err
	}
	return s, nil
}

// RetainPortfolioEstimate records only pretrade estimates for an existing
// signal. The review also checks quote identity and availability.
func RetainPortfolioEstimate(ctx context.Context, store storage.PortfolioReviews, b PortfolioBinding, c PortfolioEstimate, received time.Time) error {
	c.ObservedAt, c.AvailableAt = c.ObservedAt.UTC(), c.AvailableAt.UTC()
	if !paperaccount.ID.MatchString(c.ID) || c.QuoteID == "" || c.AvailableAt.Before(c.ObservedAt) || received.Before(c.AvailableAt) {
		return errReview
	}
	key := "estimate/" + c.ID
	old, _, err := readReviewEntries(ctx, store, b, key)
	if err != nil {
		return err
	}
	if len(old) > 0 {
		if !reflect.DeepEqual(old[0].Estimate, &c) {
			return errReview
		}
		return nil
	}
	entries, head, err := readReviewEntries(ctx, store, b, "")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if s := e.Signal; s != nil && s.Proposal.Opportunity.ID == c.SourceID &&
			s.Proposal.EvidenceID == c.EvidenceID && !c.ObservedAt.Before(s.Proposal.ProposedAt) &&
			received.Before(s.Proposal.ExpiresAt) {
			return appendReviewEntry(ctx, store, head, key, received, s.Proposal.ExpiresAt, reviewEntry{Binding: b, Estimate: &c})
		}
	}
	return errReview
}

// ReadPortfolioReview verifies the recorded allocation without consulting
// current prices, outcomes, balances or policy. An empty ID selects the
// latest completed review even if new receipts have since arrived.
func ReadPortfolioReview(ctx context.Context, store storage.PortfolioReviews, b PortfolioBinding, id string) (PortfolioReview, error) {
	key := ""
	if id != "" {
		key = "review/" + id
	}
	entries, _, err := readReviewEntries(ctx, store, b, key)
	if err != nil {
		return PortfolioReview{}, err
	}
	return replayReview(entries, b, id)
}

func replayReview(entries []reviewEntry, b PortfolioBinding, id string) (PortfolioReview, error) {
	for _, entry := range entries {
		if entry.Review == nil {
			continue
		}
		r := *entry.Review
		if id != "" && r.ID != id || r.Snapshot.Binding != b || r.Snapshot.Capital == nil {
			return PortfolioReview{}, errReview
		}
		plan, err := r.allocate()
		if err != nil || !reflect.DeepEqual(plan, r.Plan) {
			return PortfolioReview{}, errReview
		}
		return r, nil
	}
	return PortfolioReview{}, errReview
}

// ReviewPortfolio handles an event or timer with one reserved snapshot.
// Recipe implementations are supplied on startup, keyed by RecipeIdentity.
func ReviewPortfolio(ctx context.Context, store PortfolioReviewStore, b PortfolioBinding, id string, trigger ShadowTrigger, at time.Time, policy portfolio.Policy, recipes map[string]kalshi.Recipe) (PortfolioReview, error) {
	return reviewPortfolio(ctx, store, b, id, trigger, at, policy, recipes, nil)
}

func reviewPortfolio(ctx context.Context, store PortfolioReviewStore, b PortfolioBinding, id string, trigger ShadowTrigger, at time.Time, policy portfolio.Policy, recipes map[string]kalshi.Recipe, current *PortfolioInbox) (PortfolioReview, error) {
	var none PortfolioReview
	at = at.UTC()
	if store == nil || !paperaccount.ID.MatchString(id) || trigger != ShadowTimer && trigger != ShadowEvent || policy.ID != b.PolicyVersion || policy.Budget != b.Budget {
		return none, errReview
	}
	key := "review/" + id
	old, _, err := readReviewEntries(ctx, store, b, key)
	if err != nil {
		return none, err
	}
	if len(old) > 0 {
		r, err := replayReview(old, b, id)
		if err != nil || r.Trigger != trigger || !r.Snapshot.At.Equal(at) || !reflect.DeepEqual(r.Policy, policy) {
			return none, errReview
		}
		return r, nil
	}
	entries, head, err := readReviewEntries(ctx, store, b, "")
	if err != nil {
		return none, err
	}
	if at.IsZero() || at.UnixNano() < head.AtNS {
		return none, errReview
	}
	r := PortfolioReview{ID: id, Trigger: trigger, Policy: policy}
	var books storage.PortfolioBooks
	var claims portfolio.Reservations
	hash, err := strategygate.Hash(b)
	if err != nil {
		return none, err
	}
	_, err = store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, func(rows []portfolio.Record, native storage.PortfolioBooks) (portfolio.Record, error) {
		var problem error
		books = native
		claims, problem = portfolio.ReplayReservations(b.Budget.ID, b.PolicyVersion, hash, rows)
		if problem == nil {
			r.Snapshot, problem = reservedSnapshot(ctx, native, b, claims, at)
		}
		return portfolio.Record{}, problem
	})
	if err != nil {
		return none, err
	}
	positions, err := store.PositionBindings(ctx)
	if err != nil {
		return none, err
	}
	book, err := kalshi.LoadPaperBook(books.Kalshi)
	if err != nil {
		return none, err
	}
	r.attribute(books, claims, positions, book.Report().Sleeves[0].Report)
	signals := map[string]PortfolioSignal{}
	costs := map[string][]*PortfolioEstimate{}
	for _, e := range entries {
		if e.Signal != nil && (current == nil || current.includes(*e.Signal)) {
			signals[e.Signal.Proposal.Opportunity.ID] = *e.Signal
		}
		if e.Estimate != nil && (current == nil || current.includesEstimate(*e.Estimate)) {
			costs[e.Estimate.SourceID] = append(costs[e.Estimate.SourceID], e.Estimate)
		}
	}
	var feed *storage.FeedEvidenceSnapshot
	for _, source := range slices.Sorted(maps.Keys(signals)) {
		s := signals[source]
		input := PortfolioInput{Signal: s}
		switch {
		case !at.Before(s.Proposal.ExpiresAt):
			input.Problem = "entry_expired"
		case claims.ByOpportunity[source].Status != "":
			input.Problem = "already_committed"
		case s.Stock != nil:
			if feed == nil {
				f, err := store.FeedEvidence(ctx)
				if err != nil {
					return none, err
				}
				feed = &f
			}
			input.stockQuote(ctx, *feed, at)
		case s.Kalshi != nil:
			input.kalshiQuote(ctx, store, book, b, recipes[s.Proposal.Opportunity.StrategyVersion], at)
		default:
			return none, errReview
		}
		for _, c := range costs[source] {
			if c.QuoteID == input.Quote.ID && !c.ObservedAt.Before(input.Quote.AvailableAt) && (input.Estimate == nil || newerShadow(c.Observation, input.Estimate.Observation)) {
				input.Estimate = c
			}
		}
		r.Inputs = append(r.Inputs, input)
	}
	if current != nil {
		for _, input := range current.Screen {
			if !input.screenValid(at) {
				return none, errReview
			}
			if claims.ByOpportunity[input.Signal.Proposal.Opportunity.ID].Status != "" {
				input.Problem = "already_committed"
			}
			r.Inputs = append(r.Inputs, input)
		}
	}
	r.Plan, err = r.allocate()
	if err != nil {
		return none, err
	}
	if err = appendReviewEntry(ctx, store, head, key, at, time.Time{}, reviewEntry{Binding: b, Review: &r}); err != nil {
		return none, err
	}
	return r, nil
}
