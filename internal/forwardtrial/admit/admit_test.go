package admit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

var day = time.Date(2026, 12, 14, 13, 30, 0, 0, time.UTC)

// testLead keeps a compiled rule on symbols as a lead, distinct by window.
func testLead(t *testing.T, set string, window int, symbols []string, score *float64, checked time.Time) forwardtrial.Lead {
	t.Helper()
	def := spec.Definition{Name: "w", Gross: 1, LongOnly: true, Cadence: "weekly", Score: &spec.Expr{Op: "mean", Window: window, Args: []*spec.Expr{{Op: "field", Field: "close"}}}}
	c, err := spec.CompileFor(def, len(symbols))
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.Spec().ID()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(def)
	th := theory.Theory{Number: 1, Spec: raw, Symbols: symbols, Reason: "r", Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: id, Name: "w", Kind: "expression", Cadence: "weekly", Warmup: window}
	check := theory.Check{Schema: theory.CheckSchema, SetID: set, Number: 1, Attempt: 1, Symbol: symbols[0], StrategyID: id, Name: "w", Status: theory.Lead, Reason: "passed", Score: score,
		Inputs:    theory.CheckInputs{Cash: "1000", Account: "cash", BaseCost: executioncost.Default(), StressCost: executioncost.Model{Version: "next-open-bps-v1", FeeBps: "0", SlippageBps: "20"}, EngineVersion: "engine-v1"},
		StartedAt: checked.Add(-time.Minute), CheckedAt: checked}
	return forwardtrial.Lead{Check: check, Theory: th}
}

func syms(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%02d", prefix, i)
	}
	return out
}

func admittedSets(s Selection) []string {
	out := []string{}
	for _, l := range s.Admit {
		out = append(out, l.Check.SetID)
	}
	return out
}

func TestSelectRanksByScoreThenOldestCheck(t *testing.T) {
	leads := []forwardtrial.Lead{
		testLead(t, "none", 21, []string{"AAA"}, nil, day.Add(-9*time.Hour)),
		testLead(t, "low", 22, []string{"BBB"}, new(0.5), day.Add(-8*time.Hour)),
		testLead(t, "high-late", 23, []string{"CCC"}, new(0.9), day.Add(-2*time.Hour)),
		testLead(t, "high-early", 24, []string{"DDD"}, new(0.9), day.Add(-5*time.Hour)),
	}
	s := Select(leads, nil, "trial-book", nil, nil, nil, day)
	if got := admittedSets(s); !slices.Equal(got, []string{"high-early", "high-late", "low", "none"}) {
		t.Fatal(got)
	}
	if s.Waiting != 4 || s.Running != 4 || !slices.Equal(s.Symbols, []string{"AAA", "BBB", "CCC", "DDD"}) || len(s.Decisions) != 4 {
		t.Fatal(s)
	}
	for _, d := range s.Decisions {
		if d.Status != forwardtrial.Admitted || d.TrialID != forwardtrial.TrialIDs(d.SetID, 1, day).Trial {
			t.Fatal(d)
		}
	}
}

func trialOn(book, set string, symbols []string, deadline time.Time) forwardtrial.Trial {
	ids := forwardtrial.TrialIDs(set, 1, day)
	return forwardtrial.Trial{ID: ids.Trial, BookID: book, SetID: set, Number: 1, StrategyID: "strategy-" + set, Symbols: symbols, SleeveID: ids.Sleeve, OutcomeDeadline: deadline}
}

func TestSelectStopsAtEightRunningTrials(t *testing.T) {
	running := []forwardtrial.Trial{}
	for i := range 7 {
		running = append(running, trialOn("trial-book", fmt.Sprint("r", i), []string{fmt.Sprintf("R%d", i)}, day.AddDate(0, 3, 0)))
	}
	// A trial past its outcome deadline counts only while its sleeve holds
	// something; one on another book never counts.
	ended := trialOn("trial-book", "ended", []string{"END"}, day.Add(-time.Hour))
	other := trialOn("other-book", "other", []string{"OTH"}, day.AddDate(0, 3, 0))
	trials := append(running, ended, other)
	leads := []forwardtrial.Lead{
		testLead(t, "first", 21, []string{"AAA"}, new(0.9), day.Add(-time.Hour)),
		testLead(t, "second", 22, []string{"BBB"}, new(0.8), day.Add(-time.Hour)),
	}
	s := Select(leads, trials, "trial-book", nil, nil, nil, day)
	if got := admittedSets(s); !slices.Equal(got, []string{"first"}) || s.Running != forwardtrial.MaxRunning {
		t.Fatal(got, s.Running)
	}
	if d := s.Decisions[1]; d.SetID != "second" || d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonFull || d.TrialID != "" {
		t.Fatal(d)
	}
	s = Select(leads, trials, "trial-book", map[string]bool{ended.SleeveID: true}, nil, nil, day)
	if got := admittedSets(s); len(got) != 0 || s.Decisions[0].Reason != forwardtrial.ReasonFull {
		t.Fatal(got, s.Decisions)
	}
}

