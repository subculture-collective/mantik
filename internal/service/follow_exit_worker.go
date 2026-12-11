package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const FollowExitWorkerCapability = "copy_follow_exit"
const FollowExitWorkerInterval = 30 * time.Second

// followExitStore is the store surface the exit worker needs: the retained
// social journal plus the capped books the placements reserved against.
type followExitStore interface {
	storage.SocialWatchStore
	storage.CappedBookStore
}

// FollowExitWorker polls retained buy placements that still have something to
// protect, syncs their books through the shared exit core, and places the
// reduce-only exit only when a trigger holds (holding deadline passed, or the
// current bid is at or below the intent's stop). It also retains a placement
// for an entry order that reached the venue without one. It never reposts: the
// core reads each placement's exit attempts from its book. Quotes come from the
// independently collected safety quote source, one symbol at a time, so a
// missing quote holds back only its own follows; the bid is the mark, so stops
// trigger conservatively and sell limits derive from the sellable price. The
// worker grants nothing beyond the already-recorded placement/intent chain it
// exits.
type FollowExitWorker struct {
	source IncubationSafetySource
	broker cappedbook.Broker
	fee    string

	mu            sync.RWMutex
	completed     time.Time
	failure       bool
	lastErrorCode string
	failedRefs    []string
}

func NewFollowExitWorker(source IncubationSafetySource, broker cappedbook.Broker, fee string) (*FollowExitWorker, error) {
	if source == nil || broker == nil || !followFeePattern.MatchString(fee) {
		return nil, errors.New("follow exit worker requires a quote source, paper broker and valid fee reserve")
	}
	return &FollowExitWorker{source: source, broker: broker, fee: fee}, nil
}

// followExitSelectionID derives the deterministic retained-selection ID for
// one exit attempt of one placement, so a lost response retries onto the same
// journal command instead of a competing alias.
func followExitSelectionID(placementID string, attempt int) string {
	seed := "follow-exit-worker\x00" + placementID
	if attempt > 1 {
		seed += "\x00" + strconv.Itoa(attempt)
	}
	return "follow-exit-auto-" + workerplan.Digest([]byte(seed))[:32]
}

// followExitRetryDelay spaces new attempts after failed ones, doubling from one
// worker interval to an hour. Each attempt adds events to a book that holds a
// limited number of them.
func followExitRetryDelay(attempt int) time.Duration {
	return min(FollowExitWorkerInterval<<min(attempt-1, 7), time.Hour)
}

// followBookMarks completes the fresh bids with the book's own last retained
// price for every other symbol it has traded. A book cannot be valued without
// all of them, and a missing quote for one holding must not stop the exit of
// another.
func followBookMarks(state account.CappedState, bids map[string]string) map[string]string {
	marks := map[string]string{}
	for _, e := range state.Events {
		if e.Order != nil && marks[e.Order.Symbol] == "" {
			marks[e.Order.Symbol] = e.Order.Limit
		}
		observed := e.Marks
		if e.RiskCheckpoint != nil {
			observed = e.RiskCheckpoint.Last.Marks
		}
		for symbol := range marks {
			if price := observed[symbol]; price != "" {
				marks[symbol] = price
			}
		}
	}
	for symbol := range marks {
		if bid := bids[symbol]; bid != "" {
			marks[symbol] = bid
		}
	}
	return marks
}

