package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"reflect"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// PortfolioRuntimeStore combines the retained review, routing and protection journals.
type PortfolioRuntimeStore interface {
	PortfolioReviewStore
	StockEntryStore
	KalshiRouteStore
	KalshiReductionStore
}

// PortfolioSchedule pins one owner and a half-open entry window for the process.
// Protection, when enabled, runs even outside this window.
type PortfolioSchedule struct {
	Managed      *ManagedPolicy       `json:",omitempty"`
	Screen       *PortfolioScreen     `json:",omitempty"`
	Recurrence   *PortfolioRecurrence `json:",omitempty"`
	Binding      PortfolioBinding
	Policy       portfolio.Policy
	Interval     time.Duration
	Protect      bool
	Start, End   time.Time
	Discovery    *PortfolioDiscovery `json:",omitempty"`
	Sizing       *PortfolioSizing    `json:",omitempty"`
	AutoDispatch bool                `json:",omitempty"`
	Reevaluate   bool                `json:",omitempty"`
}

// PortfolioInbox carries references and estimates, never account selectors.
// Dispatch requests a preview. Only an independent owner policy or grant can authorize it.
type PortfolioInbox struct {
	Screen    []PortfolioInput `json:",omitempty"`
	Stocks    []PortfolioStockSignal
	Kalshi    []PortfolioKalshiSignal
	Estimates []PortfolioEstimate
	Dispatch  *PortfolioDispatch
}

// PortfolioStockSignal references an owner-replayed finalized decision.
type PortfolioStockSignal struct {
	DecisionID string
	Terms      ShadowTerms
}

// PortfolioKalshiSignal identifies a decision in the registered recipe set.
type PortfolioKalshiSignal struct {
	RecipeID string
	Decision kalshi.RecipeDecision
	Terms    ShadowTerms
}

// PortfolioGrant approves one reviewed opportunity under one fixed schedule.
type PortfolioGrant struct {
	ReviewID, SHA256 string
}

// PortfolioStatus omits account identifiers, credentials and raw failure details.
type PortfolioStatus struct {
	Screening                 *ScreenStatus `json:",omitempty"`
	Review, Protection, Entry string
	ReviewedAt, ProtectedAt   time.Time
	Preview                   *PortfolioGrant
	Allocation                *OverviewAllocation
	// Refusal names the check that stopped the last review's funded winner.
	Refusal string `json:",omitempty"`
}

// PortfolioRuntime runs a single serial reviewer and an independent protector.
type PortfolioRuntime struct {
	screen    *marketScreen
	evidence  func() (BrokerControls, error)
	managed   *managedReading
	schedule  PortfolioSchedule
	trader    *alpaca.PaperTrader
	recipes   map[string]kalshi.Recipe
	inbox     func() (PortfolioInbox, error)
	grant     func() (PortfolioGrant, error)
	standing  func() (StandingPolicy, error)
	lastInbox string
	// lastProtection is the last logged protection failure.
	lastProtection string
	mu             sync.Mutex
	status         PortfolioStatus
	// booking is held for a whole review and any entry it dispatches. A price
	// observation in between would invalidate the reviewed book.
	booking sync.Mutex
	// broker lets one of the protection pass or an entry use the paper
	// trader at a time. The trader refuses overlapping requests, which made
	// each fail the other.
	broker sync.Mutex
}

var errRuntime = errors.New("invalid or unavailable paper portfolio runtime")

// NewPortfolioRuntime leaves entry disabled unless a separate grant reader is supplied.
func NewPortfolioRuntime(s PortfolioSchedule, trader *alpaca.PaperTrader, inbox func() (PortfolioInbox, error), grant func() (PortfolioGrant, error)) (*PortfolioRuntime, error) {
	return newPortfolioRuntime(s, trader, inbox, grant, nil)
}

// NewStandingPortfolioRuntime permits a separately controlled paper policy
// instead of a per-review grant. A revoked policy leaves protection running.
func NewStandingPortfolioRuntime(s PortfolioSchedule, trader *alpaca.PaperTrader, inbox func() (PortfolioInbox, error), policy func() (StandingPolicy, error)) (*PortfolioRuntime, error) {
	if policy == nil {
		return nil, errRuntime
	}
	return newPortfolioRuntime(s, trader, inbox, nil, policy)
}

