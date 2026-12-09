package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func (f *followFixture) admittedRecord(t *testing.T, within bool) (FollowProposal, FollowAcceptance, FollowAdmission) {
	t.Helper()
	proposal, acceptance := f.acceptedProposal(t)
	var preview FollowAdmissionPreview
	if within {
		projected := int64(10000)
		preview = admissionPreviewFor(acceptance, proposal, true, &projected, []string{})
	} else {
		over := int64(60000)
		preview = admissionPreviewFor(acceptance, proposal, false, &over, []string{"projected_exposure_exceeds_max"})
	}
	cmd := admissionCommand("follow-admission", acceptance, preview)
	next, receipt, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	return proposal, acceptance, receipt.Entry.FollowAdmission.Admission
}

func executionPreviewFor(admission FollowAdmission, acceptance FollowAcceptance) FollowExecutionPreview {
	quantity, limit, stop, reason := DeriveExecutionTerms(admission.Side, "100", acceptance.ProposedNotionalCents, acceptance.StopDistanceBPS)
	if reason != "" {
		panic(reason)
	}
	preview := FollowExecutionPreview{
		Schema: "mantik-copy-follow-execution-preview-v1", AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
		AcceptanceID: acceptance.ID, BookID: admission.BookID, AdmissionBookVersion: admission.BookVersion,
		CurrentBookVersion: admission.BookVersion, Symbol: admission.Symbol, Side: admission.Side, MarkPrice: "100",
		Quantity: quantity, LimitPriceCents: &limit, StopPriceCents: stop,
		ProposedNotionalCents: acceptance.ProposedNotionalCents, StopDistanceBPS: acceptance.StopDistanceBPS,
		MaxHoldingSeconds: acceptance.MaxHoldingSeconds, EvaluatedAt: time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC),
		ReadyForExecution: true, Reasons: []string{},
	}
	preview.SHA256 = workerplan.Hash(preview)
	return preview
}

func executionIntentCommand(id string, admission FollowAdmission, preview FollowExecutionPreview) FollowExecutionIntentCommand {
	return FollowExecutionIntentCommand{
		ID: id, ReceiverID: admission.ReceiverID, AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
		ExecutionPreviewSHA256: preview.SHA256, BookID: preview.BookID, BookVersion: preview.CurrentBookVersion,
		Symbol: preview.Symbol, Side: preview.Side, MarkPrice: preview.MarkPrice, Quantity: preview.Quantity,
		LimitPriceCents: *preview.LimitPriceCents, StopPriceCents: preview.StopPriceCents, EvaluatedAt: preview.EvaluatedAt,
	}
}

func TestFollowExecutionIntentRecording(t *testing.T) {
	f := newFollowFixture(t)
	proposal, acceptance, admission := f.admittedRecord(t, true)
	preview := executionPreviewFor(admission, acceptance)
	cmd := executionIntentCommand("follow-execution", admission, preview)
	next, receipt, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return f.at })
	if err != nil || receipt.Entry.FollowExecutionIntent == nil {
		t.Fatal(receipt, err)
	}
	if receipt.Entry.FollowExecutionIntentMethod != followExecutionIntentSourceMethod {
		t.Fatal("method pin", receipt.Entry.FollowExecutionIntentMethod)
	}
	intent := receipt.Entry.FollowExecutionIntent.Intent
	if intent.Status != "execution_intent_pending_placement" || intent.ProposalID != proposal.ID || intent.Quantity != "0.999500249" || intent.LimitPriceCents != 10005 || intent.StopPriceCents == nil || *intent.StopPriceCents != 9500 || intent.ExecutionAvailable || intent.AdmissionAvailable {
		t.Fatalf("intent = %+v", intent)
	}
	cat, err := Read(next)
	if err != nil || len(cat.FollowExecutionIntents) != 1 || cat.FollowExecutionIntents[0].ID != intent.ID {
		t.Fatalf("catalog = %+v, %v", cat.FollowExecutionIntents, err)
	}
	f.j = next
	// Exact retry is a clock-free duplicate.
	if _, retry, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { panic("historical intent clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal(retry, err)
	}
	// Alias re-selection of the same preview deduplicates onto the same intent.
	alias := executionIntentCommand("follow-execution-alias", admission, preview)
	_, dup, err := Append(f.j, Command{FollowExecutionIntent: &alias}, func() time.Time { return f.at })
	if err != nil || !dup.Entry.FollowExecutionIntent.FollowExecutionIntentDuplicate || dup.Entry.FollowExecutionIntent.Intent.ID != intent.ID {
		t.Fatal(dup, err)
	}
}

func TestFollowExecutionIntentRejectsTamperedAndStale(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	t.Run("tampered quantity", func(t *testing.T) {
		f := newFollowFixture(t)
		_, acceptance, admission := f.admittedRecord(t, true)
		cmd := executionIntentCommand("follow-execution", admission, executionPreviewFor(admission, acceptance))
		cmd.Quantity = "2.000000000"
		if _, _, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("tampered quantity accepted", err)
		}
	})
	t.Run("not admitted admission", func(t *testing.T) {
		f := newFollowFixture(t)
		_, acceptance, admission := f.admittedRecord(t, false)
		cmd := executionIntentCommand("follow-execution", admission, executionPreviewFor(admission, acceptance))
		if _, _, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("intent for not-admitted admission accepted", err)
		}
	})
	t.Run("superseded source", func(t *testing.T) {
		f := newFollowFixture(t)
		_, acceptance, admission := f.admittedRecord(t, true)
		o := copyOriginal(at, "observed_fill")
		o.Kind = "edit"
		o.Revision = 2
		f.capture("edit-1", o)
		cmd := executionIntentCommand("follow-execution", admission, executionPreviewFor(admission, acceptance))
		if _, _, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("superseded source intent accepted", err)
		}
	})
}

func TestFollowExecutionIntentRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	_, acceptance, admission := f.admittedRecord(t, true)
	cmd := executionIntentCommand("follow-execution", admission, executionPreviewFor(admission, acceptance))
	next, _, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.FollowExecutionIntent.Intent.ExecutionAvailable = true
	e.FollowExecutionIntent.Intent.SHA256 = ""
	e.FollowExecutionIntent.Intent.SHA256 = workerplan.Hash(e.FollowExecutionIntent.Intent)
	e.FollowExecutionIntent.SHA256 = ""
	e.FollowExecutionIntent.SHA256 = workerplan.Hash(*e.FollowExecutionIntent)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed intent forgery accepted")
	}
}