func (w *FollowExitWorker) Cycle(ctx context.Context, store followExitStore, clock Clock) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()

	var failures []error
	var failedRefs []string
	var lastCode string
	markFailed := func(ref, code string, cause error) {
		if lastCode == "" {
			lastCode = code
		}
		failedRefs = append(failedRefs, ref)
		failures = append(failures, fmt.Errorf("%s (%s): %w", ref, code, cause))
	}

	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.completed = clock.Now().UTC()
		w.failure = len(failures) > 0 || err != nil
		if lastCode != "" {
			w.lastErrorCode = lastCode
		} else if err != nil {
			w.lastErrorCode = "follow_exit_cycle_failed"
		} else {
			w.lastErrorCode = ""
		}
		w.failedRefs = failedRefs
	}()

	history, err := store.SocialHistory(ctx)
	if err != nil {
		lastCode = "social_history_unavailable"
		return err
	}
	intents := make(map[string]socialwatch.FollowExecutionIntent, len(history.FollowExecutionIntents))
	for _, intent := range history.FollowExecutionIntents {
		intents[intent.ID] = intent
	}
	placements := history.FollowPlacements
	placed := make(map[string]bool, len(placements))
	for _, placement := range placements {
		placed[placement.IntentID] = true
	}
	books := map[string]account.CappedState{}
	book := func(id string) (account.CappedState, error) {
		if state, ok := books[id]; ok {
			return state, nil
		}
		state, err := store.CappedBook(ctx, id)
		if err == nil {
			books[id] = state
		}
		return state, err
	}
	// An order whose placement was never recorded has no stop or deadline.
	for _, intent := range history.FollowExecutionIntents {
		if placed[intent.ID] {
			continue
		}
		state, berr := book(intent.BookID)
		if berr != nil {
			markFailed("intent:"+intent.ID, "follow_exit_book_unavailable", berr)
			continue
		}
		reserve := followReserve(state, socialwatch.FollowClientOrderID(intent.ID))
		if reserve == nil {
			continue
		}
		order, oerr := w.broker.Order(ctx, reserve.ID)
		if errors.Is(oerr, alpaca.ErrPaperNotSubmitted) || errors.Is(oerr, alpaca.ErrPaperRejected) {
			continue
		}
		if oerr != nil {
			markFailed("intent:"+intent.ID, "follow_exit_lookup_unavailable", oerr)
			continue
		}
		selectionID := "follow-placement-auto-" + workerplan.Digest([]byte("follow-exit-worker\x00" + intent.ID))[:32]
		receipt, rerr := retainFollowPlacement(ctx, store, intent, selectionID, order, reserve.At, clock.Now)
		if rerr != nil {
			markFailed("intent:"+intent.ID, "follow_exit_recording_conflict", rerr)
			continue
		}
		placements = append(placements, receipt.Entry.FollowPlacement.Placement)
	}
	slices.SortFunc(placements, func(a, b socialwatch.FollowPlacement) int {
		return cmp.Or(a.PlacedAt.Compare(b.PlacedAt), strings.Compare(a.ID, b.ID))
	})

	// Only a placement with something left to protect needs a quote.
	progressOf := func(placement socialwatch.FollowPlacement) (account.CappedState, followExitProgress, error) {
		state, err := book(placement.BookID)
		if err != nil {
			return state, followExitProgress{}, err
		}
		progress, err := followExitProgressOf(state, placement)
		return state, progress, err
	}
	var candidates []socialwatch.FollowPlacement
	quotes := map[string]account.IncubationQuote{}
	quoteErrors := map[string]error{}
	for _, placement := range placements {
		if intent, ok := intents[placement.IntentID]; !ok || intent.Side != "buy" {
			continue
		}
		_, progress, berr := progressOf(placement)
		if berr != nil {
			markFailed("placement:"+placement.ID, "follow_exit_book_unavailable", berr)
			continue
		}
		if progress.done() {
			continue
		}
		candidates = append(candidates, placement)
		symbol := placement.Symbol
		if _, fetched := quotes[symbol]; fetched || quoteErrors[symbol] != nil {
			continue
		}
		fetched, qerr := w.source.Quotes(ctx, []string{symbol}, clock.Now().UTC())
		if qerr != nil {
			quoteErrors[symbol] = qerr
			continue
		}
		quotes[symbol] = fetched[symbol]
	}
	// bidsAt keeps only quotes still fresh when they are used.
	bidsAt := func(now time.Time) map[string]string {
		bids := map[string]string{}
		for symbol, q := range quotes {
			if q.Symbol == symbol && account.ValidateIncubationQuote(q, now.Add(-time.Minute-time.Nanosecond), now) == nil {
				bids[symbol] = q.Bid
			}
		}
		return bids
	}

	for _, placement := range candidates {
		ref, intent := "placement:"+placement.ID, intents[placement.IntentID]
		// An earlier placement in this cycle may have moved the same book.
		delete(books, placement.BookID)
		state, progress, berr := progressOf(placement)
		if berr != nil {
			markFailed(ref, "follow_exit_book_unavailable", berr)
			continue
		}
		if progress.done() {
			continue
		}
		// Each placement reads its own clock. A fill can land after an earlier
		// exit in this cycle, and the book refuses commands dated before it.
		now := clock.Now().UTC()
		bids := bidsAt(now)
		bid := bids[placement.Symbol]
		if bid == "" {
			markFailed(ref, "follow_exit_quote_invalid", errors.Join(fmt.Errorf("fresh bid unavailable for %s", placement.Symbol), quoteErrors[placement.Symbol]))
			continue
		}
		// Cheap trigger pre-check avoids a book sync for placements that
		// are not due; the shared core re-derives the trigger before any
		// POST regardless. A working exit is synced until it ends.
		if _, due := followExitTrigger(placement, intent, bid, now); !due && !progress.Live {
			continue
		}
		if progress.Attempt > 0 && !progress.Live {
			if retry := progress.Reserve.At.Add(followExitRetryDelay(progress.Attempt)); now.Before(retry) {
				markFailed(ref, "follow_exit_retry_wait", fmt.Errorf("exit attempt %d left shares; next attempt at %s", progress.Attempt, retry.Format(time.RFC3339)))
				continue
			}
		}
		_, _, ferr := placeFollowExit(ctx, store, store, w.broker, placement, intent, history.FollowExits, followExitSelectionID(placement.ID, 1), w.fee, followBookMarks(state, bids), now)
		if ferr == nil {
			continue
		}
		var failure *followExitFailure
		if errors.As(ferr, &failure) {
			switch failure.Code {
			case "exit_not_due", "no_remaining_position":
				// Still pending a fill, or the trigger stopped holding
				// between quote fetch and placement: retry next cycle.
				continue
			default:
				markFailed(ref, "follow_exit_"+failure.Code, failure)
			}
			continue
		}
		markFailed(ref, "follow_exit_recording_conflict", ferr)
	}
	return errors.Join(failures...)
}

