package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func (f *followFixture) acceptedProposal(t *testing.T) (FollowProposal, FollowAcceptance) {
	t.Helper()
	source := f.capture("copy-source", copyOriginal(f.at, "observed_fill"))
	next, receipt, err := f.follow("follow-selection", source)
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	proposal := receipt.Entry.Follow.Proposal
	cmd := FollowAcceptCommand{ID: "follow-accept", ReceiverID: testOwner, ProposalID: proposal.ID, ProposalSHA256: proposal.SHA256}
	next, accepted, err := Append(f.j, Command{FollowAccept: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	return proposal, accepted.Entry.FollowAccept.Acceptance
}

func admissionPreviewFor(acceptance FollowAcceptance, proposal FollowProposal, within bool, projected *int64, reasons []string) FollowAdmissionPreview {
	preview := FollowAdmissionPreview{
		Schema: "mantik-copy-follow-admission-preview-v1", AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
		ProposalID: proposal.ID, BookID: "preview-book", BookVersion: 3, Symbol: acceptance.Symbol, Side: acceptance.Side,
		MarkPrice: "100", EvaluatedAt: time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC),
		ProposedNotionalCents: acceptance.ProposedNotionalCents, ProjectedExposureCents: projected,
		MaxExposureCents: acceptance.MaxExposureCents, WithinBounds: within, Reasons: reasons,
	}
	preview.SHA256 = workerplan.Hash(preview)
	return preview
}

func admissionCommand(id string, acceptance FollowAcceptance, preview FollowAdmissionPreview) FollowAdmissionCommand {
	return FollowAdmissionCommand{
		ID: id, ReceiverID: testOwner, AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
		PreviewSHA256: preview.SHA256, BookID: preview.BookID, BookVersion: preview.BookVersion,
		Symbol: preview.Symbol, Side: preview.Side, MarkPrice: preview.MarkPrice, EvaluatedAt: preview.EvaluatedAt,
		CurrentExposureCents: preview.CurrentExposureCents, PendingBuyExposureCents: preview.PendingBuyExposureCents,
		ProposedNotionalCents: preview.ProposedNotionalCents, ProjectedExposureCents: preview.ProjectedExposureCents,
		MaxExposureCents: preview.MaxExposureCents, WithinBounds: preview.WithinBounds, Reasons: preview.Reasons,
	}
}

func TestFollowAdmissionRecordingOutcomes(t *testing.T) {
	f := newFollowFixture(t)
	proposal, acceptance := f.acceptedProposal(t)
	projected := int64(10000)
	preview := admissionPreviewFor(acceptance, proposal, true, &projected, []string{})
	cmd := admissionCommand("follow-admission", acceptance, preview)
	next, receipt, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return f.at })
	if err != nil || receipt.Entry.FollowAdmission == nil {
		t.Fatal(receipt, err)
	}
	if receipt.Entry.FollowAdmissionMethod != followAdmissionSourceMethod {
		t.Fatal("method pin", receipt.Entry.FollowAdmissionMethod)
	}
	a := receipt.Entry.FollowAdmission.Admission
	if a.Status != "admitted_pending_execution" || !a.WithinBounds || a.PreviewSHA256 != preview.SHA256 || a.ProposalID != proposal.ID || a.AdmissionAvailable || a.ExecutionAvailable || a.QualificationCredit {
		t.Fatalf("admission = %+v", a)
	}
	cat, err := Read(next)
	if err != nil || len(cat.FollowAdmissions) != 1 || cat.FollowAdmissions[0].ID != a.ID {
		t.Fatalf("catalog = %+v, %v", cat.FollowAdmissions, err)
	}
	f.j = next
	// Exact retry is a clock-free duplicate.
	if _, retry, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { panic("historical admission clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal(retry, err)
	}
	// A distinct preview (not admitted) records a second evaluation.
	over := int64(60000)
	preview2 := admissionPreviewFor(acceptance, proposal, false, &over, []string{"projected_exposure_exceeds_max"})
	preview2.BookVersion = 4
	preview2.SHA256 = ""
	preview2.SHA256 = workerplan.Hash(preview2)
	cmd2 := admissionCommand("follow-admission-2", acceptance, preview2)
	next, receipt2, err := Append(f.j, Command{FollowAdmission: &cmd2}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	if receipt2.Entry.FollowAdmission.Admission.Status != "not_admitted" || receipt2.Entry.FollowAdmission.FollowAdmissionDuplicate {
		t.Fatalf("second admission = %+v", receipt2.Entry.FollowAdmission)
	}
	cat, err = Read(next)
	if err != nil || len(cat.FollowAdmissions) != 2 {
		t.Fatalf("catalog after second = %+v, %v", cat.FollowAdmissions, err)
	}
}

func TestFollowAdmissionRejectsTamperedOrStale(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	t.Run("tampered projected breaks preview pin", func(t *testing.T) {
		f := newFollowFixture(t)
		proposal, acceptance := f.acceptedProposal(t)
		projected := int64(10000)
		cmd := admissionCommand("follow-admission", acceptance, admissionPreviewFor(acceptance, proposal, true, &projected, []string{}))
		cmd.ProjectedExposureCents = func(v int64) *int64 { return &v }(99999)
		if _, _, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("tampered preview accepted", err)
		}
	})
	t.Run("bounds mismatch with acceptance", func(t *testing.T) {
		f := newFollowFixture(t)
		proposal, acceptance := f.acceptedProposal(t)
		projected := int64(10000)
		preview := admissionPreviewFor(acceptance, proposal, true, &projected, []string{})
		preview.ProposedNotionalCents = 12345
		preview.SHA256 = workerplan.Hash(preview)
		cmd := admissionCommand("follow-admission", acceptance, preview)
		if _, _, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("bounds-mismatched preview accepted", err)
		}
	})
	t.Run("superseded source", func(t *testing.T) {
		f := newFollowFixture(t)
		proposal, acceptance := f.acceptedProposal(t)
		o := copyOriginal(at, "observed_fill")
		o.Kind = "edit"
		o.Revision = 2
		f.capture("edit-1", o)
		projected := int64(10000)
		cmd := admissionCommand("follow-admission", acceptance, admissionPreviewFor(acceptance, proposal, true, &projected, []string{}))
		if _, _, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("superseded source admitted", err)
		}
	})
	t.Run("within bounds without projected exposure", func(t *testing.T) {
		f := newFollowFixture(t)
		proposal, acceptance := f.acceptedProposal(t)
		cmd := admissionCommand("follow-admission", acceptance, admissionPreviewFor(acceptance, proposal, true, nil, []string{}))
		if _, _, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
			t.Fatal("within-bounds admission without projected exposure accepted", err)
		}
	})
}

func TestFollowAdmissionRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	proposal, acceptance := f.acceptedProposal(t)
	projected := int64(10000)
	cmd := admissionCommand("follow-admission", acceptance, admissionPreviewFor(acceptance, proposal, true, &projected, []string{}))
	next, _, err := Append(f.j, Command{FollowAdmission: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.FollowAdmission.Admission.ExecutionAvailable = true
	e.FollowAdmission.Admission.SHA256 = ""
	e.FollowAdmission.Admission.SHA256 = workerplan.Hash(e.FollowAdmission.Admission)
	e.FollowAdmission.SHA256 = ""
	e.FollowAdmission.SHA256 = workerplan.Hash(*e.FollowAdmission)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed admission forgery accepted")
	}
}