func TestSelectKeepsTheBookWithinSixtyFourSymbols(t *testing.T) {
	// Every trial ever admitted on the book counts, ended or not: the safety
	// worker must keep watching what the book once ordered.
	trials := []forwardtrial.Trial{
		trialOn("trial-book", "a", syms("A", 20), day.Add(-time.Hour)),
		trialOn("trial-book", "b", syms("B", 20), day.Add(-time.Hour)),
		trialOn("trial-book", "c", syms("C", 20), day.Add(-time.Hour)),
	}
	leads := []forwardtrial.Lead{
		testLead(t, "wide", 21, syms("W", 5), new(0.9), day.Add(-time.Hour)),
		// Covered symbols cost nothing; four new ones reach 64 exactly.
		testLead(t, "fits", 22, append(syms("A", 3), syms("F", 4)...), new(0.8), day.Add(-time.Hour)),
		testLead(t, "late", 23, []string{"ZZZ"}, new(0.7), day.Add(-time.Hour)),
	}
	s := Select(leads, trials, "trial-book", nil, nil, nil, day)
	if got := admittedSets(s); !slices.Equal(got, []string{"fits"}) || len(s.Symbols) != forwardtrial.MaxSymbols {
		t.Fatal(got, len(s.Symbols))
	}
	for i, want := range []string{forwardtrial.ReasonSymbols, forwardtrial.ReasonAdmitted, forwardtrial.ReasonSymbols} {
		if s.Decisions[i].Reason != want {
			t.Fatal(i, s.Decisions[i])
		}
	}
}

func TestSelectAdmitsALeadOnceAndRecordsOnlyChangedSkips(t *testing.T) {
	done := testLead(t, "done", 21, []string{"AAA"}, new(0.9), day.Add(-time.Hour))
	twin := testLead(t, "twin", 21, []string{"AAA"}, new(0.8), day.Add(-time.Hour))
	full := testLead(t, "full", 22, []string{"BBB"}, new(0.7), day.Add(-time.Hour))
	trials := []forwardtrial.Trial{trialOn("trial-book", "done", []string{"AAA"}, day.AddDate(0, 3, 0))}
	trials[0].StrategyID = done.Theory.StrategyID
	s := Select([]forwardtrial.Lead{done, twin, full}, trials, "trial-book", nil, nil, nil, day)
	// The admitted lead gets no decision; the same strategy from another
	// investigation is refused.
	if len(s.Decisions) != 2 || s.Decisions[0].SetID != "twin" || s.Decisions[0].Reason != forwardtrial.ReasonOwned || admittedSets(s)[0] != "full" {
		t.Fatal(s.Decisions)
	}
	last := map[string]forwardtrial.Decision{forwardtrial.Key("twin", 1): s.Decisions[0]}
	s = Select([]forwardtrial.Lead{done, twin, full}, trials, "trial-book", nil, last, nil, day)
	if len(s.Decisions) != 1 || s.Decisions[0].SetID != "full" {
		t.Fatal(s.Decisions)
	}
	last[forwardtrial.Key("twin", 1)] = forwardtrial.Decision{SetID: "twin", Number: 1, Attempt: 1, Status: forwardtrial.Skipped, Reason: forwardtrial.ReasonFull}
	if s = Select([]forwardtrial.Lead{twin}, trials, "trial-book", nil, last, nil, day); len(s.Decisions) != 1 || s.Decisions[0].Reason != forwardtrial.ReasonOwned {
		t.Fatal(s.Decisions)
	}
}

