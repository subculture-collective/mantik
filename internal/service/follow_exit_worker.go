package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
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

// FollowExitWorker polls retained buy placements that have no exit yet,
// syncs their books through the shared exit core, and places the reduce-only
// exit only when a trigger holds (holding deadline passed, or the current
// bid is at or below the intent's stop). It never reposts: the core recovers
// by deterministic client order ID first, and a retained exit excludes the
// placement from later cycles. Quotes come from the independently collected
// safety quote source; the bid is the mark, so stops trigger conservatively
// and sell limits derive from the sellable price. The worker grants nothing
// beyond the already-recorded placement/intent chain it exits.
type FollowExitWorker struct {
	source IncubationSafetySource
	broker cappedbook.Broker
	fee    string

	mu            sync.RWMutex
	at            time.Time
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
// the worker's exit of one placement, so a lost response retries onto the
// same journal command instead of a competing alias.
func followExitSelectionID(placementID string) string {
	return "follow-exit-auto-" + workerplan.Digest([]byte("follow-exit-worker\x00" + placementID))[:32]
}

func (w *FollowExitWorker) Cycle(ctx context.Context, store followExitStore, now time.Time) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now = now.UTC()
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()

	var failures []error
	var failedRefs []string
	var lastCode string
	markFailed := func(placementID, code string, cause error) {
		if lastCode == "" {
			lastCode = code
		}
		failedRefs = append(failedRefs, "placement:"+placementID)
		failures = append(failures, fmt.Errorf("placement %s (%s): %w", placementID, code, cause))
	}

	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.at = now
		w.completed = now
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
	exited := make(map[string]bool, len(history.FollowExits))
	for _, exit := range history.FollowExits {
		exited[exit.PlacementID] = true
	}
	type candidate struct {
		placement socialwatch.FollowPlacement
		intent    socialwatch.FollowExecutionIntent
	}
	var candidates []candidate
	for _, placement := range history.FollowPlacements {
		intent, ok := intents[placement.IntentID]
		if !ok || intent.Side != "buy" || exited[placement.ID] {
			continue
		}
		candidates = append(candidates, candidate{placement, intent})
	}
	if len(candidates) == 0 {
		return nil
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if !a.placement.PlacedAt.Equal(b.placement.PlacedAt) {
			if a.placement.PlacedAt.Before(b.placement.PlacedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.placement.ID, b.placement.ID)
	})

	// One quote fetch per cycle for every symbol the candidate books can
	// need: the placements' symbols and every reserve/fill symbol already
	// in their books (sync snapshots reject missing marks).
	books := map[string]account.CappedState{}
	symbolSet := map[string]bool{}
	for _, c := range candidates {
		symbolSet[c.placement.Symbol] = true
		if _, loaded := books[c.placement.BookID]; loaded {
			continue
		}
		state, berr := store.CappedBook(ctx, c.placement.BookID)
		if berr != nil {
			continue // handled per placement below
		}
		books[c.placement.BookID] = state
		for _, e := range state.Events {
			if e.Order != nil {
				symbolSet[e.Order.Symbol] = true
			}
			if e.Fill != nil {
				symbolSet[e.Fill.Symbol] = true
			}
		}
	}
	symbols := make([]string, 0, len(symbolSet))
	for symbol := range symbolSet {
		symbols = append(symbols, symbol)
	}
	slices.Sort(symbols)

	quotes, qerr := w.source.Quotes(ctx, symbols, now)
	if qerr != nil {
		lastCode = "follow_exit_quotes_unavailable"
		for _, c := range candidates {
			failedRefs = append(failedRefs, "placement:"+c.placement.ID)
		}
		return qerr
	}
	marks := make(map[string]string, len(symbols))
	invalidSymbol := map[string]bool{}
	for _, symbol := range symbols {
		q, ok := quotes[symbol]
		if !ok || q.Symbol != symbol || account.ValidateIncubationQuote(q, now.Add(-time.Minute-time.Nanosecond), now) != nil {
			invalidSymbol[symbol] = true
			continue
		}
		marks[symbol] = q.Bid
	}
	bookUsable := func(bookID string) bool {
		state, ok := books[bookID]
		if !ok {
			return false
		}
		for _, e := range state.Events {
			var symbol string
			if e.Order != nil {
				symbol = e.Order.Symbol
			} else if e.Fill != nil {
				symbol = e.Fill.Symbol
			}
			if symbol != "" && invalidSymbol[symbol] {
				return false
			}
		}
		return true
	}

	for _, c := range candidates {
		placement, intent := c.placement, c.intent
		if _, loaded := books[placement.BookID]; !loaded {
			markFailed(placement.ID, "follow_exit_book_unavailable", fmt.Errorf("capped book %s unavailable", placement.BookID))
			continue
		}
		if !bookUsable(placement.BookID) || invalidSymbol[placement.Symbol] {
			markFailed(placement.ID, "follow_exit_quote_invalid", fmt.Errorf("fresh bid unavailable for %s", placement.Symbol))
			continue
		}
		// Cheap trigger pre-check avoids a book sync for placements that
		// are not due; the shared core re-derives the trigger before any
		// POST regardless.
		deadline := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
		due := !now.Before(deadline)
		if !due && intent.StopPriceCents != nil {
			if mark, ok := new(big.Rat).SetString(marks[placement.Symbol]); ok {
				stop := new(big.Rat).SetFrac(big.NewInt(*intent.StopPriceCents), big.NewInt(100))
				due = mark.Cmp(stop) <= 0
			}
		}
		if !due {
			continue
		}
		_, _, ferr := placeFollowExit(ctx, store, store, w.broker, placement, intent, followExitSelectionID(placement.ID), w.fee, marks, now)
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
				markFailed(placement.ID, "follow_exit_"+failure.Code, failure)
			}
			continue
		}
		markFailed(placement.ID, "follow_exit_recording_conflict", ferr)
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
	if w.at.IsZero() || now.Before(w.completed) || now.Sub(w.completed) > 2*time.Minute {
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
		if err := w.Cycle(cycleCtx, store, clock.Now()); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("follow exit cycle failed", "error", err)
		}
		cancel()
		if err := clock.Wait(ctx, FollowExitWorkerInterval); err != nil {
			return
		}
	}
}
