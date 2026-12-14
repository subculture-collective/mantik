package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func basketFixture(t *testing.T) basketInput {
	t.Helper()
	at := time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC)
	scan := marketscan.Scan{Version: marketscan.Version, SessionDate: "2026-12-11", ObservedAt: at,
		ReferenceObservedAt: at.Add(-time.Hour), Config: marketscan.DefaultConfig()}
	dates, err := datesThrough(scan.SessionDate, at)
	if err != nil {
		t.Fatal(err)
	}
	in := basketInput{ScanID: "scan-1", Scan: scan, Reference: source{ID: "roster", ObservedAt: scan.ReferenceObservedAt},
		Bars:    source{ID: "raw", ObservedAt: at, From: dates[0], Through: scan.SessionDate},
		Actions: source{ID: "actions", ObservedAt: at, From: dates[0], Through: scan.SessionDate}}
	for i := range 21 {
		symbol := fmt.Sprintf("S%02d", i)
		c := candidate{AssetID: "id-" + symbol, Symbol: symbol, Kind: "common_stock", Eligible: new(true),
			ListedFrom: dates[0], Actions: []marketdata.CorporateAction{}}
		for _, d := range dates {
			c.Bars = append(c.Bars, storage.DailyBar{AssetID: c.AssetID, Symbol: symbol, Date: d,
				Open: "50", High: "50", Low: "50", Close: "50", VWAP: "50",
				Volume: 1000000, PublishedAt: at, ObservedAt: at, AvailableAt: at, Revision: 1})
		}
		in.Candidates = append(in.Candidates, c)
	}
	in.Candidates[20].Bars[len(dates)-1].Volume++ // beats a tie at the cutoff
	in.Candidates[0].Actions = []marketdata.CorporateAction{
		{SourceID: "split", Kind: "split", ExDate: dates[len(dates)-5], From: "1", To: "2", KnownAt: at},
		{SourceID: "dividend", Kind: "cash_dividend", ExDate: dates[len(dates)-3], PayDate: dates[len(dates)-1], Amount: "1", KnownAt: at},
	}
	recent := in.Candidates[1]
	recent.Symbol, recent.AssetID = "NEW", "recent"
	recent.ListedFrom = dates[len(dates)-1]
	last := recent.Bars[len(dates)-1]
	last.Symbol, last.AssetID = recent.Symbol, recent.AssetID
	recent.Bars = []storage.DailyBar{last}
	in.Candidates = append(in.Candidates, recent, candidate{AssetID: "fund", Symbol: "FUND", Kind: "fund"},
		candidate{AssetID: "old", Symbol: "OLD", Kind: "common_stock", DelistedOn: dates[0]})
	in.Scan.Counts.Listed = len(in.Candidates) - 1
	in.Scan.Picks = []marketscan.Row{{AssetID: "id-S00", Symbol: "S00", Reason: "Fixture."}}
	return in
}