func TestSelectSkipsUniverseAndChangedTheories(t *testing.T) {
	universe := testLead(t, "universe", 21, []string{"AAA"}, new(0.9), day.Add(-time.Hour))
	var def spec.Definition
	_ = json.Unmarshal(universe.Theory.Spec, &def)
	def.Universe, def.Top = true, 1
	universe.Theory.Spec, _ = json.Marshal(def)
	if c, err := spec.CompileFor(def, 1); err != nil {
		t.Fatal(err)
	} else {
		universe.Theory.StrategyID, _ = c.Spec().ID()
	}
	changed := testLead(t, "changed", 22, []string{"BBB"}, new(0.8), day.Add(-time.Hour))
	changed.Theory.StrategyID = "strategy-" + strings.Repeat("0", 64)
	s := Select([]forwardtrial.Lead{universe, changed}, nil, "trial-book", nil, nil, nil, day)
	if len(s.Admit) != 0 || s.Decisions[0].Reason != forwardtrial.ReasonUniverse || s.Decisions[1].Reason != forwardtrial.ReasonCompile {
		t.Fatal(s.Decisions)
	}
}

func TestBuildDeclaresTheWindowBeforeItOpens(t *testing.T) {
	l := testLead(t, "20261212T041445Z-LEE", 21, []string{"LEE", "GCI"}, new(0.9), day.Add(-2*time.Hour))
	at, start := day.Add(-time.Hour), day
	r, err := Build(l, "trial-book", "ftr-2026-12-14-abc", start, at)
	if err != nil {
		t.Fatal(err)
	}
	d, p := r.Declaration, r.Plan
	if !d.WindowStart.Equal(start) || d.MinSessions != forward.AssessmentPolicyV2Sessions || d.BookID != "trial-book" || d.SleeveID != r.Trial.SleeveID || d.GateID != r.Gate.ID || d.StrategyID != l.Theory.StrategyID {
		t.Fatal(d)
	}
	if d.Benchmark.Spec.Name != "hold" || d.Benchmark.Spec.Params["asset"] != BenchmarkAsset {
		t.Fatal(d.Benchmark)
	}
	// A trial holds each position as long as its rule says and sells
	// everything before its window ends; its outcome closes 14 days later.
	if !d.HoldToWindowEnd || d.MaxHoldingSeconds != 0 || d.RecordSchema() != forward.SchemaV5 || !d.WindowEnd.Equal(start.AddDate(0, 0, WindowDays)) || !d.OutcomeDeadline.Equal(d.WindowEnd.AddDate(0, 0, 14)) || !d.EntryEnd().Equal(d.WindowEnd.Add(-ExitLeadSeconds*time.Second)) {
		t.Fatal(d)
	}
	if SafetyHoldingSeconds < int64(d.WindowEnd.Sub(d.WindowStart)/time.Second) {
		t.Fatal("the safety policy's limit is shorter than a window")
	}
	if p.Policy != forward.AssessmentPolicyForwardOnly || p.DeclarationID != d.ID || p.Validate(d, at) != nil || p.Validate(d, start) == nil {
		t.Fatal(p)
	}
	if !slices.Equal(r.Gate.Assets, []string{"GCI", "LEE"}) || r.Gate.Account != "cash" || r.Gate.Policy != strategygate.PolicyForwardTrial {
		t.Fatal(r.Gate)
	}
	g, err := GateDecision(r.Gate, nil, at)
	if err != nil || g.Status != "forward_only" || !g.AdmitsIncubation() || g.Status != strategygate.AdmissionStatusFor(r.Gate.Policy, false, false) {
		t.Fatal(g, err)
	}
	if r.Trial.Validate() != nil || r.Trial.DeclarationID != d.ID || r.Trial.PlanID != p.ID {
		t.Fatal(r.Trial)
	}
	// A window that is already open cannot be declared.
	if _, err := Build(l, "trial-book", "ftr-2026-12-14-abc", at, at); err == nil {
		t.Fatal("a window opening at admission was declared")
	}
	// The same lead on another day gets a fresh window but the same trial.
	later, err := Build(l, "trial-book", "ftr-2026-12-15-abc", start.AddDate(0, 0, 1), at.AddDate(0, 0, 1))
	if err != nil || later.Trial.ID != r.Trial.ID || later.Gate.ID != r.Gate.ID || later.Declaration.ID == d.ID {
		t.Fatal(later.Trial, err)
	}
}
