package service

import (
	"errors"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowAdmissionPreview is the canonical preview shape owned by
// socialwatch (see FollowAdmissionPreview there); the alias keeps the
// service constructor and HTTP handlers on one definition.
type FollowAdmissionPreview = socialwatch.FollowAdmissionPreview

// followSleeve owns every copy-follow order in a capped book.
const followSleeve = "copy-follow"

// followBookShared reports whether something other than copy-follow trades the
// book. Each paper journal knows only its own orders, so two traders on one book
// make both reconciliations fail with alpaca.ErrJournalBehindVenue, and then
// protective exits stop.
func followBookShared(state account.CappedState) bool {
	return slices.ContainsFunc(state.Events, func(e account.BookCommand) bool {
		return e.Order != nil && e.Order.SleeveID != followSleeve || e.Rebalance != nil || e.Incubation != nil
	})
}

// errBookFollows refuses incubation on a book that copy-follow trades.
var errBookFollows = errors.New("book has copy-follow orders: incubation needs a book of its own")

// followBookUsed reports whether copy-follow has ever ordered in the book.
func followBookUsed(state account.CappedState) bool {
	return slices.ContainsFunc(state.Events, func(e account.BookCommand) bool {
		return e.Order != nil && e.Order.SleeveID == followSleeve
	})
}

// followBookOnly reports whether copy-follow is the book's only trader. Another
// process's sync could reject an order copy-follow is still submitting, so
// incubation must leave such a book alone. On a book that incubation had already
// traded too, its exits must still run.
func followBookOnly(state account.CappedState) bool {
	return followBookUsed(state) && !followBookShared(state)
}

func truncCents(dollars *big.Rat) (*int64, bool) {
	cents := new(big.Rat).Mul(dollars, big.NewRat(100, 1))
	q := new(big.Int).Quo(cents.Num(), cents.Denom())
	if !q.IsInt64() {
		return nil, false
	}
	v := q.Int64()
	return &v, true
}

// PreviewFollowAdmission evaluates one acceptance against one book state at
// the given marks. Marks are decimal price strings as SnapshotCapped
// expects. Unavailable inputs produce reasons, never fabricated exposures.
func PreviewFollowAdmission(acceptance socialwatch.FollowAcceptance, state account.CappedState, marks map[string]string, at time.Time) FollowAdmissionPreview {
	preview := FollowAdmissionPreview{
		Schema:                "mantik-copy-follow-admission-preview-v1",
		AcceptanceID:          acceptance.ID,
		AcceptanceSHA256:      acceptance.SHA256,
		ProposalID:            acceptance.ProposalID,
		BookID:                state.Config.ID,
		BookVersion:           state.Version,
		Symbol:                acceptance.Symbol,
		Side:                  acceptance.Side,
		EvaluatedAt:           at.UTC(),
		ProposedNotionalCents: acceptance.ProposedNotionalCents,
		MaxExposureCents:      acceptance.MaxExposureCents,
		Reasons:               []string{},
	}
	finish := func() FollowAdmissionPreview {
		slices.Sort(preview.Reasons)
		preview.SHA256 = workerplan.Hash(preview)
		return preview
	}
	markText, ok := marks[acceptance.Symbol]
	mark, valid := new(big.Rat).SetString(markText)
	if !ok || !valid || mark.Sign() <= 0 {
		preview.Reasons = append(preview.Reasons, "mark_missing_or_invalid")
		return finish()
	}
	preview.MarkPrice = markText
	snap, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		preview.Reasons = append(preview.Reasons, "snapshot_unavailable")
		return finish()
	}
	if snap.Halted || snap.Risk.Halted || snap.Risk.Kill || snap.Risk.Paused || snap.Risk.ReduceOnly {
		preview.Reasons = append(preview.Reasons, "book_not_admitting")
	}
	if followBookShared(state) {
		preview.Reasons = append(preview.Reasons, "book_not_dedicated_to_follow")
	}
	qty := new(big.Rat)
	if held, present := snap.Positions[acceptance.Symbol]; present {
		q, qok := new(big.Rat).SetString(held)
		if !qok {
			preview.Reasons = append(preview.Reasons, "position_unavailable")
			return finish()
		}
		qty = q
	}
	currentValue := new(big.Rat).Mul(new(big.Rat).Abs(qty), mark)
	currentCents, ok := truncCents(currentValue)
	if !ok {
		preview.Reasons = append(preview.Reasons, "exposure_overflow")
		return finish()
	}
	preview.CurrentExposureCents = currentCents
	pendingBuy := new(big.Rat)
	for _, o := range snap.Pending {
		if o.Symbol != acceptance.Symbol || o.Side != "buy" || o.ReduceOnly {
			continue
		}
		q, qok := new(big.Rat).SetString(o.Quantity)
		limit, lok := new(big.Rat).SetString(o.Limit)
		if !qok || !lok {
			preview.Reasons = append(preview.Reasons, "pending_exposure_unavailable")
			return finish()
		}
		pendingBuy.Add(pendingBuy, new(big.Rat).Mul(q, limit))
	}
	pendingCents, ok := truncCents(pendingBuy)
	if !ok {
		preview.Reasons = append(preview.Reasons, "exposure_overflow")
		return finish()
	}
	preview.PendingBuyExposureCents = pendingCents
	proposed := big.NewRat(acceptance.ProposedNotionalCents, 100)
	var projected *big.Rat
	switch acceptance.Side {
	case "buy":
		projected = new(big.Rat).Add(currentValue, pendingBuy)
		projected.Add(projected, proposed)
	case "sell":
		available, err := account.SleeveAvailable(state, followSleeve, acceptance.Symbol)
		if err != nil {
			preview.Reasons = append(preview.Reasons, "position_unavailable")
			return finish()
		}
		// Only shares the follow sleeve bought itself can cover a copied sale.
		if available.Mul(available, mark).Cmp(proposed) < 0 {
			preview.Reasons = append(preview.Reasons, "insufficient_long_position")
		}
		projected = new(big.Rat).Sub(currentValue, proposed)
		projected.Abs(projected)
		// Pending buys would re-add exposure the sell must cover first.
		if pendingBuy.Sign() > 0 {
			projected = new(big.Rat).Add(projected, pendingBuy)
		}
	default:
		preview.Reasons = append(preview.Reasons, "unsupported_side")
		return finish()
	}
	projectedCents, ok := truncCents(projected)
	if !ok {
		preview.Reasons = append(preview.Reasons, "exposure_overflow")
		return finish()
	}
	preview.ProjectedExposureCents = projectedCents
	if *projectedCents > acceptance.MaxExposureCents {
		preview.Reasons = append(preview.Reasons, "projected_exposure_exceeds_max")
	}
	preview.WithinBounds = len(preview.Reasons) == 0
	return finish()
}