func TestFreezePointInTime(t *testing.T) {
	in := basketFixture(t)
	first, err := freeze(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := first.Receipt.Selected; len(got) != basketSize || got[0] != "S20" || got[1] != "S00" || got[19] != "S18" {
		t.Fatalf("selection %v", got)
	}
	want := map[string]string{"fund": "fund", "old": "delisted by scan session", "recent": "insufficient adjusted history"}
	for _, row := range first.Receipt.Universe {
		if row.Exclusion != want[row.AssetID] {
			t.Fatalf("%s exclusion %q", row.AssetID, row.Exclusion)
		}
		if row.Symbol == "S00" && (len(row.Actions) != 2 || row.DollarVolume != "50000000.000000000000") {
			t.Fatalf("split or dividend changed raw turnover: %+v", row)
		}
	}
	c := &in.Candidates[0]
	correction := c.Bars[len(c.Bars)-1]
	correction.Revision++
	correction.Volume = 1
	correction.AvailableAt = correction.AvailableAt.Add(time.Minute)
	c.Bars = append(c.Bars, correction)
	amendment := c.Actions[0]
	amendment.KnownAt = amendment.KnownAt.Add(time.Minute)
	amendment.To = "100"
	c.Actions = append(c.Actions, amendment)
	c.DelistedOn = "2026-12-14"
	slices.Reverse(in.Candidates)
	for i := range in.Candidates {
		slices.Reverse(in.Candidates[i].Bars)
		slices.Reverse(in.Candidates[i].Actions)
	}
	second, err := freeze(in)
	if err != nil || second.Digest != first.Digest || second.Receipt.Submission != first.Receipt.Submission {
		t.Fatalf("freeze changed after reordering or revision: %s vs %s: %v", first.Digest, second.Digest, err)
	}
}

func TestFreezeRejectsIncompleteCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		change        func(*basketInput)
	}{
		{"later roster", "original reference", func(in *basketInput) { in.Reference.ObservedAt = in.Scan.ObservedAt }},
		{"partial roster", "listed assets", func(in *basketInput) { in.Scan.Counts.Listed++ }},
		{"action date range", "lacks coverage", func(in *basketInput) { in.Actions.From = in.Scan.SessionDate }},
		{"missing action coverage", "corporate-action coverage", func(in *basketInput) { in.Candidates[0].Actions = nil }},
		{"missing session bar", "missing session bar", func(in *basketInput) { in.Candidates[0].Bars = in.Candidates[0].Bars[1:] }},
		{"short basket", "found 19", func(in *basketInput) { in.Candidates[1].Eligible = new(false); in.Candidates[2].Eligible = new(false) }},
		{"unfinished scan", "completed exchange session", func(in *basketInput) {
			in.Scan.ObservedAt = in.Scan.ObservedAt.Add(-2 * time.Hour)
			in.Reference.ObservedAt = in.Scan.ObservedAt
			in.Scan.ReferenceObservedAt = in.Scan.ObservedAt
			in.Bars.ObservedAt = in.Scan.ObservedAt
			in.Actions.ObservedAt = in.Scan.ObservedAt
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := basketFixture(t)
			tc.change(&in)
			_, err := freeze(in)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %v, want %q", err, tc.message)
			}
		})
	}
}

func TestFrozenSubmissionRetries(t *testing.T) {
	in := basketFixture(t)
	dir := t.TempDir()
	input, receipt := filepath.Join(dir, "input.json"), filepath.Join(dir, "receipt.json")
	writeFixture := func(v any, path string) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(in, input)
	if err := run([]string{"--freeze", input, receipt}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var frozen frozenBasket
	if err := readJSON(receipt, &frozen); err != nil {
		t.Fatal(err)
	}
	in.ScanID = "new-experiment"
	writeFixture(in, input)
	if err := run([]string{"--freeze", input, receipt}, &bytes.Buffer{}); !os.IsExist(err) {
		t.Fatalf("expected existing-receipt error, got %v", err)
	}
	if err := os.Remove(input); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var out bytes.Buffer
		if err := run([]string{"--submission", receipt}, &out); err != nil || out.String() != frozen.Receipt.Submission {
			t.Fatalf("submission bytes changed: %v", err)
		}
		var sub theory.Submission
		if err := json.Unmarshal(out.Bytes(), &sub); err != nil || len(sub.Proposals) != 2 {
			t.Fatalf("expected two proposals: %v", err)
		}
		want := slices.Sorted(slices.Values(frozen.Receipt.Selected))
		for _, p := range sub.Proposals {
			if !slices.Equal(p.Symbols, want) || !sub.NoteAt.Equal(in.Scan.ObservedAt) {
				t.Fatalf("unexpected submission: %+v", sub)
			}
		}
	}
	frozen.Receipt.Submission += " "
	writeFixture(frozen, receipt)
	var out bytes.Buffer
	if err := run([]string{"--submission", receipt}, &out); err == nil || out.Len() != 0 {
		t.Fatalf("tampered receipt emitted bytes: %v", err)
	}
}
