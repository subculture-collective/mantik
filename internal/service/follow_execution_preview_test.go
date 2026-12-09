package service

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

func executionAdmission(acceptance socialwatch.FollowAcceptance, bookID string, version int64, status string) socialwatch.FollowAdmission {
	return socialwatch.FollowAdmission{
		Schema: "mantik-owned-copy-follow-admission-v1", ID: "copy-follow-admission-test",
		AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256, ProposalID: acceptance.ProposalID,
		BookID: bookID, BookVersion: version, Symbol: acceptance.Symbol, Side: acceptance.Side,
		ProposedNotionalCents: acceptance.ProposedNotionalCents, MaxExposureCents: acceptance.MaxExposureCents,
		WithinBounds: status == "admitted_pending_execution", Status: status,
	}
}

func TestDeriveFollowExecutionBuySellAndBlockers(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	state := previewTestState(t, at, false)
	marks := map[string]string{"AAPL": "100"}

	// Buy: $100 proposed at $100 mark -> limit 10005c (5bps through, up),
	// quantity 10000/10005 truncated at 9dp, stop 500bps below mark.
	acceptance := previewAcceptance("buy", 10000, 50000)
	acceptance.StopDistanceBPS = 500
	acceptance.MaxHoldingSeconds = 3600
	preview := PreviewFollowAdmission(acceptance, state, marks, at.Add(10*time.Second))
	admission := executionAdmission(acceptance, state.Config.ID, state.Version, "admitted_pending_execution")
	out := DeriveFollowExecution(admission, acceptance, preview, at.Add(10*time.Second))
	if !out.ReadyForExecution || len(out.Reasons) != 0 {
		t.Fatalf("buy derivation = %+v", out)
	}
	if out.Quantity != "0.999500249" || out.LimitPriceCents == nil || *out.LimitPriceCents != 10005 || out.StopPriceCents == nil || *out.StopPriceCents != 9500 {
		t.Fatalf("buy terms = %+v", out)
	}
	if out.AdmissionAvailable || out.ExecutionAvailable || out.QualificationCredit || out.SHA256 == "" {
		t.Fatalf("derivation grants authority = %+v", out)
	}

	// Sell covered by the $200 long: limit 9995c (5bps through, down), no stop.
	acceptance = previewAcceptance("sell", 10000, 50000)
	acceptance.StopDistanceBPS = 500
	acceptance.MaxHoldingSeconds = 3600
	preview = PreviewFollowAdmission(acceptance, state, marks, at.Add(10*time.Second))
	admission = executionAdmission(acceptance, state.Config.ID, state.Version, "admitted_pending_execution")
	out = DeriveFollowExecution(admission, acceptance, preview, at.Add(10*time.Second))
	if !out.ReadyForExecution || out.Quantity != "1.000500250" || out.LimitPriceCents == nil || *out.LimitPriceCents != 9995 || out.StopPriceCents != nil {
		t.Fatalf("sell derivation = %+v", out)
	}

	// Stale book version blocks derivation even when otherwise within bounds.
	stale := executionAdmission(acceptance, state.Config.ID, state.Version+1, "admitted_pending_execution")
	out = DeriveFollowExecution(stale, acceptance, preview, at.Add(10*time.Second))
	if out.ReadyForExecution || out.Quantity != "" || len(out.Reasons) != 1 || out.Reasons[0] != "book_changed_since_admission" {
		t.Fatalf("stale derivation = %+v", out)
	}

	// A not-admitted record never derives terms.
	notAdmitted := executionAdmission(acceptance, state.Config.ID, state.Version, "not_admitted")
	out = DeriveFollowExecution(notAdmitted, acceptance, preview, at.Add(10*time.Second))
	if out.ReadyForExecution || len(out.Reasons) == 0 || out.Reasons[0] != "admission_not_admitted" {
		t.Fatalf("not-admitted derivation = %+v", out)
	}
	if !strings.Contains(strings.Join(out.Reasons, ","), "admission_not_admitted") {
		t.Fatalf("reasons = %v", out.Reasons)
	}
}
