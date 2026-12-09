package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type followFixture struct {
	t      *testing.T
	j      Journal
	at     time.Time
	policy PolicyRecord
}

func newFollowFixture(t *testing.T) *followFixture {
	t.Helper()
	j, _ := New(testOwner)
	f := &followFixture{t: t, j: j, at: time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)}
	p := copyPolicy()
	e := f.append(Command{Policy: &p})
	f.policy = *e.Policy
	return f
}

func (f *followFixture) append(c Command) Entry {
	f.t.Helper()
	next, r, err := Append(f.j, c, func() time.Time { return f.at })
	if err != nil {
		f.t.Fatal(err)
	}
	f.j = next
	return r.Entry
}

func (f *followFixture) capture(id string, o Original) CaptureRecord {
	c := testCapture(id, "watch-a", f.policy.SHA256, o)
	c.EvidenceClass = "recorded_copy_unqualified"
	return *f.append(Command{Capture: &c}).Capture
}

func (f *followFixture) follow(id string, source CaptureRecord) (Journal, Receipt, error) {
	cmd := FollowCommand{ID: id, ReceiverID: testOwner, CaptureID: source.Command.ID, CaptureSHA256: source.SHA256}
	return Append(f.j, Command{Follow: &cmd}, func() time.Time { return f.at })
}

func TestFollowProposalDerivationAndDedup(t *testing.T) {
	for _, kind := range []string{"claimed_trade", "observed_fill"} {
		t.Run(kind, func(t *testing.T) {
			f := newFollowFixture(t)
			o := copyOriginal(f.at, kind)
			source := f.capture("copy-source", o)
			next, receipt, err := f.follow("follow-selection", source)
			if err != nil || receipt.Entry.Follow == nil {
				t.Fatal(receipt, err)
			}
			sel := receipt.Entry.Follow
			p := sel.Proposal
			if receipt.Entry.FollowProposalMethod != followProposalSourceMethod || sel.Schema != "mantik-owned-copy-follow-selection-v1" || sel.FollowProposalDuplicate {
				t.Fatal("first selection must be canonical with the follow method")
			}
			if p.Schema != "mantik-owned-copy-follow-proposal-v1" || p.CaptureID != source.Command.ID || p.Symbol != "SPY" || p.Side != "buy" || p.SourceKind != kind || p.Status != "pending_owner_admission" || p.Authority != "service_owned_recorded_copy_follow_proposal_only" {
				t.Fatal(p)
			}
			// Sizing comes from the watch bounds, never the source quantity (5).
			if p.ProposedNotionalCents != 10000 || p.MaxExposureCents != 50000 || p.StopDistanceBPS != 500 || p.MaxHoldingSeconds != 3600 {
				t.Fatalf("proposal bounds = %+v", p)
			}
			if p.SourceQuantityUnits != 5 || p.SourceQuantityUsed {
				t.Fatalf("source quantity must be retained for audit but unused for sizing: %+v", p)
			}
			if p.DispatchAvailable || p.AdmissionAvailable || p.ExecutionAvailable || p.QualificationCredit || p.IndependentEvidenceCredit {
				t.Fatalf("proposal grants authority: %+v", p)
			}
			cat, err := Read(next)
			if err != nil || len(cat.FollowProposals) != 1 || cat.FollowProposals[0].ID != p.ID {
				t.Fatalf("catalog = %+v, %v", cat.FollowProposals, err)
			}
			// Alias selection of the same capture deduplicates onto the canonical proposal.
			f.j = next
			_, dup, err := f.follow("follow-alias", source)
			if err != nil || !dup.Entry.Follow.FollowProposalDuplicate || dup.Entry.Follow.Proposal.ID != p.ID {
				t.Fatal(dup, err)
			}
			// Overlapping source (different post id/prose/mapping, same claim group) also deduplicates.
			o.Source.PostID = "overlap"
			o.Text = "Other words"
			o.Activity.MappingVersion = "other-mapping"
			overlap := f.capture("overlap", o)
			_, dup, err = f.follow("follow-overlap", overlap)
			if err != nil || !dup.Entry.Follow.FollowProposalDuplicate || dup.Entry.Follow.Proposal.ID != p.ID {
				t.Fatal(dup, err)
			}
		})
	}
}