// Readiness reports whether the follow-exit worker is configured, current,
// and free of placement failures.
func (w *FollowExitWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	capability := domain.CapabilityReadiness{
		Status:       "not_configured",
		Code:         "follow_exit_not_configured",
		EvidenceRefs: []string{},
	}
	if w == nil {
		return capability
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.completed.IsZero() || now.Before(w.completed) || now.Sub(w.completed) > 2*time.Minute {
		capability.Status = "degraded"
		capability.Code = "follow_exit_stale"
		return capability
	}
	if w.failure {
		capability.Status = "degraded"
		capability.Code = w.lastErrorCode
		if capability.Code == "" {
			capability.Code = "follow_exit_cycle_failed"
		}
		capability.EvidenceRefs = append([]string(nil), w.failedRefs...)
		return capability
	}
	capability.Ready = true
	capability.Status = "ready"
	capability.Code = "follow_exit_current"
	return capability
}

// Run polls candidate placements immediately and repeats every 30 seconds.
func (w *FollowExitWorker) Run(ctx context.Context, store followExitStore, clock Clock) {
	for ctx.Err() == nil {
		cycleCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
		if err := w.Cycle(cycleCtx, store, clock); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("follow exit cycle failed", "error", err)
		}
		cancel()
		if err := clock.Wait(ctx, FollowExitWorkerInterval); err != nil {
			return
		}
	}
}