func newPortfolioRuntime(s PortfolioSchedule, trader *alpaca.PaperTrader, inbox func() (PortfolioInbox, error), grant func() (PortfolioGrant, error), policy func() (StandingPolicy, error)) (*PortfolioRuntime, error) {
	b := s.Binding
	if s.Policy.Entry != nil || s.Managed != nil && (s.Screen == nil || !s.Managed.valid(s)) || s.Recurrence != nil && (!s.validRecurrence() || !s.AutoDispatch) || s.Screen != nil && (!s.validScreen() || inbox != nil) || s.AutoDispatch && policy == nil || s.Reevaluate && !s.Protect ||
		s.Discovery != nil && (inbox != nil || !s.Discovery.valid() || grant != nil || policy != nil && !s.AutoDispatch) ||
		s.Sizing != nil && (trader == nil || !s.Sizing.valid()) ||
		!b.valid() || s.Policy.ID != b.PolicyVersion || s.Policy.Budget != b.Budget ||
		s.Interval < time.Second || s.Interval > time.Minute || b.Budget.ReserveMicros < 0 || b.Budget.StockLimitMicros < 0 || b.Budget.KalshiLimitMicros < 0 ||
		trader != nil && (!s.Protect || trader.PaperAccountID() != b.BrokerAccountID) ||
		(grant != nil || policy != nil) && (!s.Protect || s.Start.IsZero() || !s.End.After(s.Start) || inbox == nil && s.Discovery == nil && s.Screen == nil || b.Budget.StockLimitMicros > 0 && trader == nil) {
		return nil, errRuntime
	}
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		return nil, err
	}
	w := &PortfolioRuntime{schedule: s, trader: trader, inbox: inbox, grant: grant, standing: policy, recipes: map[string]kalshi.Recipe{}, status: PortfolioStatus{Review: "starting", Protection: "disabled", Entry: "disabled"}}
	for _, label := range registry.Labels() {
		recipe, id, ok := registry.LookupLabel(label)
		if !ok {
			return nil, errRuntime
		}
		w.recipes[id] = recipe
	}
	single, err := kalshi.PortfolioLongshotRecipe(true)
	if err != nil {
		return nil, err
	}
	w.recipes[single.Identity()] = single
	if s.Discovery != nil && s.Discovery.Kalshi != nil && s.Discovery.Kalshi.MaxContracts > 0 {
		recipe, err := s.Discovery.Kalshi.recipe()
		if err != nil {
			return nil, err
		}
		w.recipes[recipe.Identity()] = recipe
	}
	if s.Screen != nil {
		w.screen = newMarketScreen(trader)
	}
	if s.Protect {
		w.status.Protection = "starting"
	}
	return w, nil
}

// Run waits for every worker to stop before the database or journal closes.
func (w *PortfolioRuntime) Run(ctx context.Context, store PortfolioRuntimeStore, clock Clock) {
	var workers sync.WaitGroup
	loop := func(step func(context.Context, PortfolioRuntimeStore, func() time.Time)) {
		for ctx.Err() == nil {
			step(ctx, store, clock.Now)
			if clock.Wait(ctx, w.schedule.Interval) != nil {
				return
			}
		}
	}
	if w.schedule.Protect {
		workers.Go(func() { loop(w.protect) })
	}
	if w.screen != nil {
		workers.Go(func() { w.screen.research(ctx, store, w.screen.broker, w.schedule, clock) })
		workers.Go(func() { w.screen.scan(ctx, w.screen.broker, w.schedule, clock) })
		workers.Go(func() { w.screen.daily(ctx, store, w.schedule, clock) })
		w.screen.reviews(ctx, func() { w.review(ctx, store, clock.Now) })
	} else {
		loop(w.review)
	}
	workers.Wait()
}

