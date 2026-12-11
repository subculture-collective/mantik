package alpaca

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rolloverRun(t *testing.T, j *Journal, s CollectorSpec, control *testCollectorControl, receiver *testCollectorReceiver, id string) {
	t.Helper()
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, freshQuote()) })
	s.Session.ID, s.OwnerID = id, id
	s.Session.IntervalSeconds = 1
	pause := func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	out, err := j.runCollector(context.Background(), client, s, control, receiver, pause)
	if err != nil || out.State != "completed" {
		t.Fatal(out, err)
	}
}

// A rollover exports and verifies the journal, empties its working files and
// leaves it collecting under the same registration.
func TestJournalRolloverExportsAndKeepsCollecting(t *testing.T) {
	j, s, control, receiver := collectorFixture(t)
	archives := t.TempDir()
	rolloverRun(t, j, s, control, receiver, "run-one")
	first, err := j.Rollover(context.Background(), archives)
	if err != nil || first.Sequence != 1 || first.PreviousSHA256 != "" || first.Files == 0 {
		t.Fatal(first, err)
	}
	if _, err := VerifyArchive(context.Background(), filepath.Join(archives, fmt.Sprintf("%s-%06d", j.ID, 1)), first.ArchiveSHA256); err != nil {
		t.Fatal(err)
	}
	status, err := j.Status()
	if err != nil || status.Captures != 0 || status.Inputs != 0 || status.Binding == nil {
		t.Fatal(status, err)
	}
	rolloverRun(t, j, s, control, receiver, "run-two")
	second, err := j.Rollover(context.Background(), archives)
	if err != nil || second.Sequence != 2 || second.PreviousSHA256 != first.SHA256 {
		t.Fatal(second, err)
	}
	if _, err := j.Audit(); err != nil {
		t.Fatal("audit after rollover", err)
	}
	// The second export carries the first rollover's record.
	raw, err := os.ReadFile(filepath.Join(archives, fmt.Sprintf("%s-%06d", j.ID, 2), "files", rolloverName(1)))
	if err != nil || !strings.Contains(string(raw), first.SHA256) {
		t.Fatal("chain not exported", err)
	}
}

// A crash after the record is written finishes on the next open, and an
// altered record stops the chain.
func TestJournalRolloverResumesAndDetectsTampering(t *testing.T) {
	j, s, control, receiver := collectorFixture(t)
	path := j.root.Name()
	archives := t.TempDir()
	rolloverRun(t, j, s, control, receiver, "run-one")
	if _, err := j.Rollover(context.Background(), archives); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "capture-leftover-r1.json"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, rolloverPending), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenExistingJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if _, err := os.Stat(filepath.Join(path, "capture-leftover-r1.json")); !os.IsNotExist(err) {
		t.Fatal("pending rollover not finished", err)
	}
	if _, err := os.Stat(filepath.Join(path, rolloverPending)); !os.IsNotExist(err) {
		t.Fatal("pending marker kept", err)
	}
	record := filepath.Join(path, rolloverName(1))
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(record, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(strings.Replace(string(raw), `"files":`, `"files":9`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Rollover(context.Background(), archives); !errors.Is(err, ErrJournalConflict) {
		t.Fatal("tampered chain accepted", err)
	}
}

// A definitively rejected client ID keeps its rejection fence across
// rollover, so Submit and Order still return ErrPaperRejected with no POST
// instead of degrading to ErrSubmissionUnknown (#214).
func TestJournalRolloverKeepsPaperRejectionFences(t *testing.T) {
	ctx := context.Background()
	p, root, posts := rejectFixture(t, 422, 404)
	if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrPaperRejected) || *posts != 1 {
		t.Fatal("rejection not recorded", err, *posts)
	}
	if _, err := p.journal.Rollover(ctx, t.TempDir()); err != nil {
		t.Fatal("rollover", err)
	}
	if _, err := os.Stat(filepath.Join(root, "paper-rejected-mantik-test.json")); err != nil {
		t.Fatal("rejection fence removed by rollover", err)
	}
	if _, err := os.Stat(filepath.Join(root, "paper-intent-mantik-test.json")); err != nil {
		t.Fatal("intent removed by rollover", err)
	}
	if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrPaperRejected) || *posts != 1 {
		t.Fatal("submit after rollover resubmitted or lost the rejection", err, *posts)
	}
	if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrPaperRejected) || *posts != 1 {
		t.Fatal("order after rollover", err, *posts)
	}
}

