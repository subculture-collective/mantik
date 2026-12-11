package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
)

func qualTestBars(decidedAt time.Time, n int) []storage.DailyBar {
	bars := make([]storage.DailyBar, 0, n)
	day := decidedAt.AddDate(0, 0, -n)
	for i := range n {
		d := day.AddDate(0, 0, i)
		at := time.Date(d.Year(), d.Month(), d.Day(), 21, 0, 0, 0, time.UTC)
		bars = append(bars, storage.DailyBar{
			AssetID: "SPY", Symbol: "SPY", Date: d.Format(time.DateOnly),
			Open: "100", High: "101", Low: "99", Close: "100", VWAP: "100", Volume: 1000,
			ObservedAt: at, PublishedAt: at, AvailableAt: at,
		})
	}
	return bars
}

func TestAssembleQualificationCycle(t *testing.T) {
	decidedAt := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	executeAt := decidedAt.Add(2 * time.Second)
	cfg := library.Default(library.Trend)
	tmpl := IncubationStrategyInput{
		SleeveID: "trend", GateID: "gate-1", Risk: "0.02",
		Library: &cfg,
		Assets:  []string{"SPY"},
	}
	cal := &IncubationCalendar{
		From: decidedAt.AddDate(0, 0, -1).Format(time.DateOnly), Through: decidedAt.Format(time.DateOnly),
		SourceSHA256: strings.Repeat("a", 64), ObservedAt: decidedAt.Add(-time.Minute),
		Sessions: []alpaca.Session{{
			Date:   decidedAt.Format(time.DateOnly),
			OpenAt: decidedAt.Add(-time.Hour), CloseAt: decidedAt.Add(5 * time.Hour),
		}},
	}
	data := QualCycleData{
		Bars: map[string][]storage.DailyBar{"SPY": qualTestBars(decidedAt, 300)},
		Quotes: map[string]account.IncubationQuote{"SPY": {
			Symbol: "SPY", Bid: "99.99", Ask: "100.01", BidQuantity: "100", AskQuantity: "100",
			SourceSHA256: strings.Repeat("b", 64), EvidenceClass: "prospective_market_unqualified",
			OccurredAt: decidedAt.Add(time.Second), ReceivedAt: executeAt,
		}},
		Calendar:        cal,
		BenchmarkSymbol: "SPY",
		BenchmarkIndex:  "100.25",
		Limits:          map[string]string{"SPY": "101"},
		Fees:            map[string]string{"SPY": "1"},
	}
	if !QualSessionOpen(cal, decidedAt) {
		t.Fatal("session should be open")
	}
	input, err := AssembleQualificationCycle("plan-1", "bench-strat", tmpl, data, decidedAt, executeAt)
	if err != nil {
		t.Fatal(err)
	}
	if input.Qualification == nil || input.Qualification.PlanID != "plan-1" {
		t.Fatalf("qualification missing: %+v", input.Qualification)
	}
	if err := input.Qualification.Benchmark.Validate(executeAt); err != nil {
		t.Fatalf("benchmark invalid: %v", err)
	}
	req, err := IncubationRequestFromInput(input)
	if err != nil {
		t.Fatalf("assembled input does not compile: %v", err)
	}
	if req.Qualification == nil || len(req.Strategies) != 1 {
		t.Fatalf("compiled request incomplete: %+v", req)
	}

	// Outside the session the cycle is missed, never assembled/back-filled.
	if _, err := AssembleQualificationCycle("plan-1", "bench-strat", tmpl, data, decidedAt.Add(24*time.Hour), decidedAt.Add(24*time.Hour+2*time.Second)); err == nil {
		t.Fatal("assembly outside session accepted")
	}
}

func TestAppendQualCycleRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	rec := QualCycleRecord{At: time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC), Status: "missed", Reason: "outside_session", DeclarationID: "d1", PlanID: "p1"}
	if err := AppendQualCycleRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "qual-cycles.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"outside_session"`) {
		t.Fatalf("record not appended: %s", raw)
	}
	info, err := os.Stat(filepath.Join(dir, "qual-cycles.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record file mode = %v, want 0600", info.Mode().Perm())
	}
}