func (w *PortfolioRuntime) protect(ctx context.Context, store PortfolioRuntimeStore, now func() time.Time) {
	// Hold the trader until the result is published, so an entry waiting
	// for it reads this pass's protection status.
	w.broker.Lock()
	defer w.broker.Unlock()
	// Never run a sleeve recipe behind the allocator. Process existing
	// simulator orders only, even when entry authority has been withdrawn.
	err := maintainPortfolioSimulator(ctx, store, w.schedule.Binding, now().UTC())
	protect := protectPortfolio
	if w.schedule.Reevaluate {
		protect = protectPortfolioTheses
	}
	err = errors.Join(err, protect(ctx, store, w.schedule.Binding, w.trader, now))
	if err == nil && w.screen != nil && w.booking.TryLock() {
		// A missed observation only delays entries, so it never fails protection.
		if e := observeHoldings(ctx, store, w.schedule.Binding, w.screen.broker, now); e != nil && !errors.Is(e, account.ErrBookConflict) {
			slog.Warn("held stock prices not recorded", "error", e)
		}
		w.booking.Unlock()
	}
	// Log a failure once, not on every pass.
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	if problem != w.lastProtection {
		if err != nil {
			slog.Error("portfolio protection failed", "error", err)
		} else {
			slog.Info("portfolio protection recovered")
		}
		w.lastProtection = problem
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status.ProtectedAt = now().UTC()
	w.status.Protection = "healthy"
	if err != nil {
		w.status.Protection = "unavailable"
	}
}

func (w *PortfolioRuntime) receive(ctx context.Context, store PortfolioRuntimeStore, in PortfolioInbox, at time.Time) error {
	b := w.schedule.Binding
	for _, s := range in.Stocks {
		if _, err := RetainStockSignal(ctx, store, b, s.DecisionID, s.Terms, at); err != nil {
			return err
		}
	}
	for _, k := range in.Kalshi {
		recipe := w.recipes[k.RecipeID]
		if recipe == nil {
			return errRuntime
		}
		if _, err := RetainKalshiSignal(ctx, store, b, recipe.Spec(), k.Decision, k.Terms, at); err != nil {
			return err
		}
	}
	for _, c := range in.Estimates {
		if err := RetainPortfolioEstimate(ctx, store, b, c, at); err != nil {
			return err
		}
	}
	return nil
}

func (w *PortfolioRuntime) review(ctx context.Context, store PortfolioRuntimeStore, now func() time.Time) {
	w.booking.Lock()
	defer w.booking.Unlock()
	at := now().UTC()
	state, entry, refusal := "unavailable", "paused", ""
	var preview *PortfolioGrant
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.status.Review, w.status.Entry, w.status.Preview = state, entry, preview
		w.status.ReviewedAt, w.status.Refusal = at, refusal
	}()
	s := w.schedule
	source := store
	in, err := w.inputs(ctx, source, at)
	if err != nil || s.AutoDispatch && in.Dispatch != nil || w.receive(ctx, store, in, at) != nil {
		return
	}
	digest, err := strategygate.Hash(in)
	if err != nil {
		return
	}
	trigger := ShadowTimer
	if w.lastInbox != digest && (w.inbox != nil || s.Discovery != nil || s.Screen != nil) {
		trigger = ShadowEvent
	}
	limits, err := w.reviewLimits(ctx, source, in, now().UTC(), 1)
	if err != nil {
		return
	}
	var current *PortfolioInbox
	if s.Discovery != nil || s.Screen != nil {
		current = &in
	}
	id := "review-" + rand.Text()
	if w.screen != nil {
		id = screenReviewID(at)
	}
	r, err := reviewPortfolio(ctx, store, s.Binding, id, trigger, at, limits, w.recipes, current)
	if err != nil || r.Problem != "" {
		return
	}
	w.lastInbox = digest
	state, entry = "healthy", "disabled"
	var d PortfolioDispatch
	var automatic StandingPolicy
	if s.AutoDispatch {
		entry = "paused"
		if _, _, ok := s.window(at, ""); !ok {
			return
		}
		automatic, err = w.standing()
		if err != nil || !reflect.DeepEqual(automatic.Schedule, s) {
			return
		}
		d, err = automaticDispatch(ctx, source, r, in, automatic)
		if err != nil {
			entry = "refused"
			return
		}
		if d.OpportunityID == "" {
			entry = "idle"
			return
		}
	} else {
		if in.Dispatch == nil {
			return
		}
		d = *in.Dispatch
	}
	if d.ReviewID != "" || d.ApprovalSHA256 != "" || !winningOpportunity(r.Plan, d.OpportunityID) {
		entry = "refused"
		return
	}
	d.ReviewID = r.ID
	// The preview covers the pinned cut and the native preflight. A later
	// review can consume it only if both books and the entire competition agree.
	if hash, err := w.preview(ctx, store, r, d, now); err == nil {
		preview = &PortfolioGrant{ReviewID: r.ID, SHA256: hash}
	}
	readGrant := w.grant
	minEdge := int64(math.MaxInt64) // without a standing rule, never below the reviewed edge
	if w.standing != nil {
		entry = "paused"
		if preview == nil {
			return
		}
		policy, err := w.standing()
		if err != nil {
			return
		}
		if s.AutoDispatch && !reflect.DeepEqual(automatic, policy) || !policy.permits(s, r, d) {
			entry = "refused"
			return
		}
		minEdge = policy.Strategies[mustAllocation(r.Plan, d.OpportunityID).Check.Proposal.Opportunity.StrategyID].MinNetEdgeBPS
		b := s.Binding
		limited := standingStore{at: at, PortfolioRuntimeStore: store, policy: policy, version: r.Snapshot.ReservationVersion, cost: mustAllocation(r.Plan, d.OpportunityID).CostMicros}
		rows, err := store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, nil)
		if err != nil || !limited.fits(rows) {
			entry = "refused"
			return
		}
		store = limited
		readGrant = func() (PortfolioGrant, error) {
			live, err := w.standing()
			if err != nil || !reflect.DeepEqual(live, policy) {
				return PortfolioGrant{}, errRuntime
			}
			return *preview, nil
		}
	}
	if readGrant == nil {
		return
	}
	entry = "paused"
	grant, err := readGrant()
	if err != nil || grant.ReviewID == "" || grant.SHA256 == "" {
		return
	}
	original, err := ReadPortfolioReview(ctx, store, s.Binding, grant.ReviewID)
	if err != nil || !winningOpportunity(original.Plan, d.OpportunityID) || !sameCompetition(original, r) {
		entry = "refused"
		return
	}
	d.ReviewID = original.ID
	w.broker.Lock()
	approval, err := preparePortfolioDispatch(ctx, store, original, d, w.recipes, w.trader, now)
	w.broker.Unlock()
	if err != nil {
		return
	}
	hash, err := strategygate.Hash([]any{s, original, d, approval})
	if err != nil || hash != grant.SHA256 {
		entry = "refused"
		return
	}
	d.ApprovalSHA256 = approval
	refuse := func(reason string) error {
		refusal = reason
		return fmt.Errorf("%w: %s", errRuntime, reason)
	}
	d.authorize = func() error {
		// Rebuild the same cut from native sources or reread the private
		// inbox. The stock and simulator dispatchers also recheck current quotes.
		latest, err := w.inputs(ctx, source, at)
		if err != nil {
			return refuse("inputs_unavailable")
		}
		// The sweep keeps replacing screened candidates while an entry is
		// checked. The winner's own quote is reread below and the retained
		// review fixes the comparison, so other candidates cannot change it.
		reviewed := in
		latest.Screen, reviewed.Screen = nil, nil
		if !reflect.DeepEqual(latest, reviewed) {
			return refuse("inputs_changed")
		}
		if s.Sizing != nil {
			stockCost := int64(1)
			if d.Plan.Market.Venue == "stock" {
				stockCost = mustAllocation(original.Plan, d.OpportunityID).CostMicros
			}
			fresh, err := w.reviewLimits(ctx, source, in, now().UTC(), stockCost)
			if err != nil {
				return refuse("limits_unavailable")
			}
			if !reflect.DeepEqual(fresh, original.Policy) {
				return refuse("limits_changed")
			}
		}
		current, err := readGrant()
		if err != nil || current != grant {
			return refuse("approval_changed")
		}
		if w.screen != nil {
			if err := w.screen.current(ctx, w.screen.broker, original, d, minEdge); err != nil {
				return refuse(err.Error())
			}
		}
		t := now().UTC()
		if !t.Before(d.Terms.ExpiresAt) {
			return refuse("expired")
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		_, _, open := s.window(t, d.Plan.Market.Venue)
		age := t.Sub(w.status.ProtectedAt)
		switch {
		case w.status.Protection != "healthy" || age < 0 || age > 2*s.Interval:
			return refuse("protection_unavailable")
		case !open:
			return refuse("window_closed")
		case t.Before(original.Snapshot.At) || t.Sub(original.Snapshot.At) > s.Binding.Budget.MaxAge:
			return refuse("review_too_old")
		}
		return ctx.Err()
	}
	if err := d.authorize(); err != nil {
		slog.Warn("portfolio entry refused before dispatch", "review", r.ID, "error", err)
		return
	}
	entry = "reconcile"
	w.broker.Lock()
	err = dispatchPortfolio(ctx, store, original, d, w.recipes, w.trader, now)
	w.broker.Unlock()
	if err != nil {
		if refusal == "" {
			refusal = "dispatch_failed"
		}
		slog.Error("portfolio entry not completed", "review", r.ID, "error", err)
		return
	}
	entry = "dispatched"
}

