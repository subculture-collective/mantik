package programme

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// tomSpyNeighbours are hypothesis 6's recipes: the sessions held at the end
// of one month and the start of the next.
var tomSpyNeighbours = []struct{ last, first int }{{1, 3}, {1, 2}, {2, 3}}

// Hypothesis 6 is imported from the candidates note unchanged: every text
// field appears in its design section or its registration section word for
// word, and the recipes, benchmark and power are the ones it states.
func TestHypothesisSixMatchesItsNote(t *testing.T) {
	r := load(t)
	h, err := r.Hypothesis("tom-spy")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../" + h.Source)
	if err != nil {
		t.Fatal(err)
	}
	note := plain(string(raw))
	fields := map[string]string{"statement": h.Statement, "citation": h.Citation.Text, "citation date basis": h.Citation.DateBasis, "proposer": h.Proposer.Note, "universe": h.Universe.Rule, "signal": h.Signal, "cadence": h.Cadence, "benchmark": h.Benchmark, "test window": h.TestWindow, "forward plan": h.ForwardPlan}
	for i, o := range h.Open {
		fields[fmt.Sprint("open ", i)] = o
	}
	for _, w := range h.Gate.Windows {
		fields["window "+w.Name] = w.Condition
	}
	for _, n := range h.Neighbours {
		fields["neighbour "+n.Name] = n.Change
	}
	for field, text := range fields {
		if !strings.Contains(note, plain(text)) {
			t.Errorf("%s differs from the note", field)
		}
	}
	// The design section names both neighbours in one line.
	if !strings.Contains(note, "Windows of "+h.Neighbours[1].Change+", and "+h.Neighbours[2].Change) {
		t.Error("neighbours differ from the design section")
	}
	if !strings.Contains(note, "Citation date: "+h.Citation.Date+".") || h.Number != 6 || h.Proposer.Kind != ProposerAgent || h.Proposer.Model != "Claude" || h.Registered != "2026-12-05" || h.Weights != "" || h.Cadence != "daily" {
		t.Error("citation date, proposer, registration or cadence")
	}
	if !slices.Equal(h.Universe.Symbols, []string{"SPY"}) || h.Neighbours[0].Name != h.Name {
		t.Error("universe or base", h.Universe.Symbols)
	}
	for i, n := range h.Neighbours {
		c := tomSpyNeighbours[i]
		want := fmt.Sprintf(`{"op":"where","args":[{"op":"lt","args":[{"op":"next_session","field":"trading_day_of_month_from_end"},{"op":"const","value":%g}]},{"op":"const","value":1},{"op":"where","args":[{"op":"lt","args":[{"op":"next_session","field":"trading_day_of_month"},{"op":"const","value":%g}]},{"op":"const","value":1},{"op":"const"}]}]}`, float64(c.last)+.5, float64(c.first)+.5)
		e := h.Gate.Candidates[i].Expression
		got, _ := json.Marshal(e.Score)
		if string(got) != want || e.Name != n.Name || e.Gross != 1 || !e.LongOnly || !e.Universe || e.Cadence != "" || e.Top != 0 || e.RankBand != 0 || e.FixedWeight != 0 || !strings.Contains(note, fmt.Sprintf("`%s`", n.Name)) {
			t.Errorf("neighbour %d %s", i, got)
		}
	}
	if w, err := h.Gate.warmup(1); err != nil || w != 1 {
		t.Error("warm-up", w, err)
	}
	b := h.Gate.Benchmark
	if b.Name != "spy-total-return" || len(b.Components) != 1 || b.Components[0].Asset != "SPY" || b.Components[0].Weight != "1" || b.Rebalance != "none" || h.Gate.Account != "cash" || !h.Gate.Unlevered || h.Gate.BaseCost != r.Hypotheses[2].Gate.BaseCost || h.Gate.StressCost != r.Hypotheses[2].Gate.StressCost {
		t.Error("benchmark or costs", b)
	}
	// The planned sessions are the exchange sessions from the first scored
	// session to the end. The power is the one the registration section
	// states; the design table's 23% at 0.3 rounds the window to 33.8 years.
	w, err := h.Gate.Window("from-1993")
	if err != nil {
		t.Fatal(err)
	}
	sessions := 0
	for d, _ := time.Parse(time.DateOnly, w.ScoredFrom); d.Format(time.DateOnly) <= w.To; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions++
		}
	}
	if len(h.Gate.Windows) != 1 || w.HistoryFrom != "" || !strings.Contains(h.TestWindow, w.ScoredFrom+" to "+w.To) || w.PlannedSessions != sessions || sessions != 8497 || w.Power.Appraisal0_3 != "0.2249" || w.Power.Appraisal1_0 != "0.9995" || fmt.Sprintf("%.4f", backtest.GatePower(.5, sessions, r.K)) != "0.6575" || !strings.Contains(note, "0.2249 at an appraisal ratio of 0.3, 0.6575 at 0.5 and 0.9995 at 1.0") {
		t.Error("window", w, sessions)
	}
	if HistoricalTest(h, w) != nil {
		t.Error("must be testable on its window")
	}
}

// Each recipe targets all of SPY exactly when the session its decision fills
// in is one it names, and nothing otherwise. Decisions are made at 16:30 New
// York on each session from 2026-01-12 to 2026-03-31; the last fills on
// April 1, the next month's first session.
func TestTomSpyHoldsTheNamedSessions(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("tom-spy")
	sessions := []string{}
	for d := time.Date(2025, 11, 3, 0, 0, 0, 0, time.UTC); d.Format(time.DateOnly) <= "2026-03-31"; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions = append(sessions, d.Format(time.DateOnly))
		}
	}
	newYork, _ := time.LoadLocation("America/New_York")
	want := [][]string{
		{"2026-01-30", "2026-02-02", "2026-02-03", "2026-02-04", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-04", "2026-03-31", "2026-04-01"},
		{"2026-01-30", "2026-02-02", "2026-02-03", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-31", "2026-04-01"},
		{"2026-01-29", "2026-01-30", "2026-02-02", "2026-02-03", "2026-02-04", "2026-02-26", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-04", "2026-03-30", "2026-03-31", "2026-04-01"},
	}
	for i, cand := range h.Gate.Candidates {
		c, err := strategyspec.CompileFor(cand.Expression, 1)
		if err != nil {
			t.Fatal(err)
		}
		held := []string{}
		for j, date := range sessions {
			if date < "2026-01-12" {
				continue
			}
			day, _ := time.Parse(time.DateOnly, date)
			at := time.Date(day.Year(), day.Month(), day.Day(), 16, 30, 0, 0, newYork)
			v, err := strategy.Build(context.Background(), c.Spec(), swings{amplitude: map[string]float64{"SPY": .01}, days: sessions[:j]}, at, []string{"SPY"}, strategy.Book{})
			if err != nil {
				t.Fatal(err)
			}
			d, err := strategy.Decide(c, v)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case slices.Equal(d.Targets, []strategy.Target{{Asset: "SPY", Weight: "1.000000000000"}}):
				next, _ := exchangecalendar.NextOpen(at)
				held = append(held, next.Format(time.DateOnly))
			case len(d.Targets) != 0:
				t.Fatalf("%s on %s: %+v", cand.Name, date, d.Targets)
			}
		}
		if !slices.Equal(held, want[i]) {
			t.Errorf("%s holds %v, want %v", cand.Name, held, want[i])
		}
	}
}
