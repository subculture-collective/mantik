package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// followExitFailure is a classified refusal from placeFollowExit. Code is a
// stable machine-readable reason; Message carries the operator-facing text
// the HTTP route has always returned. Callers that are not HTTP (the exit
// worker) treat exit_not_due and no_remaining_position as skips and every
// other code as a placement failure. A nil *followExitFailure returned
// alongside a plain error means the failure came from refusal-free layers
// (the social journal append) and keeps its original error identity.
type followExitFailure struct {
	Code         string
	Message      string
	Err          error
	View         *FollowPlacementView
	DeadlineAt   time.Time
	StopCents    *int64
	MarkPrice    string
	DeriveReason string
	VenueStatus  string
}

func (e *followExitFailure) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Message
}

func (e *followExitFailure) Unwrap() error { return e.Err }

// followExitProgress is one placement's exit state, read from its capped book.
// The book reserves every order before its POST, so it is the one record of
// attempts that survives a crash.
type followExitProgress struct {
	Attempt   int                 // newest exit attempt; 0 before the first
	Reserve   account.BookCommand // that attempt's reservation
	Live      bool                // that attempt may still be working at the venue
	EntryLive bool                // the entry may still fill
	Remaining *big.Rat            // shares this placement may still sell
	Own       *big.Rat            // shares it bought less its own exits' fills
}

// done reports that nothing is left to protect: the entry cannot fill any more,
// no exit is working, and no shares remain.
func (p followExitProgress) done() bool {
	return !p.EntryLive && !p.Live && p.Remaining.Sign() <= 0
}

// followPlacementFinished reports that a buy placement can never need another
// exit: nothing of its own is working, and either its own exits sold what it
// bought or the follow sleeve's fills hold no shares of the symbol. Unlike
// done, it ignores the sleeve's other open sells, which may still be
// cancelled and leave these shares held.
func followPlacementFinished(state account.CappedState, placement socialwatch.FollowPlacement, p followExitProgress) (bool, error) {
	if p.EntryLive || p.Live {
		return false, nil
	}
	if p.Own.Sign() <= 0 {
		return true, nil
	}
	held, err := account.SleeveHolding(state, followSleeve, placement.Symbol)
	if err != nil {
		return false, err
	}
	return held.Sign() <= 0, nil
}

func followExitProgressOf(state account.CappedState, placement socialwatch.FollowPlacement) (followExitProgress, error) {
	reserves, closed, fills := map[string]account.BookCommand{}, map[string]bool{}, map[string]*big.Rat{}
	for _, e := range state.Events {
		switch e.Kind {
		case "reserve", "portfolio_reserve":
			reserves[e.Order.ID] = e
		case "reject", "release":
			closed[e.OrderID] = true
		case "fill":
			q, ok := new(big.Rat).SetString(e.Fill.Quantity)
			if !ok {
				return followExitProgress{}, errors.New("invalid retained fill quantity")
			}
			if old := fills[e.Fill.OrderID]; old != nil {
				q.Add(q, old)
			}
			fills[e.Fill.OrderID] = q
		}
	}
	out := followExitProgress{Remaining: new(big.Rat)}
	if _, reserved := reserves[placement.ClientOrderID]; reserved {
		out.EntryLive = !closed[placement.ClientOrderID]
	}
	if q := fills[placement.ClientOrderID]; q != nil {
		out.Remaining.Set(q)
	}
	for n := 1; ; n++ {
		id := socialwatch.FollowExitClientOrderID(placement.ID, n)
		reserve, reserved := reserves[id]
		if !reserved {
			break
		}
		out.Attempt, out.Reserve, out.Live = n, reserve, !closed[id]
		if q := fills[id]; q != nil {
			out.Remaining.Sub(out.Remaining, q)
		}
	}
	out.Own = new(big.Rat).Set(out.Remaining)
	if out.Remaining.Sign() <= 0 {
		return out, nil
	}
	// A copied sale may already have sold some of these shares.
	available, err := account.SleeveAvailable(state, followSleeve, placement.Symbol)
	if err != nil {
		return followExitProgress{}, err
	}
	if out.Remaining.Cmp(available) > 0 {
		out.Remaining = available
	}
	return out, nil
}

// followExitTrigger reports why a placement is due to exit at a clock and mark.
func followExitTrigger(placement socialwatch.FollowPlacement, intent socialwatch.FollowExecutionIntent, mark string, at time.Time) (string, bool) {
	if !at.Before(followExitDeadline(placement, intent)) {
		return "holding_deadline", true
	}
	if price, ok := new(big.Rat).SetString(mark); ok && intent.StopPriceCents != nil && price.Cmp(big.NewRat(*intent.StopPriceCents, 100)) <= 0 {
		return "stop_triggered", true
	}
	return "", false
}

func followExitDeadline(placement socialwatch.FollowPlacement, intent socialwatch.FollowExecutionIntent) time.Time {
	return placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
}

