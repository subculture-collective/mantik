package service

import (
	"math/big"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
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