func (w *PortfolioRuntime) preview(ctx context.Context, store PortfolioRuntimeStore, r PortfolioReview, d PortfolioDispatch, now func() time.Time) (string, error) {
	w.broker.Lock()
	approval, err := preparePortfolioDispatch(ctx, store, r, d, w.recipes, w.trader, now)
	w.broker.Unlock()
	if err != nil {
		return "", err
	}
	return strategygate.Hash([]any{w.schedule, r, d, approval})
}

// Permit at most one winner before recalculating available capital.
func winningOpportunity(plan portfolio.Plan, id string) bool {
	for _, d := range plan.Decisions {
		if d.Status == "allocated" || d.Status == "reduced" {
			return d.Check.Proposal.Opportunity.ID == id
		}
	}
	return false
}

func sameCompetition(a, b PortfolioReview) bool {
	if a.Problem != "" || a.Snapshot.At.After(b.Snapshot.At) ||
		a.Snapshot.ReservationVersion != b.Snapshot.ReservationVersion ||
		a.Snapshot.Stocks.StateSHA256 != b.Snapshot.Stocks.StateSHA256 ||
		a.Snapshot.Kalshi.StateSHA256 != b.Snapshot.Kalshi.StateSHA256 ||
		!reflect.DeepEqual(a.Policy, b.Policy) || !reflect.DeepEqual(a.Owners, b.Owners) || !reflect.DeepEqual(a.Inputs, b.Inputs) ||
		len(a.Plan.Decisions) != len(b.Plan.Decisions) {
		return false
	}
	for i, d := range a.Plan.Decisions {
		if !sameDispatchAllocation(d, b.Plan.Decisions[i]) {
			return false
		}
	}
	return true
}

