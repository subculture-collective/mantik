package secfilings

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/privatejournal"
)

func TestJournalLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sec-journal")
	j, err := OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExistingJournal(dir); !errors.Is(err, privatejournal.ErrBusy) {
		t.Fatalf("expected ErrBusy on second open, got %v", err)
	}
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	cap := RawCapture{
		Endpoint: "/submissions/CIK0001780525.json", URL: "https://data.sec.gov/submissions/CIK0001780525.json",
		RequestedAt: at, CompletedAt: at.Add(time.Second), HTTPStatus: 200, BodySHA256: "abc",
		Body: []byte(`{"cik":"0001780525"}`),
	}
	if err := j.RecordRaw("watch-1", "0001780525", cap, nil); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordRetained(RetainedItem{
		WatchID: "watch-1", CIK: "0001780525", PostID: "0001140361-26-046868-t1",
		Accession: "0001140361-26-046868", Kind: "observed_fill",
		OccurredAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), CaptureID: "cap-1", CaptureSHA256: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	has, err := j.HasRetained("watch-1", "0001140361-26-046868-t1")
	if err != nil || !has {
		t.Fatal(has, err)
	}
	if has, err := j.HasRetained("watch-1", "0001140361-26-046868-h1"); err != nil || has {
		t.Fatal(has, err)
	}
	if err := j.RecordFiling(FilingItem{
		WatchID: "watch-1", CIK: "0001780525", Accession: "0001140361-26-046868",
		Form: "4", ProcessedAt: at, EmittedCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j2, err := OpenExistingJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j2.Close() }()
	if has, err := j2.HasFiling("watch-1", "0001140361-26-046868"); err != nil || !has {
		t.Fatal(has, err)
	}
	if has, err := j2.HasFiling("watch-1", "0001950047-26-011560"); err != nil || has {
		t.Fatal(has, err)
	}
}
