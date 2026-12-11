package service

import (
	"context"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// FollowPlacementView enriches a retained placement with its derived
// capped-book status: filled quantity summed from retained fill events for
// the placement's client order, and a status derived from reserve, fill,
// reject and release events. The stored placement record is unchanged;
// derivation is read-time only.
type FollowPlacementView struct {
	socialwatch.FollowPlacement
	FilledQuantity string `json:"filled_quantity"`
	DerivedStatus  string `json:"derived_status"`
}

// DeriveFollowPlacementStatus computes filled quantity and status for one
// placement from a capped book state. Unknown orders report "unknown".
func DeriveFollowPlacementStatus(state account.CappedState, placement socialwatch.FollowPlacement) (filled string, status string) {
	found := false
	total := new(big.Rat)
	rejected, released := false, false
	for _, e := range state.Events {
		switch e.Kind {
		case "reserve", "portfolio_reserve":
			if e.Order != nil && e.Order.ID == placement.ClientOrderID {
				found = true
			}
		case "fill":
			if e.Fill != nil && e.Fill.OrderID == placement.ClientOrderID {
				q, ok := new(big.Rat).SetString(e.Fill.Quantity)
				if ok {
					total.Add(total, q)
				}
				found = true
			}
		case "reject":
			if e.OrderID == placement.ClientOrderID {
				rejected = true
				found = true
			}
		case "release":
			if e.OrderID == placement.ClientOrderID {
				released = true
				found = true
			}
		}
	}
	if !found {
		return "0.000000000", "unknown"
	}
	filled = total.FloatString(9)
	want, ok := new(big.Rat).SetString(placement.Quantity)
	switch {
	case rejected:
		return filled, "rejected"
	case released && total.Sign() == 0:
		return filled, "released"
	case ok && total.Cmp(want) >= 0:
		return filled, "filled"
	case total.Sign() > 0:
		return filled, "partially_filled"
	default:
		return filled, "placed_pending_fill"
	}
}

func followPlacementView(state account.CappedState, placement socialwatch.FollowPlacement) FollowPlacementView {
	filled, status := DeriveFollowPlacementStatus(state, placement)
	return FollowPlacementView{FollowPlacement: placement, FilledQuantity: filled, DerivedStatus: status}
}

// retainFollowPlacement records a venue order as its intent's placement. Its
// own bounded context keeps a caller that has gone away from losing the record
// of an order that exists. placedAt is the book's reservation clock, so a late
// recovery does not extend the holding deadline.
func retainFollowPlacement(ctx context.Context, backend storage.SocialWatchStore, intent socialwatch.FollowExecutionIntent, selectionID string, order alpaca.PaperOrder, placedAt time.Time, now func() time.Time) (socialwatch.Receipt, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return backend.ApplySocialCommand(ctx, socialwatch.Command{FollowPlacement: &socialwatch.FollowPlacementCommand{
		ID: selectionID, ReceiverID: intent.ReceiverID, IntentID: intent.ID, IntentSHA256: intent.SHA256,
		ClientOrderID: socialwatch.FollowClientOrderID(intent.ID), VenueOrderID: order.ID, VenueStatus: order.Status, PlacedAt: placedAt,
	}}, now)
}

// followReserve returns the book's order for a client ID, unless the venue never
// created it.
func followReserve(state account.CappedState, clientID string) *account.BookOrder {
	var order *account.BookOrder
	for _, e := range state.Events {
		if e.Order != nil && e.Order.ID == clientID {
			order = e.Order
		}
		if e.Kind == "reject" && e.OrderID == clientID {
			return nil
		}
	}
	return order
}
