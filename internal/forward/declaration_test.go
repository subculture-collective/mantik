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

func TestForwardAssessmentV2PlanValidation(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	spec := strategyidentity.Spec{Name: "trend", Version: "1", Data: []string{"daily_bars_adjusted"}}
	bench := strategyidentity.Spec{Name: "cash", Version: "1", Data: []string{"daily_bars_adjusted"}}
	sid, _ := spec.ID()
	bid, _ := bench.ID()
	d := Declaration{ID: "j6-window", Family: "j6-family", GateID: "j6-gate", BookID: "book", SleeveID: "j6", StrategyID: sid, Spec: spec, Benchmark: Benchmark{StrategyID: bid, Spec: bench}, WindowStart: start, WindowEnd: start.Add(180 * 24 * time.Hour), OutcomeDeadline: start.Add(200 * 24 * time.Hour), MaxHoldingSeconds: 7 * 86400, EligibilityTTLSeconds: 28 * 86400, MinSessions: 126, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.05", MaxSearchTrials: 18}
	if e := d.Validate(); e != nil {
		t.Fatalf("126-session declaration refused by the 90-day cap: %v", e)
	}
	p := AssessmentPlan{ID: "j6-plan", DeclarationID: d.ID, Policy: AssessmentPolicyV2, TrainEnd: start, HoldoutStart: start.Add(15 * 24 * time.Hour), PurgeSeconds: 7 * 86400, EmbargoSeconds: 7 * 86400, AlphaBasisPoints: 500, ReplayTolerance: "0.01"}
	if e := p.Validate(d, start.Add(-time.Hour)); e != nil {
		t.Fatalf("valid v2 plan refused: %v", e)
	}
	for name, mutate := range map[string]func(*AssessmentPlan, *Declaration){
		"min sessions not 126": func(p *AssessmentPlan, d *Declaration) { d.MinSessions = 90 },
		"window too short":     func(p *AssessmentPlan, d *Declaration) { d.WindowEnd = start.Add(90 * 24 * time.Hour) },
		// 126 sessions can miss the deadline in a holiday-heavy half year.
		"deadline before 126 sessions": func(p *AssessmentPlan, d *Declaration) {
			d.WindowEnd, d.OutcomeDeadline = start.Add(175*24*time.Hour), start.Add(188*24*time.Hour)
		},
		"missing tolerance":  func(p *AssessmentPlan, d *Declaration) { p.ReplayTolerance = "" },
		"negative tolerance": func(p *AssessmentPlan, d *Declaration) { p.ReplayTolerance = "-0.01" },
		"v1 with tolerance": func(p *AssessmentPlan, d *Declaration) {
			p.Policy = AssessmentPolicy
		},
	} {
		d2, p2 := d, p
		mutate(&p2, &d2)
		if e := p2.Validate(d2, start.Add(-time.Hour)); e == nil {
			t.Fatalf("%s: invalid v2 plan accepted", name)
		}
	}
	// Entries may stay eligible for the whole long window, but no longer.
	d.EligibilityTTLSeconds = 180 * 86400
	if e := d.Validate(); e != nil {
		t.Fatal("window-long eligibility refused", e)
	}
	d.EligibilityTTLSeconds++
	if d.Validate() == nil {
		t.Fatal("eligibility beyond the window accepted")
	}
	short := d
	short.WindowEnd, short.OutcomeDeadline, short.MinSessions = start.Add(85*24*time.Hour), start.Add(95*24*time.Hour), 2
	short.EligibilityTTLSeconds = 86 * 86400
	if e := short.Validate(); e != nil {
		t.Fatal("short-window eligibility rule changed", e)
	}
	d.EligibilityTTLSeconds = 28 * 86400
	// The 90-day cap still refuses short-session long windows.
	d.MinSessions = 2
	if e := d.Validate(); e == nil {
		t.Fatal("180-day window with MinSessions=2 accepted past the cap")
	}
}

func TestForwardRehearsalSchema(t *testing.T) {
	d := Declaration{ExitLeadSeconds: 86400, ExpectedMaxCycleGapSeconds: 3600}
	if d.RecordSchema() != SchemaV3 {
		t.Fatal(d.RecordSchema())
	}
	d.Rehearsal = true
	if d.RecordSchema() != SchemaV4 {
		t.Fatal(d.RecordSchema())
	}
	raw, e := json.Marshal(d)
	if e != nil || !strings.Contains(string(raw), `"rehearsal":true`) {
		t.Fatal(string(raw), e)
	}
	d.Rehearsal = false
	d.ExpectedMaxCycleGapSeconds = 0
	d.ExitLeadSeconds = 0
	if d.RecordSchema() != Schema {
		t.Fatal("legacy declaration must keep v1")
	}
	raw, _ = json.Marshal(d)
	if strings.Contains(string(raw), "rehearsal") {
		t.Fatalf("legacy bytes changed: %s", raw)
	}
}

func TestForwardHoldToWindowEnd(t *testing.T) {
	start := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	spec := strategyidentity.Spec{Name: "trend", Version: "1", Data: []string{"daily_bars_adjusted"}}
	bench := strategyidentity.Spec{Name: "hold", Version: "1", Data: []string{"daily_bars_adjusted"}}
	sid, e1 := spec.ID()
	bid, e2 := bench.ID()
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	end := start.AddDate(0, 0, 189)
	lead := int64(5 * 86400)
	d := Declaration{ID: "hold-window", Family: "hold-family", GateID: "hold-gate", BookID: "book", SleeveID: "hold", StrategyID: sid, Spec: spec, Benchmark: Benchmark{StrategyID: bid, Spec: bench}, WindowStart: start, WindowEnd: end, OutcomeDeadline: end.AddDate(0, 0, 14), HoldToWindowEnd: true, EligibilityTTLSeconds: int64(end.Sub(start) / time.Second), MinSessions: AssessmentPolicyV2Sessions, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.3", MaxSearchTrials: 1, ExitLeadSeconds: lead, ExpectedMaxCycleGapSeconds: 4 * 86400}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.RecordSchema() != SchemaV5 {
		t.Fatal(d.RecordSchema())
	}
	raw, e := json.Marshal(d)
	if e != nil || !strings.Contains(string(raw), `"hold_to_window_end":true`) {
		t.Fatal(string(raw), e)
	}

	// A position opened on the first day is held well past 90 days: only the
	// window's end limits it.
	r := Record{Declaration: d}
	opened := start.Add(time.Hour)
	exit := end.Add(-time.Duration(lead) * time.Second)
	for _, tc := range []struct {
		name                    string
		at, opened              time.Time
		entry, exitDue, expired bool
	}{
		{"day 100 held", start.AddDate(0, 0, 100), opened, true, false, false},
		{"day 100 flat", start.AddDate(0, 0, 100), time.Time{}, true, false, false},
		{"before exit", exit.Add(-time.Nanosecond), opened, true, false, false},
		{"exit held", exit, opened, false, true, false},
		{"exit flat buys nothing", exit, time.Time{}, false, false, false},
		{"opened late, exit due at the same time", exit, exit.Add(-time.Hour), false, true, false},
		{"window end", end, opened, false, true, true},
	} {
		v := r.Clocks(tc.at, 1, tc.opened)
		if v.EntryEligible != tc.entry || v.ExitDue != tc.exitDue || v.HoldExpired != tc.expired || !v.OutcomeOpen {
			t.Fatal(tc.name, v)
		}
	}
	if !d.EntryEnd().Equal(exit) || !d.HoldLimit(opened).Equal(end) {
		t.Fatal(d.EntryEnd(), d.HoldLimit(opened))
	}

	for name, change := range map[string]func(*Declaration){
		"a limit per position":         func(d *Declaration) { d.MaxHoldingSeconds = 90 * 86400 },
		"no exit lead":                 func(d *Declaration) { d.ExitLeadSeconds, d.ExpectedMaxCycleGapSeconds = 0, 0 },
		"a lead as long as the window": func(d *Declaration) { d.ExitLeadSeconds = int64(end.Sub(start) / time.Second) },
		"a rehearsal":                  func(d *Declaration) { d.Rehearsal = true },
		"an outcome at the window end": func(d *Declaration) { d.OutcomeDeadline = end },
	} {
		bad := d
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted", name)
		}
	}

	// Without the mode, the same declaration is a legacy one and needs a
	// limit per position.
	legacy := d
	legacy.HoldToWindowEnd = false
	if legacy.Validate() == nil {
		t.Fatal("a legacy declaration without a holding limit was accepted")
	}
	legacy.MaxHoldingSeconds = 90 * 86400
	legacy.OutcomeDeadline = end.AddDate(0, 0, 90)
	if legacy.Validate() != nil || legacy.RecordSchema() != SchemaV3 || !legacy.HoldLimit(opened).Equal(opened.Add(90*24*time.Hour)) || !legacy.EntryEnd().Equal(end) {
		t.Fatal(legacy.Validate(), legacy.RecordSchema())
	}
}