func (w *PortfolioRuntime) register(mux *http.ServeMux, token string, store PortfolioRuntimeStore) {
	mux.HandleFunc("GET /v1/portfolio-runtime", func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("Cache-Control", "no-store")
		if token == "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(out, 400, map[string]string{"error": "Authenticated status only."})
			return
		}
		if w == nil {
			write(out, 200, PortfolioStatus{Review: "disabled", Entry: "disabled", Protection: "disabled"})
			return
		}
		w.mu.Lock()
		status := w.status
		w.mu.Unlock()
		if w.screen != nil {
			status.Screening = w.screen.status()
		}
		if review, err := ReadPortfolioReview(r.Context(), store, w.schedule.Binding, ""); err == nil {
			status.Allocation = overviewAllocation(review.Plan)
		}
		write(out, 200, status)
	})
}

// An empty registry lets outstanding simulated orders fill, expire and settle
// without allowing the ordinary cycle to place a new order.
func maintainPortfolioSimulator(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, at time.Time) error {
	if err := checkPortfolioRoles(ctx, store, b); err != nil {
		return err
	}
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		return err
	}
	sleeves := book.Sleeves()
	if len(sleeves) != 1 || sleeves[0].ID != b.KalshiSleeveID || sleeves[0].Recipe != "" || sleeves[0].Label != storage.KalshiSleevePromoted {
		return errRuntime
	}
	state, err := book.SleeveState(b.KalshiSleeveID)
	if err != nil || len(state.Resting) == 0 && len(state.Positions) == 0 {
		return err
	}
	opts := kalshi.CycleOptions{Recipes: kalshi.NewRecipeRegistry(), MakerFills: kalshi.FillMakersFromPrints}
	if _, err = kalshi.RunCycle(ctx, store, book, opts, at); err != nil {
		return err
	}
	return book.Save(ctx, store)
}
