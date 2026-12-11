package secfilings

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRecordRawKeepsOneCopyOfAnUnchangedResponse(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "sec"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	for i, body := range []string{`{"a":1}`, `{"a":1}`, `{"a":2}`} {
		now := at.Add(time.Duration(i) * 5 * time.Minute)
		if err := j.RecordRaw("watch-1", "0000320193", RawCapture{URL: "https://data.sec.gov/x", RequestedAt: now, CompletedAt: now, HTTPStatus: 200, Body: []byte(body)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if names, _ := j.List("raw-"); len(names) != 2 {
		t.Fatalf("raw leaves = %v, want one per distinct body", names)
	}
}