// placeFollowExit runs the one retained follow-exit placement shared by the
// HTTP route and FollowExitWorker: capped-book sync, then either retention of
// the exit already working at the venue, or a new reduce-only sell of the
// remaining filled quantity when a trigger (holding deadline or stop) holds.
// Each exit order is a numbered attempt. A new one starts only after the sync
// has proved the previous one terminal, so two are never live, and its
// reservation is in the book before the POST, so a restart finds it. A returned
// exit with an empty receipt was already retained. The caller owns resolving
// the placement/intent pair, the retained exits, the fee and the marks; this
// function grants nothing beyond them.
func placeFollowExit(ctx context.Context, backend storage.SocialWatchStore, bookStore storage.CappedBookStore, broker cappedbook.Broker, placement socialwatch.FollowPlacement, intent socialwatch.FollowExecutionIntent, retained []socialwatch.FollowExit, selectionID, fee string, marks map[string]string, now time.Time) (socialwatch.FollowExit, socialwatch.Receipt, error) {
	refuse := func(failure followExitFailure) (socialwatch.FollowExit, socialwatch.Receipt, error) {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &failure
	}
	// Every retained fact comes from the reservation, so a lost response is
	// recorded exactly as it would have been.
	record := func(attempt int, reserve account.BookCommand, venue alpaca.PaperOrder) (socialwatch.FollowExit, socialwatch.Receipt, error) {
		mark := reserve.Marks[placement.Symbol]
		reason, _ := followExitTrigger(placement, intent, mark, reserve.Order.At)
		_, limitCents, _, derr := socialwatch.DeriveExecutionTerms("sell", mark, intent.ProposedNotionalCents, intent.StopDistanceBPS)
		if derr != "" {
			return refuse(followExitFailure{Code: "exit_terms_unavailable", Message: "exit terms unavailable", DeriveReason: derr})
		}
		cmd := socialwatch.FollowExitCommand{
			ID: selectionID, ReceiverID: placement.ReceiverID, PlacementID: placement.ID, PlacementSHA256: placement.SHA256,
			ClientOrderID: reserve.Order.ID, VenueOrderID: venue.ID, VenueStatus: venue.Status, Reason: reason,
			MarkPrice: mark, DeadlineAt: followExitDeadline(placement, intent), StopPriceCents: intent.StopPriceCents,
			Quantity: reserve.Order.Quantity, LimitPriceCents: limitCents, PlacedAt: reserve.Order.At,
		}
		if attempt > 1 {
			// The caller's ID may already name the previous attempt.
			cmd.ID, cmd.Attempt = followExitSelectionID(placement.ID, attempt), attempt
		}
		receipt, err := backend.ApplySocialCommand(ctx, socialwatch.Command{FollowExit: &cmd}, func() time.Time { return now })
		if err != nil {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, err
		}
		if receipt.Entry.FollowExit == nil {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, errors.New("follow exit recording returned no exit")
		}
		return receipt.Entry.FollowExit.Exit, receipt, nil
	}
	markText := marks[placement.Symbol]
	if mark, ok := new(big.Rat).SetString(markText); !ok || mark.Sign() <= 0 {
		return refuse(followExitFailure{Code: "mark_missing_or_invalid", Message: "exit mark unavailable"})
	}
	client := cappedbook.Client{Store: bookStore, Broker: broker, BookID: placement.BookID}
	state, err := client.SyncState(ctx, now, marks)
	if err != nil {
		return refuse(followExitFailure{Code: "sync_unavailable", Message: "follow placement sync unavailable", Err: err})
	}
	progress, err := followExitProgressOf(state, placement)
	if err != nil {
		return refuse(followExitFailure{Code: "sync_unavailable", Message: "follow placement sync unavailable", Err: err})
	}
	if progress.Live {
		id := progress.Reserve.Order.ID
		for _, exit := range retained {
			if exit.ClientOrderID == id {
				return exit, socialwatch.Receipt{}, nil
			}
		}
		venue, err := broker.Order(ctx, id)
		if err != nil {
			return refuse(followExitFailure{Code: "lookup_unavailable", Message: "venue lookup unavailable", Err: fmt.Errorf("venue lookup for follow exit %s: %w", id, err)})
		}
		return record(progress.Attempt, progress.Reserve, venue)
	}
	view := followPlacementView(state, placement)
	if progress.Remaining.Sign() <= 0 {
		message := "no remaining position to exit"
		if progress.Attempt == 0 {
			message = "no filled quantity to exit"
		}
		return refuse(followExitFailure{Code: "no_remaining_position", Message: message, View: &view})
	}
	if _, due := followExitTrigger(placement, intent, markText, now); !due {
		return refuse(followExitFailure{Code: "exit_not_due", Message: "exit not due", View: &view, DeadlineAt: followExitDeadline(placement, intent), StopCents: intent.StopPriceCents, MarkPrice: markText})
	}
	_, limitCents, _, derr := socialwatch.DeriveExecutionTerms("sell", markText, intent.ProposedNotionalCents, intent.StopDistanceBPS)
	if derr != "" {
		return refuse(followExitFailure{Code: "exit_terms_unavailable", Message: "exit terms unavailable", DeriveReason: derr})
	}
	attempt := progress.Attempt + 1
	order := account.BookOrder{
		ID: socialwatch.FollowExitClientOrderID(placement.ID, attempt), Symbol: placement.Symbol, Quantity: progress.Remaining.FloatString(9),
		Limit: fmt.Sprintf("%d.%02d", limitCents/100, limitCents%100), Side: "sell",
		Fee: fee, AllocationID: placement.ID, SleeveID: followSleeve, StrategyID: "copy_follow",
		ReduceOnly: true, At: now,
	}
	placed, err := client.SubmitReserved(ctx, order, marks)
	if errors.Is(err, alpaca.ErrPaperRejected) {
		return refuse(followExitFailure{Code: "venue_rejected", Message: "venue rejected follow exit", VenueStatus: placed.Status, Err: err})
	}
	if err != nil {
		return refuse(followExitFailure{Code: "placement_unavailable", Message: "follow exit placement unavailable", Err: err})
	}
	return record(attempt, account.BookCommand{Order: &order, Marks: marks}, placed)
}
