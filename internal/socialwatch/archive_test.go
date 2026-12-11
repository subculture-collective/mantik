package socialwatch

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// archiveFixture stands in for the storage owner: it holds every entry that
// rotation hands over, by sequence.
type archiveFixture struct{ entries []Entry }

func (a *archiveFixture) rotate(t *testing.T, j Journal, at time.Time, needs []string) Journal {
	t.Helper()
	next, fresh, err := Rotate(j, at, needs)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range fresh {
		if e.Sequence != len(a.entries)+1 || len(a.entries) > 0 && e.PreviousSHA256 != a.entries[len(a.entries)-1].SHA256 || VerifyEntry(e) != nil {
			t.Fatal("archive chain broken at", e.Sequence)
		}
		a.entries = append(a.entries, e)
	}
	if next.Archived == nil || next.Archived.Through != len(a.entries) || next.Archived.HeadSHA256 != a.entries[len(a.entries)-1].SHA256 {
		t.Fatal("archive mark does not name the archive head", next.Archived)
	}
	return next
}

// find returns the archived entries a key names, as the storage owner would.
func (a *archiveFixture) find(key string) []Entry {
	var out []Entry
	for _, e := range a.entries {
		if slices.Contains(e.Keys(), key) {
			out = append(out, e)
		}
	}
	return out
}

func fillerCaptures(t *testing.T, f *followFixture, n int, step time.Duration) {
	t.Helper()
	p := testPolicy("watch-b", "account-b")
	policy := f.append(Command{Policy: &p}).Policy
	for range n {
		f.at = f.at.Add(step)
		id := fmt.Sprintf("filler-%d", f.at.Unix())
		o := testOriginal(id, "post", 1, f.at)
		o.Source.AccountID = "account-b"
		o.Text = "AAPL filler claim " + id
		c := testCapture(id, "watch-b", policy.SHA256, o)
		f.append(Command{Capture: &c})
	}
}

func TestRotateKeepsTheChainAcrossTheArchive(t *testing.T) {
	f := newFollowFixture(t)
	var a archiveFixture
	for round := range 3 {
		fillerCaptures(t, f, 60, 30*time.Minute)
		f.j = a.rotate(t, f.j, f.at, nil)
		if len(f.j.Entries) > MaxEntries/2 {
			t.Fatal("round", round, "kept", len(f.j.Entries))
		}
		catalog, err := Read(f.j)
		if err != nil || len(catalog.Watches) != 2 {
			t.Fatal(err, len(catalog.Watches))
		}
	}
	if len(a.entries) < 3*60 {
		t.Fatal("test archived too little", len(a.entries))
	}
	// Appending continues the sequence and the chain from the archived head.
	head := f.j.Entries[len(f.j.Entries)-1]
	fillerCaptures(t, f, 1, time.Minute)
	last := f.j.Entries[len(f.j.Entries)-1]
	if last.Sequence != head.Sequence+1 || last.PreviousSHA256 != head.SHA256 {
		t.Fatal("append did not continue the chain")
	}
	// The next rotation hands over only what the archive does not hold yet.
	again, fresh, err := Rotate(f.j, f.at, nil)
	if err != nil || len(fresh) != 1 || fresh[0].SHA256 != last.SHA256 || again.Archived.Through != last.Sequence {
		t.Fatal(err, len(fresh))
	}
}

