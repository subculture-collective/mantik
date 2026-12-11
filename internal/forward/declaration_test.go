package forward

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategyidentity"
)

func TestForwardExactClocks(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	r := Record{Declaration: Declaration{WindowStart: start, WindowEnd: start.Add(30 * 24 * time.Hour), OutcomeDeadline: start.Add(60 * 24 * time.Hour), EligibilityTTLSeconds: 28 * 86400, MaxHoldingSeconds: 28 * 86400, MaxSearchTrials: 8}}
	opened := start.Add(time.Hour)
	for _, tc := range []struct {
		name                    string
		at                      time.Time
		entry, outcome, expired bool
	}{
		{"before", start.Add(-time.Nanosecond), false, false, false},
		{"start", start, true, true, false},
		{"three-weeks", start.Add(21 * 24 * time.Hour), true, true, false},
		{"ttl-before", start.Add(28*24*time.Hour - time.Nanosecond), true, true, false},
		{"ttl-exact", start.Add(28 * 24 * time.Hour), false, true, false},
		{"hold-before", opened.Add(28*24*time.Hour - time.Nanosecond), false, true, false},
		{"hold-exact", opened.Add(28 * 24 * time.Hour), false, true, true},
		{"tail-before", r.Declaration.OutcomeDeadline.Add(-time.Nanosecond), false, true, true},
		{"tail-exact", r.Declaration.OutcomeDeadline, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := r.Clocks(tc.at, 8, opened)
			if v.EntryEligible != tc.entry || v.OutcomeOpen != tc.outcome || v.HoldExpired != tc.expired || v.QualificationCredit {
				t.Fatal(v)
			}
		})
	}
	r.Declaration.EligibilityTTLSeconds = 40 * 86400
	if r.Clocks(r.Declaration.WindowEnd, 8, time.Time{}).EntryEligible {
		t.Fatal("window end must win over TTL")
	}
	if r.Clocks(start, 9, time.Time{}).EntryEligible {
		t.Fatal("registry bound exceeded")
	}
}

func TestForwardExitLeadClocksAndSchema(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	d := Declaration{WindowStart: start, WindowEnd: start.Add(30 * 24 * time.Hour), OutcomeDeadline: start.Add(60 * 24 * time.Hour), EligibilityTTLSeconds: 28 * 86400, MaxHoldingSeconds: 7 * 86400, MaxSearchTrials: 8, ExitLeadSeconds: 86400}
	r := Record{Declaration: d}
	opened := start.Add(time.Hour)
	due := opened.Add(6 * 24 * time.Hour)
	if v := r.Clocks(due.Add(-time.Nanosecond), 8, opened); v.ExitDue || !v.EntryEligible || v.HoldExpired {
		t.Fatal("before lead", v)
	}
	if v := r.Clocks(due, 8, opened); !v.ExitDue || v.EntryEligible || v.HoldExpired || !v.OutcomeOpen {
		t.Fatal("at lead", v)
	}
	if v := r.Clocks(opened.Add(7*24*time.Hour), 8, opened); !v.ExitDue || !v.HoldExpired {
		t.Fatal("at limit", v)
	}
	if v := r.Clocks(due, 8, time.Time{}); v.ExitDue || !v.EntryEligible {
		t.Fatal("flat sleeve has no exit due", v)
	}
	if d.RecordSchema() != SchemaV2 {
		t.Fatal(d.RecordSchema())
	}
	d.ExitLeadSeconds = 0
	if d.RecordSchema() != Schema {
		t.Fatal("zero lead keeps v1")
	}
	raw, e := json.Marshal(d)
	if e != nil || strings.Contains(string(raw), "exit_lead") {
		t.Fatal("zero lead must keep v1 bytes", string(raw), e)
	}
}

func TestForwardExitLeadBounds(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	spec := strategyidentity.Spec{Name: "trend", Version: "1", Data: []string{"daily_bars_adjusted"}}
	bench := strategyidentity.Spec{Name: "cash", Version: "1", Data: []string{"daily_bars_adjusted"}}
	sid, e1 := spec.ID()
	bid, e2 := bench.ID()
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	d := Declaration{ID: "j3-window", Family: "j3-family", GateID: "j3-gate", BookID: "book", SleeveID: "j3", StrategyID: sid, Spec: spec, Benchmark: Benchmark{StrategyID: bid, Spec: bench}, WindowStart: start, WindowEnd: start.Add(30 * 24 * time.Hour), OutcomeDeadline: start.Add(40 * 24 * time.Hour), MaxHoldingSeconds: 7 * 86400, EligibilityTTLSeconds: 28 * 86400, MinSessions: 2, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.05", MaxSearchTrials: 18}
	for _, tc := range []struct {
		lead int64
		ok   bool
	}{{0, true}, {86400, true}, {7*86400 - 1, true}, {-1, false}, {7 * 86400, false}, {8 * 86400, false}} {
		d.ExitLeadSeconds = tc.lead
		if (d.Validate() == nil) != tc.ok {
			t.Fatal(tc.lead, d.Validate())
		}
	}
}

func TestForwardExpectedMaxCycleGapBounds(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	spec := strategyidentity.Spec{Name: "trend", Version: "1", Data: []string{"daily_bars_adjusted"}}
	bench := strategyidentity.Spec{Name: "cash", Version: "1", Data: []string{"daily_bars_adjusted"}}
	sid, e1 := spec.ID()
	bid, e2 := bench.ID()
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	d := Declaration{ID: "j4-window", Family: "j4-family", GateID: "j4-gate", BookID: "book", SleeveID: "j4", StrategyID: sid, Spec: spec, Benchmark: Benchmark{StrategyID: bid, Spec: bench}, WindowStart: start, WindowEnd: start.Add(30 * 24 * time.Hour), OutcomeDeadline: start.Add(40 * 24 * time.Hour), MaxHoldingSeconds: 7 * 86400, EligibilityTTLSeconds: 28 * 86400, MinSessions: 2, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.05", MaxSearchTrials: 18}
	for _, tc := range []struct {
		lead, gap int64
		ok        bool
	}{
		{0, 0, true},     // legacy: no gap declared, no lead required
		{86400, 0, true}, // v2 behaviour unchanged
		{2 * 86400, 86400, true},
		{86400, 86400, false}, // lead must exceed the longest expected gap
		{3600, 86400, false},
		{86400, -1, false},
	} {
		d.ExitLeadSeconds = tc.lead
		d.ExpectedMaxCycleGapSeconds = tc.gap
		if (d.Validate() == nil) != tc.ok {
			t.Fatalf("lead=%d gap=%d ok=%v err=%v", tc.lead, tc.gap, tc.ok, d.Validate())
		}
	}
	d.ExitLeadSeconds, d.ExpectedMaxCycleGapSeconds = 2*86400, 86400
	if d.RecordSchema() != SchemaV3 {
		t.Fatal(d.RecordSchema())
	}
	d.ExpectedMaxCycleGapSeconds = 0
	if d.RecordSchema() != SchemaV2 {
		t.Fatal("zero gap keeps v2", d.RecordSchema())
	}
	raw, e := json.Marshal(d)
	if e != nil || strings.Contains(string(raw), "expected_max_cycle_gap") {
		t.Fatal("zero gap must keep v2 bytes", string(raw), e)
	}
}
