package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func (f *followFixture) accept(id string, proposal FollowProposal) (Journal, Receipt, error) {
	cmd := FollowAcceptCommand{ID: id, ReceiverID: testOwner, ProposalID: proposal.ID, ProposalSHA256: proposal.SHA256}
	return Append(f.j, Command{FollowAccept: &cmd}, func() time.Time { return f.at })
}

func TestFollowAcceptanceDerivationAndDedup(t *testing.T) {
	f := newFollowFixture(t)
	source := f.capture("copy-source", copyOriginal(f.at, "observed_fill"))
	next, receipt, err := f.follow("follow-selection", source)
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	proposal := receipt.Entry.Follow.Proposal

	next, accepted, err := f.accept("follow-accept", proposal)
	if err != nil || accepted.Entry.FollowAccept == nil {
		t.Fatal(accepted, err)
	}
	if accepted.Entry.FollowAcceptanceMethod != followAcceptanceSourceMethod {
		t.Fatal("method pin", accepted.Entry.FollowAcceptanceMethod)
	}
	a := accepted.Entry.FollowAccept.Acceptance
	if a.Schema != "mantik-owned-copy-follow-acceptance-v1" || a.ProposalID != proposal.ID || a.ProposalSHA256 != proposal.SHA256 || a.CaptureID != source.Command.ID || a.Symbol != "SPY" || a.Side != "buy" {
		t.Fatal(a)
	}
	if a.ProposedNotionalCents != 10000 || a.MaxExposureCents != 50000 || a.StopDistanceBPS != 500 || a.MaxHoldingSeconds != 3600 {
		t.Fatalf("acceptance bounds = %+v", a)
	}
	if a.Status != "owner_accepted_pending_paper_admission" || a.Authority != "service_owned_recorded_copy_follow_acceptance_only" || a.DispatchAvailable || a.AdmissionAvailable || a.ExecutionAvailable || a.QualificationCredit || a.IndependentEvidenceCredit {
		t.Fatalf("acceptance authority = %+v", a)
	}
	cat, err := Read(next)
	if err != nil || len(cat.FollowAcceptances) != 1 || cat.FollowAcceptances[0].ID != a.ID {
		t.Fatalf("catalog = %+v, %v", cat.FollowAcceptances, err)
	}
	f.j = next
	// Alias acceptance of the same canonical proposal deduplicates.
	_, dup, err := f.accept("follow-accept-alias", proposal)
	if err != nil || !dup.Entry.FollowAccept.FollowAcceptanceDuplicate || dup.Entry.FollowAccept.Acceptance.ID != a.ID {
		t.Fatal(dup, err)
	}
	// Exact retry returns the original receipt without reading a clock.
	cmd := FollowAcceptCommand{ID: "follow-accept", ReceiverID: testOwner, ProposalID: proposal.ID, ProposalSHA256: proposal.SHA256}
	if _, retry, err := Append(f.j, Command{FollowAccept: &cmd}, func() time.Time { panic("historical acceptance clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, accepted.Entry) {
		t.Fatal(retry, err)
	}
}

func TestFollowAcceptanceRejectsStaleOrChangedSources(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	mkProposal := func(t *testing.T, kind string) (*followFixture, FollowProposal, Original) {
		t.Helper()
		f := newFollowFixture(t)
		o := copyOriginal(at, kind)
		source := f.capture("copy-source", o)
		next, receipt, err := f.follow("follow-selection", source)
		if err != nil {
			t.Fatal(err)
		}
		f.j = next
		return f, receipt.Entry.Follow.Proposal, o
	}

	t.Run("superseded by edit", func(t *testing.T) {
		f, proposal, o := mkProposal(t, "observed_fill")
		o.Kind = "edit"
		o.Revision = 2
		f.capture("edit-1", o)
		if _, _, err := f.accept("accept-superseded", proposal); !errors.Is(err, ErrConflict) {
			t.Fatal("superseded source accepted", err)
		}
	})
	t.Run("retracted after proposal", func(t *testing.T) {
		f, proposal, o := mkProposal(t, "claimed_trade")
		o.Kind = "edit"
		o.Revision = 2
		o.Activity.State = "retracted"
		f.capture("edit-1", o)
		if _, _, err := f.accept("accept-retracted", proposal); !errors.Is(err, ErrConflict) {
			t.Fatal("retracted source accepted", err)
		}
	})
	t.Run("policy bounds changed", func(t *testing.T) {
		f, proposal, _ := mkProposal(t, "observed_fill")
		upd := copyPolicy()
		upd.ID = "update-watch"
		upd.PreviousSHA256 = f.policy.SHA256
		upd.Policy.Follow = &FollowBounds{MaxOrderNotionalCents: 20000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600}
		f.append(Command{Policy: &upd})
		if _, _, err := f.accept("accept-changed", proposal); !errors.Is(err, ErrConflict) {
			t.Fatal("changed-policy proposal accepted", err)
		}
	})
	t.Run("wrong proposal hash", func(t *testing.T) {
		f, proposal, _ := mkProposal(t, "observed_fill")
		bad := proposal
		bad.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		if _, _, err := f.accept("accept-badhash", bad); !errors.Is(err, ErrConflict) {
			t.Fatal("wrong-hash acceptance accepted", err)
		}
	})
}

func TestFollowAcceptanceRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	source := f.capture("copy-source", copyOriginal(f.at, "observed_fill"))
	next, receipt, err := f.follow("follow-selection", source)
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	next, _, err = f.accept("follow-accept", receipt.Entry.Follow.Proposal)
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.FollowAccept.Acceptance.ExecutionAvailable = true
	e.FollowAccept.Acceptance.SHA256 = ""
	e.FollowAccept.Acceptance.SHA256 = workerplan.Hash(e.FollowAccept.Acceptance)
	e.FollowAccept.SHA256 = ""
	e.FollowAccept.SHA256 = workerplan.Hash(*e.FollowAccept)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed acceptance forgery accepted")
	}
}
