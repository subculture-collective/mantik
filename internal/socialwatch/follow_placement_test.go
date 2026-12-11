package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func placementCommand(id string, intent FollowExecutionIntent) FollowPlacementCommand {
	return FollowPlacementCommand{
		ID: id, ReceiverID: testOwner, IntentID: intent.ID, IntentSHA256: intent.SHA256,
		ClientOrderID: FollowClientOrderID(intent.ID), VenueOrderID: "venue-1", VenueStatus: "new",
		PlacedAt: time.Date(2026, 10, 22, 14, 5, 0, 0, time.UTC),
	}
}

func (f *followFixture) intentedRecord(t *testing.T) (FollowProposal, FollowAcceptance, FollowAdmission, FollowExecutionIntent) {
	t.Helper()
	proposal, acceptance, admission := f.admittedRecord(t, true)
	preview := executionPreviewFor(admission, acceptance)
	cmd := executionIntentCommand("follow-execution", admission, preview)
	next, receipt, err := Append(f.j, Command{FollowExecutionIntent: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	return proposal, acceptance, admission, receipt.Entry.FollowExecutionIntent.Intent
}

func TestFollowPlacementRecordingAndDedup(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent := f.intentedRecord(t)
	cmd := placementCommand("follow-placement", intent)
	next, receipt, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { return f.at })
	if err != nil || receipt.Entry.FollowPlacement == nil {
		t.Fatal(receipt, err)
	}
	if receipt.Entry.FollowPlacementMethod != followPlacementSourceMethod {
		t.Fatal("method pin", receipt.Entry.FollowPlacementMethod)
	}
	p := receipt.Entry.FollowPlacement.Placement
	if p.Status != "placed_pending_fill" || p.IntentID != intent.ID || p.ClientOrderID != FollowClientOrderID(intent.ID) || p.VenueOrderID != "venue-1" || p.Quantity != intent.Quantity || p.LimitPriceCents != intent.LimitPriceCents || p.ExecutionAvailable || p.AdmissionAvailable {
		t.Fatalf("placement = %+v", p)
	}
	cat, err := Read(next)
	if err != nil || len(cat.FollowPlacements) != 1 || cat.FollowPlacements[0].ID != p.ID {
		t.Fatalf("catalog = %+v, %v", cat.FollowPlacements, err)
	}
	f.j = next
	// Alias placement for the same intent deduplicates onto the canonical record.
	alias := placementCommand("follow-placement-alias", intent)
	_, dup, err := Append(f.j, Command{FollowPlacement: &alias}, func() time.Time { return f.at })
	if err != nil || !dup.Entry.FollowPlacement.FollowPlacementDuplicate || dup.Entry.FollowPlacement.Placement.ID != p.ID {
		t.Fatal(dup, err)
	}
	// Exact retry is clock-free.
	if _, retry, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { panic("historical placement clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal(retry, err)
	}
}

func TestFollowPlacementRejectsTampered(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	t.Run("wrong client order id", func(t *testing.T) {
		f := newFollowFixture(t)
		_, _, _, intent := f.intentedRecord(t)
		cmd := placementCommand("follow-placement", intent)
		cmd.ClientOrderID = "follow-other"
		if _, _, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrInvalid) {
			t.Fatal("wrong client ID accepted", err)
		}
	})
}

// An order that reached the venue is retained, and so is its exit, even though
// the source was edited and the watch disabled after the POST.
func TestFollowOrdersAtTheVenueAreRetainedAfterTheSourceChanges(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent := f.intentedRecord(t)
	o := copyOriginal(f.at, "observed_fill")
	o.Kind = "edit"
	o.Revision = 2
	f.capture("edit-1", o)
	cmd := placementCommand("follow-placement", intent)
	next, receipt, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal("venue order not retained", err)
	}
	f.j = next
	placement := receipt.Entry.FollowPlacement.Placement
	placedAt := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	exit := exitCommand("follow-exit", placement, intent, "holding_deadline", placedAt)
	if next, _, err = Append(f.j, Command{FollowExit: &exit}, func() time.Time { return placedAt }); err != nil {
		t.Fatal("venue exit not retained", err)
	}
	if _, err = Read(next); err != nil {
		t.Fatal(err)
	}
}

func TestFollowPlacementRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent := f.intentedRecord(t)
	cmd := placementCommand("follow-placement", intent)
	next, _, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.FollowPlacement.Placement.ExecutionAvailable = true
	e.FollowPlacement.Placement.SHA256 = ""
	e.FollowPlacement.Placement.SHA256 = workerplan.Hash(e.FollowPlacement.Placement)
	e.FollowPlacement.SHA256 = ""
	e.FollowPlacement.SHA256 = workerplan.Hash(*e.FollowPlacement)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed placement forgery accepted")
	}
}
