package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/operational"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

var incubationSafetyFee = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,9})?$`)

// IncubationSafetySource supplies independently collected quotes to safety work.
// It must not depend on a model or on an entry request's data/health assertions.
type IncubationSafetySource interface {
	Quotes(context.Context, []string, time.Time) (map[string]account.IncubationQuote, error)
}

// IncubationSafetyPolicy fixes the worker's trading universe and maximum
// continuous holding time. Fees reserve the total cost of each protective order.
// Configure it in the service, independently of strategy/cycle/model input.
type IncubationSafetyPolicy struct {
	Symbols        []string
	MaximumHolding time.Duration
	Fees           map[string]string
}

// IncubationSafetyWorker reconciles one book/account and enforces a deterministic
// protective policy without invoking strategies. Evidence exists only while Run
// is active, after a successful cycle, and expires on missed progress or failure.
// It is deliberately not a serializable health attestation or a durable grant.
type IncubationSafetyWorker struct {
	runner     IncubationRunner
	source     IncubationSafetySource
	policy     IncubationSafetyPolicy
	interval   time.Duration
	policyHash string
	mu         sync.Mutex
	ctx        context.Context
	running    bool
	check      workhealth.Check
	config     account.CappedConfig
	// turn is held for each safety cycle and each entry cycle of its runner.
	// They share one paper client, which refuses a second request in flight.
	turn chan struct{}
}

// incubationSafetyScope is the live protective scope of one completed cycle.
// It intentionally describes retained exposure, not the configured universe:
// a configured symbol with no holding and no pending order cannot prevent
// safety work for a different retained position.
type incubationSafetyScope struct {
	covered, uncovered []string
}

// NewIncubationSafetyWorker prepares a book-specific worker. Run must be started
// by the service; constructing a worker alone cannot admit new risk.
func NewIncubationSafetyWorker(r IncubationRunner, source IncubationSafetySource, policy IncubationSafetyPolicy, interval time.Duration) (*IncubationSafetyWorker, error) {
	if r.Store == nil || r.Broker == nil || r.BookID == "" || source == nil || interval < 100*time.Millisecond || interval > time.Minute || policy.MaximumHolding <= 0 || len(policy.Symbols) == 0 || len(policy.Symbols) > 64 {
		return nil, errors.New("invalid incubation safety worker configuration")
	}
	policy.Symbols = slices.Clone(policy.Symbols)
	slices.Sort(policy.Symbols)
	fees := map[string]string{}
	for i, symbol := range policy.Symbols {
		if symbol == "" || i > 0 && symbol == policy.Symbols[i-1] || policy.Fees[symbol] == "" {
			return nil, errors.New("distinct safety symbols and protective fee reserves required")
		}
		if !incubationSafetyFee.MatchString(policy.Fees[symbol]) {
			return nil, errors.New("invalid protective fee reserve")
		}
		fees[symbol] = policy.Fees[symbol]
	}
	policy.Fees = fees
	raw, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	r.Safety = nil
	return &IncubationSafetyWorker{runner: r, source: source, policy: policy, interval: interval, policyHash: hex.EncodeToString(hash[:]), turn: make(chan struct{}, 1)}, nil
}

// take waits for the turn on this worker's paper client. A runner with no
// worker, or with its own client, shares no turn.
func (w *IncubationSafetyWorker) take(ctx context.Context, broker cappedbook.Broker) (func(), error) {
	if w == nil || !reflect.ValueOf(broker).Comparable() || !reflect.ValueOf(w.runner.Broker).Comparable() || broker != w.runner.Broker {
		return func() {}, nil
	}
	select {
	case w.turn <- struct{}{}:
		return func() { <-w.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Run immediately performs safety work, then polls until cancellation. The
// caller owns the goroutine and must cancel and join it on service shutdown.
// A second Run on the same object is rejected rather than replacing its owner.
func (w *IncubationSafetyWorker) Run(ctx context.Context, clock Clock) error {
	if clock == nil {
		return errors.New("safety worker clock required")
	}
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return errors.New("safety worker already running")
	}
	w.running, w.ctx = true, ctx
	w.mu.Unlock()
	pending := [2]pendingFailure{}
	capabilities := operational.BookWorkerCapabilities
	defer func() {
		w.mu.Lock()
		w.running = false
		w.check = healthCheck(false, "book_safety_worker_stopped", clock.Now())
		w.mu.Unlock()
		for i, capability := range capabilities {
			recordBookWorkerCycle(context.Background(), w.runner.Store, w.runner.BookID, capability, clock, w.interval, nil, true, &pending[i])
		}
	}()
	for ctx.Err() == nil {
		// Take the turn first: an entry cycle in progress keeps the prior
		// evidence, and one that starts now waits for this cycle's result.
		release, err := w.take(ctx, w.runner.Broker)
		if err != nil {
			return err
		}
		// Do not keep a prior success live while this cycle is blocked on I/O.
		w.mu.Lock()
		w.check = healthCheck(false, "book_safety_cycle_in_progress", clock.Now())
		w.mu.Unlock()
		observedAt := clock.Now()
		cycleCtx, cancel := context.WithTimeout(ctx, time.Minute)
		state, scope, err := w.cycleScope(cycleCtx, clock)
		err = errors.Join(err, cycleCtx.Err())
		cancel()
		at := observedAt
		check := healthCheck(err == nil, "book_safety_workers_current", at, "book:"+w.runner.BookID, "paper_account:"+state.Config.BrokerAccountID, "safety_policy:"+w.policyHash, fmt.Sprintf("covered_version:%d", state.Version))
		check.ExpiresAt = at.Add(10*time.Second + 3*w.interval)
		if err != nil {
			check.Code = "book_safety_cycle_failed"
			slog.Error("incubation safety cycle failed", "book", w.runner.BookID, "error", err)
		}
		for i, capability := range capabilities {
			recordBookWorkerCycleCoverage(ctx, w.runner.Store, w.runner.BookID, capability, clock, w.interval, err, false, scope.covered, scope.uncovered, &pending[i])
		}
		w.mu.Lock()
		w.check, w.config = check, state.Config
		w.mu.Unlock()
		release()
		if err := clock.Wait(ctx, w.interval); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Readiness inspects this worker's existing book-specific evidence. It does not
// execute a cycle, renew a clock, or grant admission to an entry request.
func (w *IncubationSafetyWorker) Readiness(ctx context.Context, at time.Time, marks map[string]string) workhealth.Check {
	if w == nil {
		return healthCheck(false, "book_safety_coverage_unavailable", at)
	}
	state, err := w.runner.Store.CappedBook(ctx, w.runner.BookID)
	if err != nil {
		return healthCheck(false, "book_safety_state_unavailable", at)
	}
	return w.coverageWithClock(ctx, w.runner.Store, state, func() time.Time { return at }, marks)
}

func (w *IncubationSafetyWorker) coverage(store IncubationStore, state account.CappedState, at time.Time, marks map[string]string) workhealth.Check {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return w.coverageWithClock(ctx, store, state, func() time.Time { return at }, marks)
}

// Fetch retained forward pins before taking the final live worker snapshot.
// A slow read cannot preserve withdrawn coverage or extend a protection clock.
func (w *IncubationSafetyWorker) coverageWithClock(ctx context.Context, store IncubationStore, state account.CappedState, now func() time.Time, marks map[string]string) workhealth.Check {
	at := now()
	first := w.coverageSnapshot(store, state, at, marks)
	if !first.Ready {
		return first
	}
	// A flat safety heartbeat proves only that there was no retained obligation
	// to quote. Before a new entry can rely on it, independently prove that the
	// proposed symbols have current source coverage too.
	requested := make([]string, 0, len(marks))
	for symbol := range marks {
		requested = append(requested, symbol)
	}
	slices.Sort(requested)
	var expires time.Time
	if len(requested) > 0 {
		quotes, failures := w.readSafetyQuotes(ctx, requested, at)
		// Only the service clock can advance admission. A receipt from
		// the future must fail validation, even if all symbols agree.
		at = now()
		// ValidateIncubationQuote accepts exactly one minute of age.
		// Work health uses an exclusive expiry.
		for _, quote := range quotes {
			if expiry := quote.OccurredAt.Add(time.Minute + time.Nanosecond); expires.IsZero() || expiry.Before(expires) {
				expires = expiry
			}
		}
		scope, err := validateSafetyQuotes(requested, quotes, failures, at.Add(-time.Minute-time.Nanosecond), at, time.Time{})
		if err != nil {
			check := healthCheck(false, "book_safety_quote_unavailable", at)
			for _, symbol := range scope.uncovered {
				check.EvidenceRefs = append(check.EvidenceRefs, "symbol:"+symbol)
			}
			return check
		}
	}
	bindings := account.ForwardBindings(state)
	type pin struct {
		record forward.Record
		opened time.Time
		n      int64
	}
	var pins []pin
	snap, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		return healthCheck(false, "book_safety_state_unavailable", at)
	}
	for sleeve, id := range bindings {
		if account.Qualification(state, sleeve) != nil {
			continue
		}
		opened, err := account.ForwardHoldingOpened(state, sleeve, at)
		if err != nil {
			return healthCheck(false, "book_safety_state_unavailable", at)
		}
		pending := false
		for _, order := range snap.Pending {
			if order.SleeveID == sleeve && !order.ReduceOnly {
				pending = true
			}
		}
		if opened.IsZero() && !pending {
			continue
		}
		fs, ok := store.(forward.Store)
		if !ok {
			return healthCheck(false, "book_safety_forward_unavailable", at)
		}
		record, err := fs.ForwardDeclaration(ctx, id)
		if err != nil {
			return healthCheck(false, "book_safety_forward_unavailable", at)
		}
		n, err := store.StrategyTrialSearchTotal(ctx, record.Declaration.Family)
		if err != nil {
			return healthCheck(false, "book_safety_forward_search_unavailable", at)
		}
		pins = append(pins, pin{record, opened, n})
	}
	at = now()
	live := w.coverageSnapshot(store, state, at, marks)
	if !live.Ready {
		return live
	}
	if !expires.IsZero() && expires.Before(live.ExpiresAt) {
		if !at.Before(expires) {
			return healthCheck(false, "book_safety_quote_expired", at)
		}
		live.ExpiresAt = expires
	}
	for _, p := range pins {
		clocks := p.record.Clocks(at, p.n, p.opened)
		if !clocks.OutcomeOpen || clocks.HoldExpired {
			return healthCheck(false, "book_safety_protection_due", at, "forward:"+p.record.Declaration.ID)
		}
		deadline := p.record.Declaration.OutcomeDeadline
		if !p.opened.IsZero() {
			if holding := p.record.Declaration.HoldLimit(p.opened); holding.Before(deadline) {
				deadline = holding
			}
		}
		if deadline.Before(live.ExpiresAt) {
			live.ExpiresAt = deadline
		}
	}
	if err := ctx.Err(); err != nil {
		return healthCheck(false, "book_safety_observation_cancelled", at)
	}
	return live
}

func (w *IncubationSafetyWorker) coverageSnapshot(store IncubationStore, state account.CappedState, at time.Time, marks map[string]string) workhealth.Check {
	if w == nil {
		return healthCheck(false, "book_safety_coverage_unavailable", time.Time{})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	check := w.check
	check.EvidenceRefs = slices.Clone(check.EvidenceRefs)
	if !w.running || w.ctx.Err() != nil {
		return healthCheck(false, "book_safety_worker_stopped", at)
	}
	// Identical book IDs/configuration in another store do not share a worker.
	// Comparable instance identity also supports service decorators, without
	// accepting a caller-defined string scope or traversing wrapper internals.
	if !reflect.ValueOf(store).Comparable() || !reflect.ValueOf(w.runner.Store).Comparable() || store != w.runner.Store {
		return healthCheck(false, "book_safety_store_mismatch", at)
	}
	if !check.Ready {
		return check
	}
	if !state.Config.Equal(w.config) || state.Config.ID != w.runner.BookID || state.Config.BrokerAccountID != w.runner.Broker.PaperAccountID() {
		return healthCheck(false, "book_safety_association_mismatch", at)
	}
	if at.Before(check.At) || at.After(check.ExpiresAt) {
		return healthCheck(false, "book_safety_evidence_expired", check.At)
	}
	// The universal policy applies to every sleeve, including newly admitted ones,
	// but only within this service-configured universe. Check proposed and retained
	// assets; an entry request cannot extend the safety worker's responsibility.
	for symbol := range marks {
		if !slices.Contains(w.policy.Symbols, symbol) {
			return healthCheck(false, "book_safety_symbol_uncovered", at, "symbol:"+symbol)
		}
	}
	for _, event := range state.Events {
		if event.Order != nil && !slices.Contains(w.policy.Symbols, event.Order.Symbol) {
			return healthCheck(false, "book_safety_symbol_uncovered", at, "symbol:"+event.Order.Symbol)
		}
	}
	snap, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		return healthCheck(false, "book_safety_state_unavailable", at)
	}
	for _, order := range snap.Pending {
		if !order.ReduceOnly && !at.Before(order.At.Add(w.policy.MaximumHolding)) {
			return healthCheck(false, "book_safety_protection_due", at, "order:"+order.ID)
		}
	}
	roster, err := account.PortfolioRoster(state)
	if err != nil {
		return healthCheck(false, "book_safety_state_unavailable", at)
	}
	for sleeve, owner := range roster {
		opened, err := account.ForwardHoldingOpened(state, sleeve, at)
		if err != nil {
			return healthCheck(false, "book_safety_state_unavailable", at)
		}
		if w.holdingDue(state, sleeve, opened, at) || snap.Risk.Breakers[owner.StrategyID] || snap.Risk.Retired[owner.StrategyID] || account.ReviewExitRequired(state, sleeve, owner.StrategyID, at) {
			return healthCheck(false, "book_safety_protection_due", at, "sleeve:"+sleeve)
		}
	}
	return check
}

// holdingDue reports whether a sleeve has held its position past the
// policy's maximum holding. A qualified sleeve has no time limit: it holds as
// long as its rule says, and its breakers, retirement, daily reviews and the
// book's brakes still apply. A demoted or retired sleeve is no longer
// qualified, so the limit applies to it again.
func (w *IncubationSafetyWorker) holdingDue(state account.CappedState, sleeve string, opened, at time.Time) bool {
	return !opened.IsZero() && !at.Before(opened.Add(w.policy.MaximumHolding)) && account.Qualification(state, sleeve) == nil
}

// cycle retains the historic test and internal-call contract. Run uses
// cycleScope so it can persist the precise covered/uncovered protective scope.
func (w *IncubationSafetyWorker) cycle(ctx context.Context, clock Clock) (account.CappedState, error) {
	state, _, err := w.cycleScope(ctx, clock)
	return state, err
}

func incubationSafetyRetainedMarks(state account.CappedState) map[string]string {
	marks := map[string]string{}
	for _, event := range state.Events {
		if event.Incubation == nil {
			continue
		}
		for symbol, mark := range incubationMarks(event.Incubation.Quotes) {
			marks[symbol] = mark
		}
	}
	return marks
}

// incubationSafetySymbols returns only symbols that still carry an obligation:
// a non-zero owned position or a pending venue order. Historical, closed, and
// merely configured symbols do not need a fresh safety quote.
func incubationSafetySymbols(state account.CappedState, at time.Time, marks map[string]string) ([]string, error) {
	snap, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for symbol, quantity := range snap.Positions {
		if quantity != "0.000000000" {
			set[symbol] = true
		}
	}
	for _, order := range snap.Pending {
		set[order.Symbol] = true
	}
	symbols := make([]string, 0, len(set))
	for symbol := range set {
		symbols = append(symbols, symbol)
	}
	slices.Sort(symbols)
	return symbols, nil
}

// readSafetyQuotes asks the independently collected source one retained symbol
// at a time. A malformed response for one symbol is deliberately contained so
// a different held position can still be reconciled and protected.
func (w *IncubationSafetyWorker) readSafetyQuotes(ctx context.Context, symbols []string, at time.Time) (map[string]account.IncubationQuote, map[string]error) {
	quotes := make(map[string]account.IncubationQuote, len(symbols))
	failures := map[string]error{}
	for _, symbol := range symbols {
		got, err := w.source.Quotes(ctx, []string{symbol}, at)
		if err != nil {
			failures[symbol] = err
			continue
		}
		quote, ok := got[symbol]
		if !ok || quote.Symbol != symbol {
			failures[symbol] = errors.New("safety quote missing or misbound")
			continue
		}
		quotes[symbol] = quote
	}
	return quotes, failures
}

func validateSafetyQuotes(symbols []string, quotes map[string]account.IncubationQuote, failures map[string]error, decision, execution time.Time, newerThan time.Time) (incubationSafetyScope, error) {
	scope := incubationSafetyScope{}
	cycleErrors := make([]error, 0, len(symbols))
	for _, symbol := range symbols {
		if err := failures[symbol]; err != nil {
			scope.uncovered = append(scope.uncovered, symbol)
			cycleErrors = append(cycleErrors, &workerFailure{cause: fmt.Errorf("safety quote %s unavailable: %w", symbol, err), ref: "symbol:" + symbol})
			continue
		}
		quote, ok := quotes[symbol]
		if !ok || quote.Symbol != symbol {
			scope.uncovered = append(scope.uncovered, symbol)
			cycleErrors = append(cycleErrors, &workerFailure{cause: fmt.Errorf("safety quote %s missing or misbound", symbol), ref: "symbol:" + symbol})
			continue
		}
		if !newerThan.IsZero() && !quote.OccurredAt.After(newerThan) {
			scope.uncovered = append(scope.uncovered, symbol)
			cycleErrors = append(cycleErrors, &workerFailure{cause: fmt.Errorf("safety quote %s did not advance after protective decision", symbol), ref: "symbol:" + symbol})
			continue
		}
		if err := account.ValidateIncubationQuote(quote, decision, execution); err != nil {
			scope.uncovered = append(scope.uncovered, symbol)
			cycleErrors = append(cycleErrors, &workerFailure{cause: fmt.Errorf("safety quote %s invalid: %w", symbol, err), ref: "symbol:" + symbol})
			continue
		}
		bidSize, bidOK := new(big.Rat).SetString(quote.BidQuantity)
		askSize, askOK := new(big.Rat).SetString(quote.AskQuantity)
		if !bidOK || !askOK || bidSize.Sign() <= 0 || askSize.Sign() <= 0 {
			scope.uncovered = append(scope.uncovered, symbol)
			cycleErrors = append(cycleErrors, &workerFailure{cause: fmt.Errorf("safety quote %s has no displayed executable size", symbol), ref: "symbol:" + symbol})
			continue
		}
		scope.covered = append(scope.covered, symbol)
	}
	return scope, errors.Join(cycleErrors...)
}

func safetyScopeQuotes(quotes map[string]account.IncubationQuote, scope incubationSafetyScope) map[string]account.IncubationQuote {
	out := make(map[string]account.IncubationQuote, len(scope.covered))
	for _, symbol := range scope.covered {
		out[symbol] = quotes[symbol]
	}
	return out
}

func mergeSafetyScopes(current, next incubationSafetyScope, rechecked []string) incubationSafetyScope {
	recheckedSet := map[string]bool{}
	for _, symbol := range rechecked {
		recheckedSet[symbol] = true
	}
	out := incubationSafetyScope{}
	for _, symbol := range current.covered {
		if !recheckedSet[symbol] {
			out.covered = append(out.covered, symbol)
		}
	}
	out.covered = append(out.covered, next.covered...)
	slices.Sort(out.covered)
	seen := map[string]bool{}
	for _, symbol := range append(slices.Clone(current.uncovered), next.uncovered...) {
		if !seen[symbol] {
			seen[symbol] = true
			out.uncovered = append(out.uncovered, symbol)
		}
	}
	slices.Sort(out.uncovered)
	return out
}

func safetyUncoveredSleeves(state account.CappedState, snap account.CappedSnapshot, roster map[string]allocation.Sleeve, uncovered []string) (map[string]bool, error) {
	set := map[string]bool{}
	for _, symbol := range uncovered {
		set[symbol] = true
	}
	result := map[string]bool{}
	for sleeve := range roster {
		for symbol := range set {
			held, err := account.SleeveHolding(state, sleeve, symbol)
			if err != nil {
				return nil, err
			}
			if held.Sign() != 0 {
				result[sleeve] = true
				continue
			}
			for _, pending := range snap.Pending {
				if pending.SleeveID == sleeve && pending.Symbol == symbol {
					result[sleeve] = true
					break
				}
			}
		}
	}
	return result, nil
}

func (w *IncubationSafetyWorker) cycleScope(ctx context.Context, clock Clock) (account.CappedState, incubationSafetyScope, error) {
	state, err := w.runner.Store.CappedBook(ctx, w.runner.BookID)
	if err != nil {
		return account.CappedState{}, incubationSafetyScope{}, err
	}
	if followBookOnly(state) {
		return account.CappedState{}, incubationSafetyScope{}, errBookFollows
	}
	at := clock.Now()
	marks := incubationSafetyRetainedMarks(state)
	symbols, err := incubationSafetySymbols(state, at, marks)
	if err != nil {
		return state, incubationSafetyScope{}, err
	}
	c := cappedbook.Client{Store: w.runner.Store, Broker: w.runner.Broker, BookID: w.runner.BookID}
	if len(symbols) == 0 {
		state, err = c.SyncState(ctx, at, marks)
		return state, incubationSafetyScope{}, err
	}
	quotes, failures := w.readSafetyQuotes(ctx, symbols, at)
	at = clock.Now()
	scope, quoteErr := validateSafetyQuotes(symbols, quotes, failures, at.Add(-time.Minute-time.Nanosecond), at, time.Time{})
	for symbol, mark := range incubationMarks(safetyScopeQuotes(quotes, scope)) {
		marks[symbol] = mark
	}
	state, err = c.SyncState(ctx, at, marks)
	if err != nil {
		return state, scope, errors.Join(quoteErr, err)
	}
	snap, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		return state, scope, errors.Join(quoteErr, err)
	}
	roster, err := account.PortfolioRoster(state)
	if err != nil {
		return state, scope, errors.Join(quoteErr, err)
	}
	fail := func(err error) (account.CappedState, incubationSafetyScope, error) {
		return state, scope, errors.Join(quoteErr, err)
	}
	uncoveredSleeves, err := safetyUncoveredSleeves(state, snap, roster, scope.uncovered)
	if err != nil {
		return fail(err)
	}
	// Book-wide breakers flatten everything; every other trigger is
	// per-sleeve. Collapsing them into one bool let one sleeve's breaker or
	// expired declaration flatten unrelated sleeves sharing the book (#165).
	bookWide := snap.Halted || snap.Risk.Kill || snap.Risk.Paused || snap.Risk.ReduceOnly
	trigger := map[string]bool{}
	openedBySleeve := map[string]time.Time{}
	for _, order := range snap.Pending {
		if !order.ReduceOnly && !at.Before(order.At.Add(w.policy.MaximumHolding)) {
			trigger[order.SleeveID] = true
		}
	}
	bindings := account.ForwardBindings(state)
	for sleeve, owner := range roster {
		opened, err := account.ForwardHoldingOpened(state, sleeve, at)
		if err != nil {
			return fail(err)
		}
		openedBySleeve[sleeve] = opened
		if snap.Risk.Breakers[owner.StrategyID] || snap.Risk.Retired[owner.StrategyID] || account.ReviewExitRequired(state, sleeve, owner.StrategyID, at) || w.holdingDue(state, sleeve, opened, at) {
			trigger[sleeve] = true
		}
		id := bindings[sleeve]
		if id == "" {
			continue
		}
		// Skip unexposed sleeves exactly as coverageWithClock does: an
		// expired declaration on a flat sleeve must not flatten the book.
		pending := false
		for _, order := range snap.Pending {
			if order.SleeveID == sleeve && !order.ReduceOnly {
				pending = true
			}
		}
		if opened.IsZero() && !pending {
			continue
		}
		fs, ok := w.runner.Store.(forward.Store)
		if !ok {
			return fail(errors.New("safety forward storage unavailable"))
		}
		record, err := fs.ForwardDeclaration(ctx, id)
		if err != nil {
			return fail(err)
		}
		n, err := w.runner.Store.StrategyTrialSearchTotal(ctx, record.Declaration.Family)
		if errors.Is(err, strategytrial.ErrFamilyPending) {
			// Unknown multiplicity denies entry, never protective delivery.
			trigger[sleeve] = true
			continue
		}
		if err != nil {
			return fail(err)
		}
		if q := account.Qualification(state, sleeve); q != nil {
			if n != q.SearchTotal {
				trigger[sleeve] = true
			}
			continue
		}
		clocks := record.Clocks(at, n, opened)
		if !clocks.OutcomeOpen || clocks.HoldExpired {
			trigger[sleeve] = true
		}
	}
	// A missing or invalid quote may not make an unrelated retained owner
	// invisible. Keep the affected sleeve's obligation unresolved and attempt
	// only the independently covered sleeves. A book-wide brake becomes a set
	// of those safe per-sleeve exits for this cycle.
	if len(uncoveredSleeves) > 0 {
		if bookWide {
			for sleeve := range roster {
				if !uncoveredSleeves[sleeve] {
					trigger[sleeve] = true
				}
			}
			bookWide = false
		}
		for sleeve := range uncoveredSleeves {
			delete(trigger, sleeve)
		}
	}
	if !bookWide && len(trigger) == 0 {
		return state, scope, quoteErr
	}
	// Pending opening legs cannot be canceled by this broker contract. They remain
	// owned and reconciled; never claim successful protection while they can fill.
	unresolvedOpening := false
	for _, order := range snap.Pending {
		if !order.ReduceOnly && (bookWide || trigger[order.SleeveID]) {
			unresolvedOpening = true
		}
	}
	exposed := false
	if bookWide {
		for _, qty := range snap.Positions {
			if qty != "0.000000000" {
				exposed = true
			}
		}
	} else {
		for sleeve := range trigger {
			if !openedBySleeve[sleeve].IsZero() {
				exposed = true
			}
			for _, order := range snap.Pending {
				if order.SleeveID == sleeve && !order.ReduceOnly {
					exposed = true
				}
			}
		}
	}
	if !exposed {
		if unresolvedOpening {
			return fail(errors.New("safety has unresolved opening order"))
		}
		return state, scope, quoteErr
	}
	// Only a triggered sleeve needs a newer execution quote. An unrelated
	// covered position may keep its already-valid monitoring quote; waiting for
	// it here would let that symbol delay a protective sale that is ready now.
	required := []string{}
	for _, symbol := range scope.covered {
		needed := bookWide
		if !needed {
			for sleeve := range trigger {
				held, holdingErr := account.SleeveHolding(state, sleeve, symbol)
				if holdingErr != nil {
					return fail(holdingErr)
				}
				if held.Sign() != 0 {
					needed = true
					break
				}
				for _, pending := range snap.Pending {
					if pending.SleeveID == sleeve && pending.Symbol == symbol {
						needed = true
						break
					}
				}
				if needed {
					break
				}
			}
		}
		if needed {
			required = append(required, symbol)
		}
	}
	if len(required) == 0 {
		return state, scope, quoteErr
	}
	// The distributor waits for sleeves with pending legs, while independent
	// retained owners may still reduce. Never let an unresolved entry prevent
	// the runner from attempting those independent protective exits.
	// Execution quotes must be collected after the finalized protective
	// decision, just as in a normal incubation cycle.
	// Freeze the protective decision while a file/stream collector supplies a
	// genuinely newer observation. Re-reading its current snapshot is not a fill.
	quoteCtx, cancelQuotes := context.WithTimeout(ctx, 10*time.Second)
	defer cancelQuotes()
	var executionAt time.Time
	var executionQuotes map[string]account.IncubationQuote
	var executionErr error
	var executionScope incubationSafetyScope
	for {
		executionQuotes, failures = w.readSafetyQuotes(quoteCtx, required, clock.Now())
		executionAt = clock.Now()
		executionScope, err = validateSafetyQuotes(required, executionQuotes, failures, at, executionAt, at)
		executionErr = err
		if len(executionScope.covered) > 0 && executionAt.After(at) {
			quotes = safetyScopeQuotes(executionQuotes, executionScope)
			scope = mergeSafetyScopes(scope, executionScope, required)
			break
		}
		if err = clock.Wait(quoteCtx, 100*time.Millisecond); err != nil {
			return state, scope, errors.Join(quoteErr, executionErr, err)
		}
	}
	if len(executionScope.uncovered) > 0 {
		uncoveredSleeves, err = safetyUncoveredSleeves(state, snap, roster, executionScope.uncovered)
		if err != nil {
			return state, scope, errors.Join(quoteErr, executionErr, err)
		}
		if bookWide {
			for sleeve := range roster {
				if !uncoveredSleeves[sleeve] {
					trigger[sleeve] = true
				}
			}
			bookWide = false
		}
		for sleeve := range uncoveredSleeves {
			delete(trigger, sleeve)
		}
		if len(trigger) == 0 {
			return state, scope, errors.Join(quoteErr, executionErr)
		}
	}
	limits := map[string]string{}
	raw, err := json.Marshal(struct {
		Book    string
		Version int64
		At      time.Time
	}{w.runner.BookID, state.Version, executionAt})
	if err != nil {
		return state, scope, errors.Join(quoteErr, executionErr, err)
	}
	hash := sha256.Sum256(raw)
	req := IncubationRequest{ID: "safety-" + hex.EncodeToString(hash[:16]), InputSHA256: hex.EncodeToString(hash[:]), Protective: true, DecidedAt: at, ExecuteAt: executionAt, Quotes: quotes, Limits: limits, Fees: w.policy.Fees}
	if !bookWide {
		sleeves := make([]string, 0, len(trigger))
		for sleeve := range trigger {
			sleeves = append(sleeves, sleeve)
		}
		slices.Sort(sleeves)
		req.ProtectiveSleeves = sleeves
	}
	runner := w.runner
	runner.now = clock.Now
	protective, err := runner.protectivePlan(state, req)
	if err != nil {
		return state, scope, errors.Join(quoteErr, executionErr, err)
	}
	// Use the most adverse retained cost across owners so every sell can pass
	// the same model/limit fence as ordinary incubation. Round down to the
	// ledger's decimal precision; rounding up could cross the modeled price.
	maxSlip := new(big.Rat)
	for _, cost := range protective.Costs {
		_, slip, err := cost.Parse()
		if err != nil {
			return state, scope, errors.Join(quoteErr, executionErr, err)
		}
		if slip.Cmp(maxSlip) > 0 {
			maxSlip.Set(slip)
		}
	}
	for symbol, q := range quotes {
		bid, ok := new(big.Rat).SetString(q.Bid)
		if !ok {
			return state, scope, errors.Join(quoteErr, executionErr, errors.New("invalid protective quote"))
		}
		// Round down to the venue tick; an off-tick limit is rejected outright.
		price := alpaca.StockLimit(executioncost.Price(bid, maxSlip, false), false)
		if price.Sign() <= 0 {
			return state, scope, errors.Join(quoteErr, executionErr, errors.New("protective price below the venue tick"))
		}
		limits[symbol] = price.FloatString(4)
	}
	if _, err := runner.Run(ctx, req); err != nil {
		return state, scope, errors.Join(quoteErr, executionErr, err)
	}
	// Sending or queuing an exit is not proof that the protective obligation is
	// fulfilled. Reconcile again on the next cycle; keep new risk unavailable.
	return state, scope, errors.Join(quoteErr, executionErr, errors.New("safety protective exit awaiting reconciliation"))
}
