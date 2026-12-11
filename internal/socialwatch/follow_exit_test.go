package socialwatch

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func (f *followFixture) placedRecord(t *testing.T) (FollowProposal, FollowAcceptance, FollowAdmission, FollowExecutionIntent, FollowPlacement) {
	t.Helper()
	proposal, acceptance, admission, intent := f.intentedRecord(t)
	cmd := placementCommand("follow-placement", intent)
	next, receipt, err := Append(f.j, Command{FollowPlacement: &cmd}, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.j = next
	return proposal, acceptance, admission, intent, receipt.Entry.FollowPlacement.Placement
}

func exitCommand(id string, placement FollowPlacement, intent FollowExecutionIntent, reason string, placedAt time.Time) FollowExitCommand {
	deadline := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	_, limit, _, _ := DeriveExecutionTerms("sell", "100", intent.ProposedNotionalCents, intent.StopDistanceBPS)
	return FollowExitCommand{
		ID: id, ReceiverID: testOwner, PlacementID: placement.ID, PlacementSHA256: placement.SHA256,
		ClientOrderID: FollowExitClientOrderID(placement.ID, 0), VenueOrderID: "venue-exit-1", VenueStatus: "new",
		Reason: reason, MarkPrice: "100", DeadlineAt: deadline, StopPriceCents: intent.StopPriceCents,
		Quantity: intent.Quantity, LimitPriceCents: limit, PlacedAt: placedAt,
	}
}

func TestFollowExitRecordingAndDedup(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent, placement := f.placedRecord(t)
	placedAt := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	cmd := exitCommand("follow-exit", placement, intent, "holding_deadline", placedAt)
	next, receipt, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { return placedAt })
	if err != nil || receipt.Entry.FollowExit == nil {
		t.Fatal(receipt, err)
	}
	if receipt.Entry.FollowExitMethod != followExitSourceMethod {
		t.Fatal("method pin")
	}
	x := receipt.Entry.FollowExit.Exit
	if x.Status != "exit_placed_pending_fill" || x.Reason != "holding_deadline" || x.Quantity != intent.Quantity || x.LimitPriceCents != 9995 || x.ExecutionAvailable {
		t.Fatalf("exit = %+v", x)
	}
	cat, err := Read(next)
	if err != nil || len(cat.FollowExits) != 1 || cat.FollowExits[0].ID != x.ID {
		t.Fatalf("catalog = %+v, %v", cat.FollowExits, err)
	}
	f.j = next
	// Exact retry is clock-free; alias selection deduplicates.
	if _, retry, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { panic("historical exit clock") }); err != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal(retry, err)
	}
	alias := exitCommand("follow-exit-alias", placement, intent, "holding_deadline", placedAt)
	_, dup, err := Append(f.j, Command{FollowExit: &alias}, func() time.Time { return placedAt })
	if err != nil || !dup.Entry.FollowExit.FollowExitDuplicate || dup.Entry.FollowExit.Exit.ID != x.ID {
		t.Fatal(dup, err)
	}
}

// A second attempt is its own record; the first keeps its original identity.
func TestFollowExitAttemptsAreSeparateRecords(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent, placement := f.placedRecord(t)
	placedAt := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	first := exitCommand("follow-exit", placement, intent, "holding_deadline", placedAt)
	second := exitCommand("follow-exit-2", placement, intent, "holding_deadline", placedAt)
	second.Attempt, second.ClientOrderID, second.VenueOrderID = 2, FollowExitClientOrderID(placement.ID, 2), "venue-exit-2"
	for _, cmd := range []FollowExitCommand{first, second} {
		next, receipt, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { return placedAt })
		if err != nil || receipt.Entry.FollowExit.FollowExitDuplicate {
			t.Fatal(receipt, err)
		}
		f.j = next
	}
	cat, err := Read(f.j)
	if err != nil || len(cat.FollowExits) != 2 || cat.FollowExits[0].ClientOrderID == cat.FollowExits[1].ClientOrderID {
		t.Fatalf("exits = %+v, %v", cat.FollowExits, err)
	}
	for _, attempt := range []int{0, 1, 3, -2} {
		bad := second
		bad.ID, bad.Attempt = "follow-exit-bad", attempt
		if err := bad.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatal("attempt number does not match its order ID", attempt, err)
		}
	}
}

func TestFollowExitRejectsPrematureAndTampered(t *testing.T) {
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	t.Run("premature deadline", func(t *testing.T) {
		f := newFollowFixture(t)
		_, _, _, intent, placement := f.placedRecord(t)
		cmd := exitCommand("follow-exit", placement, intent, "holding_deadline", placement.PlacedAt)
		if _, _, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { return at }); !errors.Is(err, ErrInvalid) {
			t.Fatal("premature exit accepted", err)
		}
	})
	t.Run("tampered limit", func(t *testing.T) {
		f := newFollowFixture(t)
		_, _, _, intent, placement := f.placedRecord(t)
		placedAt := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
		cmd := exitCommand("follow-exit", placement, intent, "holding_deadline", placedAt)
		cmd.LimitPriceCents = 1
		if _, _, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { return placedAt }); !errors.Is(err, ErrConflict) {
			t.Fatal("tampered limit accepted", err)
		}
	})
	t.Run("stop above mark", func(t *testing.T) {
		f := newFollowFixture(t)
		_, _, _, intent, placement := f.placedRecord(t)
		cmd := exitCommand("follow-exit", placement, intent, "stop_triggered", placement.PlacedAt)
		// Mark 100 > stop 95: Validate must reject.
		if err := cmd.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatal("stop above mark accepted", err)
		}
	})
}

func TestFollowExitRehashForgeryRejected(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent, placement := f.placedRecord(t)
	placedAt := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	cmd := exitCommand("follow-exit", placement, intent, "holding_deadline", placedAt)
	next, _, err := Append(f.j, Command{FollowExit: &cmd}, func() time.Time { return placedAt })
	if err != nil {
		t.Fatal(err)
	}
	bad := clone(next)
	e := &bad.Entries[len(bad.Entries)-1]
	e.FollowExit.Exit.ExecutionAvailable = true
	e.FollowExit.Exit.SHA256 = ""
	e.FollowExit.Exit.SHA256 = workerplan.Hash(e.FollowExit.Exit)
	e.FollowExit.SHA256 = ""
	e.FollowExit.SHA256 = workerplan.Hash(*e.FollowExit)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(*e)
	if _, err := Read(bad); err == nil {
		t.Fatal("rehashed exit forgery accepted")
	}
}
