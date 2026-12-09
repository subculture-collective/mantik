package service

import (
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowExecutionPreview is the canonical execution-preview shape owned by
// socialwatch (see FollowExecutionPreview there); the alias keeps the
// service constructor and HTTP handlers on one definition.
type FollowExecutionPreview = socialwatch.FollowExecutionPreview

// DeriveFollowExecution computes order terms from an admission plus a fresh
// preview recomputed at the same marks, delegating the arithmetic to
// socialwatch.DeriveExecutionTerms so retained intents recompute identically.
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
	quantity, limitCents, stopCents, reason := socialwatch.DeriveExecutionTerms(admission.Side, preview.MarkPrice, admission.ProposedNotionalCents, acceptance.StopDistanceBPS)
	if reason != "" {
		out.Reasons = append(out.Reasons, reason)
		return finish()
	}
	out.Quantity = quantity
	out.LimitPriceCents = &limitCents
	out.StopPriceCents = stopCents
	out.ReadyForExecution = true
	return finish()
}
