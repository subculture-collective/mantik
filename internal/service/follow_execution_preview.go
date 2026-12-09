package service

import (
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowExecutionPreview derives order terms (quantity, limit, protective
// stop for buys) from an admitted follow admission and a fresh exposure
// preview. It is read-time only and grants nothing: execution must recheck
// applicability, exposure and book version again at order time.
type FollowExecutionPreview struct {
	Schema                string    `json:"schema"`
	AdmissionID           string    `json:"admission_id"`
	AdmissionSHA256       string    `json:"admission_sha256"`
	AcceptanceID          string    `json:"acceptance_id"`
	BookID                string    `json:"book_id"`
	AdmissionBookVersion  int64     `json:"admission_book_version"`
	CurrentBookVersion    int64     `json:"current_book_version"`
	Symbol                string    `json:"symbol"`
	Side                  string    `json:"side"`
	MarkPrice             string    `json:"mark_price,omitempty"`
	Quantity              string    `json:"quantity,omitempty"`
	LimitPriceCents       *int64    `json:"limit_price_cents,omitempty"`
	StopPriceCents        *int64    `json:"stop_price_cents,omitempty"`
	ProposedNotionalCents int64     `json:"proposed_notional_cents"`
	StopDistanceBPS       int64     `json:"stop_distance_bps"`
	MaxHoldingSeconds     int64     `json:"max_holding_seconds"`
	EvaluatedAt           time.Time `json:"evaluated_at"`
	ReadyForExecution     bool      `json:"ready_for_execution"`
	Reasons               []string  `json:"reasons"`
	AdmissionAvailable    bool      `json:"admission_available"`
	ExecutionAvailable    bool      `json:"execution_available"`
	QualificationCredit   bool      `json:"qualification_credit"`
	SHA256                string    `json:"sha256"`
}

func ceilRat(r *big.Rat) *big.Int {
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func floorRat(r *big.Rat) *big.Int {
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	return q
}

// trunc9Decimal renders a non-negative Rat truncated toward zero at 9
// fractional digits, the same rendering SnapshotCapped uses for quantities.
func trunc9Decimal(r *big.Rat) string {
	scaled := new(big.Rat).Mul(r, big.NewRat(1000000000, 1))
	whole := floorRat(scaled)
	frac := new(big.Int).Sub(whole, new(big.Int).Mul(new(big.Int).Quo(whole, big.NewInt(1000000000)), big.NewInt(1000000000)))
	return whole.Div(whole, big.NewInt(1000000000)).String() + "." + strings.Repeat("0", 9-len(frac.String())) + frac.String()
}

// DeriveFollowExecution computes order terms from an admission plus a fresh
// preview recomputed at the same marks. Quantity is sized from the limit
// price so limit cost never exceeds the proposed notional; buy limits are
// 5 bps through the mark rounded up to the cent and sell limits 5 bps
// through rounded down (never less conservative than the mark). Buy stops
// sit stop-distance bps below the mark, rounded up to the cent.
func DeriveFollowExecution(admission socialwatch.FollowAdmission, acceptance socialwatch.FollowAcceptance, preview FollowAdmissionPreview, at time.Time) FollowExecutionPreview {
	out := FollowExecutionPreview{
		Schema: "mantik-copy-follow-execution-preview-v1", AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
		AcceptanceID: admission.AcceptanceID, BookID: admission.BookID, AdmissionBookVersion: admission.BookVersion,
		CurrentBookVersion: preview.BookVersion, Symbol: admission.Symbol, Side: admission.Side,
		ProposedNotionalCents: admission.ProposedNotionalCents, StopDistanceBPS: acceptance.StopDistanceBPS,
		MaxHoldingSeconds: acceptance.MaxHoldingSeconds, EvaluatedAt: at.UTC(), MarkPrice: preview.MarkPrice,
		Reasons: []string{},
	}
	finish := func() FollowExecutionPreview {
		slices.Sort(out.Reasons)
		out.SHA256 = workerplan.Hash(out)
		return out
	}
	if admission.Status != "admitted_pending_execution" {
		out.Reasons = append(out.Reasons, "admission_not_admitted")
	}
	if preview.BookVersion != admission.BookVersion {
		out.Reasons = append(out.Reasons, "book_changed_since_admission")
	}
	out.Reasons = append(out.Reasons, preview.Reasons...)
	if len(out.Reasons) > 0 {
		return finish()
	}
	mark, ok := new(big.Rat).SetString(preview.MarkPrice)
	if !ok || mark.Sign() <= 0 {
		out.Reasons = append(out.Reasons, "mark_missing_or_invalid")
		return finish()
	}
	slippage := big.NewRat(5, 10000)
	var limitDollars *big.Rat
	switch admission.Side {
	case "buy":
		limitDollars = new(big.Rat).Mul(mark, new(big.Rat).Add(big.NewRat(1, 1), slippage))
	case "sell":
		limitDollars = new(big.Rat).Mul(mark, new(big.Rat).Sub(big.NewRat(1, 1), slippage))
	default:
		out.Reasons = append(out.Reasons, "unsupported_side")
		return finish()
	}
	limitCentsRat := new(big.Rat).Mul(limitDollars, big.NewRat(100, 1))
	var limitCents *big.Int
	if admission.Side == "buy" {
		limitCents = ceilRat(limitCentsRat)
	} else {
		limitCents = floorRat(limitCentsRat)
	}
	if !limitCents.IsInt64() || limitCents.Sign() < 1 {
		out.Reasons = append(out.Reasons, "limit_below_cent")
		return finish()
	}
	limitValue := limitCents.Int64()
	quantity := trunc9Decimal(new(big.Rat).SetFrac(big.NewInt(admission.ProposedNotionalCents), limitCents))
	if quantity == "0.000000000" {
		out.Reasons = append(out.Reasons, "quantity_below_precision")
		return finish()
	}
	out.Quantity = quantity
	out.LimitPriceCents = &limitValue
	if admission.Side == "buy" {
		stopDollars := new(big.Rat).Mul(mark, new(big.Rat).Sub(big.NewRat(1, 1), big.NewRat(acceptance.StopDistanceBPS, 10000)))
		stopCents := ceilRat(new(big.Rat).Mul(stopDollars, big.NewRat(100, 1)))
		if !stopCents.IsInt64() || stopCents.Sign() < 1 {
			out.Quantity = ""
			out.LimitPriceCents = nil
			out.Reasons = append(out.Reasons, "stop_below_cent")
			return finish()
		}
		stopValue := stopCents.Int64()
		out.StopPriceCents = &stopValue
	}
	out.ReadyForExecution = true
	return finish()
}
