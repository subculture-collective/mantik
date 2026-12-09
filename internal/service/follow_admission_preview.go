package service

import (
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowAdmissionPreview is a read-time exposure evaluation of one accepted
// follow proposal against one capped book. It grants nothing: admission and
// execution remain unavailable, and any later execution step must recheck
// applicability and exposure against the then-current book.
type FollowAdmissionPreview struct {
	Schema                  string    `json:"schema"`
	AcceptanceID            string    `json:"acceptance_id"`
	AcceptanceSHA256        string    `json:"acceptance_sha256"`
	ProposalID              string    `json:"proposal_id"`
	BookID                  string    `json:"book_id"`
	BookVersion             int64     `json:"book_version"`
	Symbol                  string    `json:"symbol"`
	Side                    string    `json:"side"`
	MarkPrice               string    `json:"mark_price,omitempty"`
	EvaluatedAt             time.Time `json:"evaluated_at"`
	CurrentExposureCents    *int64    `json:"current_exposure_cents,omitempty"`
	PendingBuyExposureCents *int64    `json:"pending_buy_exposure_cents,omitempty"`
	ProposedNotionalCents   int64     `json:"proposed_notional_cents"`
	ProjectedExposureCents  *int64    `json:"projected_exposure_cents,omitempty"`
	MaxExposureCents        int64     `json:"max_exposure_cents"`
	WithinBounds            bool      `json:"within_bounds"`
	Reasons                 []string  `json:"reasons"`
	AdmissionAvailable      bool      `json:"admission_available"`
	ExecutionAvailable      bool      `json:"execution_available"`
	QualificationCredit     bool      `json:"qualification_credit"`
	SHA256                  string    `json:"sha256"`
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
		remaining := new(big.Rat).Sub(currentValue, proposed)
		if remaining.Sign() < 0 {
			preview.Reasons = append(preview.Reasons, "insufficient_long_position")
			projected = new(big.Rat).Neg(remaining)
		} else {
			projected = remaining
		}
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