func TestJournalRolloverRefusesUnacknowledgedInputs(t *testing.T) {
	j := testOpenJournal(t, filepath.Join(t.TempDir(), "journal"))
	if _, err := j.Retain(recording(goodQuotes)); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Rollover(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "acknowledged") {
		t.Fatal(err)
	}
	if status, err := j.Status(); err != nil || status.Captures != 1 {
		t.Fatal("refused rollover removed evidence", status, err)
	}
}

// A loop archives its journal after a failed run or when the next run would
// not fit, and archives inputs still undelivered after the run that carried
// them, so neither stops collection.
func TestPrepareLoopRunArchivesWhatWouldStopTheLoop(t *testing.T) {
	ctx := context.Background()
	j, s, control, receiver := collectorFixture(t)
	archives := t.TempDir()
	rolloverRun(t, j, s, control, receiver, "run-one")
	if carried, err := j.PrepareLoopRun(ctx, archives, 3, false, nil); err != nil || len(carried) != 0 {
		t.Fatal(carried, err)
	}
	if status, err := j.Status(); err != nil || status.Captures == 0 {
		t.Fatal("a healthy journal was archived", status, err)
	}
	if _, err := j.PrepareLoopRun(ctx, archives, 3, true, nil); err != nil {
		t.Fatal(err)
	}
	if status, err := j.Status(); err != nil || status.Captures != 0 {
		t.Fatal("not archived after a failed run", status, err)
	}
	rolloverRun(t, j, s, control, receiver, "run-two")
	if _, err := j.PrepareLoopRun(ctx, archives, MaxCaptures, false, nil); err != nil {
		t.Fatal(err)
	}
	if status, err := j.Status(); err != nil || status.Captures != 0 {
		t.Fatal("not archived before a run that would not fit", status, err)
	}

	stuck := testOpenJournal(t, filepath.Join(t.TempDir(), "journal"))
	if _, err := stuck.Retain(recording(goodQuotes)); err != nil {
		t.Fatal(err)
	}
	carried, err := stuck.PrepareLoopRun(ctx, archives, 3, true, nil)
	if err != nil || len(carried) == 0 {
		t.Fatal("undelivered inputs got no run to deliver them", carried, err)
	}
	if _, err := stuck.PrepareLoopRun(ctx, archives, 3, true, carried); err != nil {
		t.Fatal(err)
	}
	status, err := stuck.Status()
	if err != nil || status.Captures != 0 || status.Pending != 0 {
		t.Fatal("carried inputs were not archived", status, err)
	}
	_, sequence, err := stuck.latestRollover()
	if err != nil || sequence != 1 {
		t.Fatal(sequence, err)
	}
	raw, err := stuck.read(rolloverName(1), 4096)
	if err != nil || !strings.Contains(string(raw), fmt.Sprintf(`"undelivered":%d`, len(carried))) {
		t.Fatal("record does not count the undelivered inputs", string(raw), err)
	}
}

// An export that stopped before its record was written is set aside, and the
// next rollover uses its name.
func TestJournalRolloverSetsAsideAnInterruptedExport(t *testing.T) {
	j, s, control, receiver := collectorFixture(t)
	archives := t.TempDir()
	rolloverRun(t, j, s, control, receiver, "run-one")
	partial := filepath.Join(archives, fmt.Sprintf("%s-%06d", j.ID, 1))
	if err := os.MkdirAll(filepath.Join(partial, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	record, err := j.Rollover(context.Background(), archives)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyArchive(context.Background(), partial, record.ArchiveSHA256); err != nil {
		t.Fatal(err)
	}
	aside, err := filepath.Glob(partial + ".interrupted-*")
	if err != nil || len(aside) != 1 {
		t.Fatal("partial export not set aside", aside, err)
	}
}
