package bluesky

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRecordRawKeepsOneCopyOfAnUnchangedResponse(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "bsky"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	// A leaf from the earlier timestamped naming stays where it is.
	if err := j.WriteOnce("raw-20261201T000000Z-LEGACY.json", []byte(`{}`), 64); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	record := func(url, body string, at time.Time) {
		t.Helper()
		if err := j.RecordRaw("watch-1", "did:plc:alice1111111111111111111", RawCapture{URL: url, RequestedAt: at, CompletedAt: at, HTTPStatus: 200, Body: []byte(body)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	record("https://a.test/feed", `{"feed":[]}`, at)
	record("https://a.test/feed", `{"feed":[]}`, at.Add(30*time.Second))
	if names, _ := j.List("raw-"); len(names) != 2 {
		t.Fatalf("unchanged response was retained again: %v", names)
	}
	record("https://a.test/feed", `{"feed":[1]}`, at.Add(time.Minute))
	record("https://a.test/other", `{"feed":[]}`, at.Add(time.Minute))
	if names, _ := j.List("raw-"); len(names) != 4 {
		t.Fatalf("changed body or request was not retained: %v", names)
	}
}