func TestFollowProposalRejectsIneligibleSources(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	// Holdings and open orders are not trade proposals in this version.
	for _, kind := range []string{"observed_order", "observed_holding"} {
		f := newFollowFixture(t)
		source := f.capture("copy-source", copyOriginal(at, kind))
		if _, _, err := f.follow("follow-"+kind, source); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s: expected ErrConflict, got %v", kind, err)
		}
	}
	// A research-behavior watch cannot derive follow proposals.
	f2 := newApplicabilityFixture(t)
	o := copyOriginal(f2.at, "observed_fill")
	o.Symbols = []string{"AAPL"}
	o.Activity.Symbol = "AAPL"
	o.Activity.SourceSymbol = "AAPL.US"
	c := testCapture("copy-source", "watch-a", f2.policy.SHA256, o)
	c.EvidenceClass = "recorded_copy_unqualified"
	source := f2.append(Command{Capture: &c}).Capture
	cmd := FollowCommand{ID: "follow-research", ReceiverID: testOwner, CaptureID: source.Command.ID, CaptureSHA256: source.SHA256}
	if _, _, err := Append(f2.j, Command{Follow: &cmd}, func() time.Time { return f2.at }); !errors.Is(err, ErrConflict) {
		t.Fatalf("research watch: expected ErrConflict, got %v", err)
	}
	// Retracted claimed trade: prior proposal stays historical, new selection rejected.
	f3 := newFollowFixture(t)
	claimed := copyOriginal(at, "claimed_trade")
	src := f3.capture("copy-source", claimed)
	next, receipt, err := f3.follow("follow-first", src)
	if err != nil {
		t.Fatal(err)
	}
	f3.j = next
	claimed.Kind = "edit"
	claimed.Revision = 2
	claimed.Activity.State = "retracted"
	retracted := f3.capture("retraction", claimed)
	cmd2 := FollowCommand{ID: "follow-retracted", ReceiverID: testOwner, CaptureID: retracted.Command.ID, CaptureSHA256: retracted.SHA256}
	if _, _, err := Append(f3.j, Command{Follow: &cmd2}, func() time.Time { return at }); !errors.Is(err, ErrConflict) {
		t.Fatalf("retracted: expected ErrConflict, got %v", err)
	}
	// Exact retry of the original selection returns its receipt without a clock.
	first := FollowCommand{ID: "follow-first", ReceiverID: testOwner, CaptureID: src.Command.ID, CaptureSHA256: src.SHA256}
	if _, retry, err := Append(f3.j, Command{Follow: &first}, func() time.Time { panic("historical follow clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal(retry, err)
	}
}

func TestFollowProposalRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	source := f.capture("copy-source", copyOriginal(f.at, "observed_fill"))
	next, _, err := f.follow("follow-selection", source)
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.Follow.Proposal.ExecutionAvailable = true
	e.Follow.Proposal.SHA256 = ""
	e.Follow.Proposal.SHA256 = workerplan.Hash(e.Follow.Proposal)
	e.Follow.SHA256 = ""
	e.Follow.SHA256 = workerplan.Hash(*e.Follow)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed follow-proposal forgery accepted")
	}
	// Method swap is also rejected on replay.
	bad2 := clone(next)
	e2 := &bad2.Entries[len(bad2.Entries)-1]
	e2.FollowProposalMethod = ""
	e2.SHA256 = ""
	e2.SHA256 = workerplan.Hash(*e2)
	if _, err := Read(bad2); err == nil {
		t.Fatal("method-stripped follow entry accepted")
	}
}
