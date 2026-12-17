package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
)

func TestAssembleFrozenJournals(t *testing.T) {
	b, s := filepath.Join(t.TempDir(), "b"), filepath.Join(t.TempDir(), "s")
	bj, err := bluesky.OpenJournal(b)
	if err != nil {
		t.Fatal(err)
	}
	if bj.RecordRetained(bluesky.RetainedItem{CaptureID: "capture", CaptureSHA256: "digest", PostURI: "post"}) != nil || bj.Close() != nil {
		t.Fatal("marker")
	}
	sj, err := secfilings.OpenJournal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "a"} {
		if _, err = sj.RecordMarketFiling(secfilings.MarketFiling{Accession: id, Form: "4", AcceptedAt: start, ProcessedAt: start}); err != nil {
			t.Fatal(err)
		}
	}
	if err = sj.Close(); err != nil {
		t.Fatal(err)
	}
	var first []byte
	for range 2 {
		in := input{Window: &window{ExportedAt: end}}
		if err = assemble(&in, b, s, "Form4", end); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(in)
		if err != nil || first != nil && !bytes.Equal(first, raw) {
			t.Fatal("unstable export")
		}
		first = raw
		var replay input
		if json.Unmarshal(raw, &replay) != nil || len(replay.Receipts) != 1 {
			t.Fatal("missing marker")
		}
		r, err := auditAt(replay, end)
		if err != nil || r.Form4.Observations != 2 || r.Social.Status != "unavailable" {
			t.Fatal(err, r)
		}
	}
	for _, c := range []string{"Social", "Form4", "Books", "SPY", "Copy", "Programme,Programme", "unknown"} {
		if assemble(&input{Window: &window{ExportedAt: end}}, "", "", c, end) == nil {
			t.Fatal(c)
		}
	}
	if assemble(&input{Window: &window{ExportedAt: end}}, "", "", "", end.Add(-1)) == nil {
		t.Fatal("early export")
	}
}
