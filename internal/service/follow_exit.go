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

// placeFollowExit runs the one retained follow-exit placement shared by the
// HTTP route and FollowExitWorker: recovery lookup by the deterministic
// exit client order ID before any POST, capped-book sync, remaining-filled
// computation, trigger evaluation (holding deadline or stop), reduce-only
// sell through the reserved path, and retained recording. The caller owns
// resolving the placement/intent pair, the absence of a retained exit, the
// fee and the marks; this function grants nothing beyond it.
func placeFollowExit(ctx context.Context, backend storage.SocialWatchStore, bookStore storage.CappedBookStore, broker cappedbook.Broker, placement socialwatch.FollowPlacement, intent socialwatch.FollowExecutionIntent, selectionID, fee string, marks map[string]string, now time.Time) (socialwatch.FollowExit, socialwatch.Receipt, error) {
	exitClientID := socialwatch.FollowExitClientOrderID(placement.ID)
	deadline := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	markText, markOK := marks[placement.Symbol]
	mark, markValid := new(big.Rat).SetString(markText)
	trigger := func() (string, bool) {
		if !now.Before(deadline) {
			return "holding_deadline", true
		}
		if intent.StopPriceCents != nil && markValid {
			stop := new(big.Rat).SetFrac(big.NewInt(*intent.StopPriceCents), big.NewInt(100))
			if mark.Cmp(stop) <= 0 {
				return "stop_triggered", true
			}
		}
		return "", false
	}
	client := cappedbook.Client{Store: bookStore, Broker: broker, BookID: placement.BookID}
	recordExit := func(order alpaca.PaperOrder, reason, quantity string, limitCents int64) (socialwatch.FollowExit, socialwatch.Receipt, error) {
		cmd := socialwatch.FollowExitCommand{
			ID: selectionID, ReceiverID: placement.ReceiverID, PlacementID: placement.ID, PlacementSHA256: placement.SHA256,
			ClientOrderID: exitClientID, VenueOrderID: order.ID, VenueStatus: order.Status, Reason: reason,
			MarkPrice: markText, DeadlineAt: deadline, StopPriceCents: intent.StopPriceCents,
			Quantity: quantity, LimitPriceCents: limitCents, PlacedAt: now,
		}
		receipt, aerr := backend.ApplySocialCommand(ctx, socialwatch.Command{FollowExit: &cmd}, func() time.Time { return now })
		if aerr != nil {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, aerr
		}
		if receipt.Entry.FollowExit == nil {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, fmt.Errorf("follow exit recording returned no exit")
		}
		return receipt.Entry.FollowExit.Exit, receipt, nil
	}
	// Recovery first, as placement: never repost an existing exit.
	if existing, oerr := broker.Order(ctx, exitClientID); oerr == nil {
		if existing.ClientOrderID != exitClientID || existing.Symbol != placement.Symbol || existing.Side != "sell" {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "venue_exit_differs", Message: "venue exit order differs from placement"}
		}
		reason, due := trigger()
		if !due {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "exit_trigger_unavailable", Message: "existing exit cannot be attributed to a current trigger"}
		}
		_, limitCents, _, derr := socialwatch.DeriveExecutionTerms("sell", markText, intent.ProposedNotionalCents, intent.StopDistanceBPS)
		if derr != "" {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "exit_terms_unavailable", Message: "exit terms unavailable", DeriveReason: derr}
		}
		return recordExit(existing, reason, existing.Qty, limitCents)
	} else if !errors.Is(oerr, alpaca.ErrPaperNotSubmitted) {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "lookup_unavailable", Message: "venue lookup unavailable", Err: fmt.Errorf("venue lookup for follow exit %s: %w", exitClientID, oerr)}
	}
	if !markOK || !markValid || mark.Sign() <= 0 {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "mark_missing_or_invalid", Message: "exit mark unavailable"}
	}
	state, err := client.SyncState(ctx, now, marks)
	if err != nil {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "sync_unavailable", Message: "follow placement sync unavailable", Err: err}
	}
	view := followPlacementView(state, placement)
	filledQty, _ := new(big.Rat).SetString(view.FilledQuantity)
	if filledQty == nil || filledQty.Sign() <= 0 {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "no_remaining_position", Message: "no filled quantity to exit", View: &view}
	}
	// Subtract any fills already recorded for this exit's client order
	// (none on first exit; guards a partially recorded prior attempt).
	exitFilled := new(big.Rat)
	for _, e := range state.Events {
		if e.Kind == "fill" && e.Fill != nil && e.Fill.OrderID == exitClientID {
			if q, ok := new(big.Rat).SetString(e.Fill.Quantity); ok {
				exitFilled.Add(exitFilled, q)
			}
		}
	}
	remaining := new(big.Rat).Sub(filledQty, exitFilled)
	if remaining.Sign() <= 0 {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "no_remaining_position", Message: "no remaining position to exit", View: &view}
	}
	reason, due := trigger()
	if !due {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "exit_not_due", Message: "exit not due", View: &view, DeadlineAt: deadline, StopCents: intent.StopPriceCents, MarkPrice: markText}
	}
	_, limitCents, _, derr := socialwatch.DeriveExecutionTerms("sell", markText, intent.ProposedNotionalCents, intent.StopDistanceBPS)
	if derr != "" {
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "exit_terms_unavailable", Message: "exit terms unavailable", DeriveReason: derr}
	}
	quantity := remaining.FloatString(9)
	limit := fmt.Sprintf("%d.%02d", limitCents/100, limitCents%100)
	order := account.BookOrder{
		ID: exitClientID, Symbol: placement.Symbol, Quantity: quantity, Limit: limit, Side: "sell",
		Fee: fee, AllocationID: placement.ID, SleeveID: "copy-follow", StrategyID: "copy_follow",
		ReduceOnly: true, At: now,
	}
	placed, serr := client.SubmitReserved(ctx, order, marks)
	if serr != nil {
		if errors.Is(serr, alpaca.ErrPaperRejected) {
			return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "venue_rejected", Message: "venue rejected follow exit", VenueStatus: placed.Status, Err: serr}
		}
		return socialwatch.FollowExit{}, socialwatch.Receipt{}, &followExitFailure{Code: "placement_unavailable", Message: "follow exit placement unavailable", Err: serr}
	}
	return recordExit(placed, reason, quantity, limitCents)
}