func TestRotatedJournalRefusesTampering(t *testing.T) {
	f := newFollowFixture(t)
	var a archiveFixture
	fillerCaptures(t, f, MaxEntries/4+2, 15*time.Minute)
	j := a.rotate(t, f.j, f.at, nil)
	if len(j.Entries) == j.Archived.Through {
		t.Fatal("nothing left the working journal")
	}
	for name, change := range map[string]func(*Journal){
		"carried entry": func(j *Journal) { j.Entries[0].At = j.Entries[0].At.Add(time.Second) },
		"mark head":     func(j *Journal) { j.Archived.HeadSHA256 = j.Entries[0].SHA256 },
		"mark through":  func(j *Journal) { j.Archived.Through++ },
		"mark time":     func(j *Journal) { j.Archived.At = j.Archived.At.Add(-time.Second) },
		"no mark":       func(j *Journal) { j.Archived = nil },
		"order":         func(j *Journal) { j.Entries[0], j.Entries[1] = j.Entries[1], j.Entries[0] },
	} {
		t.Run(name, func(t *testing.T) {
			bad := j
			bad.Entries = slices.Clone(j.Entries)
			mark := *j.Archived
			bad.Archived = &mark
			change(&bad)
			if _, err := Read(bad); err == nil {
				t.Fatal("tampered journal accepted")
			}
		})
	}
	if _, err := j.Carry([]Entry{{Sequence: j.Archived.Through + 1}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("carried an entry past the archive", err)
	}
	if _, _, err := Rotate(j, f.at, []string{RecordKey("missing")}); !errors.Is(err, ErrConflict) {
		t.Fatal("unknown need accepted", err)
	}
}

func TestRotateKeepsAnOpenCopyFollowAndItFinishes(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent, placement := f.placedRecord(t)
	fillerCaptures(t, f, MaxEntries/4+2, 15*time.Minute)
	var a archiveFixture
	kept := a.rotate(t, f.j, f.at, []string{RecordKey(placement.ID)})
	catalog, err := Read(kept)
	if err != nil || len(catalog.FollowPlacements) != 1 || len(catalog.FollowExecutionIntents) != 1 || len(catalog.FollowAdmissions) != 1 || len(catalog.FollowAcceptances) != 1 || len(catalog.FollowProposals) != 1 {
		t.Fatal("open copy-follow chain left the working journal", err)
	}
	deadline := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	exit := exitCommand("follow-exit", placement, intent, "holding_deadline", deadline)
	finished, receipt, err := Append(kept, Command{FollowExit: &exit}, func() time.Time { return f.at })
	if err != nil || receipt.Entry.FollowExit == nil {
		t.Fatal("kept placement cannot exit", err)
	}

	// Without the need, the chain leaves. The storage owner carries it back
	// for a write that cites it, and the write then succeeds.
	var b archiveFixture
	dropped := b.rotate(t, f.j, f.at, nil)
	if c, err := Read(dropped); err != nil || len(c.FollowPlacements) != 0 {
		t.Fatal("finished chain stayed", err)
	}
	if _, _, err := Append(dropped, Command{FollowExit: &exit}, func() time.Time { return f.at }); !errors.Is(err, ErrConflict) {
		t.Fatal("exit applied without its placement", err)
	}
	var carry []Entry
	asked := map[string]bool{}
	keys := Command{FollowExit: &exit}.Cites()
	for len(keys) > 0 {
		key := keys[0]
		keys = keys[1:]
		if asked[key] {
			continue
		}
		asked[key] = true
		for _, e := range b.find(key) {
			carry = append(carry, e)
			keys = append(keys, e.Cites()...)
		}
	}
	recalled, err := dropped.Carry(carry)
	if err != nil {
		t.Fatal(err)
	}
	_, again, err := Append(recalled, Command{FollowExit: &exit}, func() time.Time { return f.at })
	if err != nil || again.Entry.FollowExit.Exit.ID != receipt.Entry.FollowExit.Exit.ID {
		t.Fatal("recalled placement cannot exit", err)
	}

	// A prefix that ends inside the carried part names its own head.
	n := slices.IndexFunc(finished.Entries, func(e Entry) bool { return e.Sequence > finished.Archived.Through }) - 1
	prefix := finished.Prefix(n)
	if prefix.Archived.Through != prefix.Entries[n-1].Sequence {
		t.Fatal("prefix mark", prefix.Archived)
	}
	if _, err := Read(prefix); err != nil {
		t.Fatal(err)
	}
}

// A journal that keeps an order intent, for example because a dispatch's head
// names it, also keeps the placement recorded for it, so the exit worker
// never finds the intent without its placement and records it again.
func TestRotateKeepsTheIntentsPlacement(t *testing.T) {
	f := newFollowFixture(t)
	_, _, _, intent, placement := f.placedRecord(t)
	fillerCaptures(t, f, MaxEntries/4+2, 15*time.Minute)
	var a archiveFixture
	kept := a.rotate(t, f.j, f.at, []string{RecordKey(intent.ID)})
	catalog, err := Read(kept)
	if err != nil || len(catalog.FollowExecutionIntents) != 1 || len(catalog.FollowPlacements) != 1 || catalog.FollowPlacements[0].ID != placement.ID {
		t.Fatal("kept intent lost its placement", err)
	}
}
