package programme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// tbillMeans are hypothesis 8's recipes: how many observations the mean the
// latest rate is compared with covers, base first.
var tbillMeans = []int{252, 126, 189}

// Hypothesis 8 is imported from the candidates note unchanged: every text
// field appears in its design section or its registration section word for
// word, and the recipes, benchmark and power are the ones it states. Its
// registration moved the programme's cash series to the Board's H.15.
func TestHypothesisEightMatchesItsNote(t *testing.T) {
	r := load(t)
	h, err := r.Hypothesis("tbill-filter-spy")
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
	for field, text := range fields {
		if !strings.Contains(note, plain(text)) {
			t.Errorf("%s differs from the note", field)
		}
	}
	if !strings.Contains(note, "Citation date: "+h.Citation.Date+".") || h.Number != 8 || h.Proposer.Kind != ProposerAgent || h.Proposer.Model != "Claude" || h.Registered != "2026-12-06" || h.Weights != "" || h.Cadence != "monthly" {
		t.Error("citation date, proposer, registration or cadence")
	}
	if r.Version != 5 || r.CashSeries != "RIFSGFSM03_N.B" || !strings.Contains(note, "From registry version 5 the programme's cash series is the Board's `RIFSGFSM03_N.B` under `frb-h15-tb3-second-weekday-1700-ny-v1`") {
		t.Error("cash series", r.Version, r.CashSeries)
	}
	if !slices.Equal(h.Universe.Symbols, []string{"SPY"}) || h.Neighbours[0].Name != h.Name || len(h.Neighbours) != len(tbillMeans) {
		t.Error("universe or base", h.Universe.Symbols)
	}
	for i, n := range h.Neighbours {
		row := fmt.Sprintf("| `%s` | %s |", n.Name, n.Change)
		if i == 0 {
			row = fmt.Sprintf("| `%s` (base) | %s |", n.Name, n.Change)
		}
		if n.Change != fmt.Sprintf("%d observations", tbillMeans[i]) || !strings.Contains(note, row) {
			t.Errorf("neighbour %s differs from the registration table", n.Name)
		}
		want := fmt.Sprintf(`{"op":"where","args":[{"op":"gt","args":[{"op":"cash_rate"},{"op":"mean","window":%d,"args":[{"op":"cash_rate"}]}]},{"op":"const"},{"op":"const","value":1}]}`, tbillMeans[i])
		e := h.Gate.Candidates[i].Expression
		got, _ := json.Marshal(e.Score)
		if string(got) != want || e.Name != n.Name || e.Gross != 1 || !e.LongOnly || !e.Universe || e.Cadence != "monthly" || e.FixedWeight != 1 || e.Top != 0 || e.RankBand != 0 {
			t.Errorf("neighbour %d %s", i, got)
		}
		c, err := strategyspec.CompileFor(e, 1)
		if err != nil || c.CashRateObservations() != tbillMeans[i] {
			t.Errorf("neighbour %d reads %d rates: %v", i, c.CashRateObservations(), err)
		}
	}
	if !strings.Contains(note, "`where(gt(R, mean(R, 252)), 0, 1)` with `R` = `{\"op\": \"cash_rate\"}`, `fixed_weight` 1") {
		t.Error("expression differs from the design section")
	}
	if w, err := h.Gate.warmup(1); err != nil || w != 1 {
		t.Error("warm-up", w, err)
	}
	b := h.Gate.Benchmark
	if b.Name != "spy-total-return" || len(b.Components) != 1 || b.Components[0].Asset != "SPY" || b.Components[0].Weight != "1" || b.Rebalance != "none" || h.Gate.Account != "cash" || !h.Gate.Unlevered || h.Gate.BaseCost != r.Hypotheses[2].Gate.BaseCost || h.Gate.StressCost != r.Hypotheses[2].Gate.StressCost {
		t.Error("benchmark or costs", b)
	}
	// The planned sessions are the exchange sessions from the first scored
	// session to the end, and the power is the one the registration section
	// states. The design table rounds the same window to 32.9 years.
	w, err := h.Gate.Window("from-1994")
	if err != nil {
		t.Fatal(err)
	}
	sessions := 0
	for d, _ := time.Parse(time.DateOnly, w.ScoredFrom); d.Format(time.DateOnly) <= w.To; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions++
		}
	}
	if len(h.Gate.Windows) != 1 || w.HistoryFrom != "" || !strings.Contains(h.TestWindow, w.ScoredFrom+" to "+w.To) || w.PlannedSessions != sessions || sessions != 8283 || w.Power.Appraisal0_3 != "0.2184" || w.Power.Appraisal1_0 != "0.9994" || !strings.Contains(note, fmt.Sprintf("scoring starts on %s and covers 8,283 sessions", w.ScoredFrom)) || !strings.Contains(note, "0.2184 at an appraisal ratio of 0.3, 0.6439 at 0.5 and 0.9994 at 1.0") || !strings.Contains(note, "| E | 1994-01-03 to 2026-11-30 | 32.9 | 22% | 64% |") {
		t.Error("window", w, sessions)
	}
	if HistoricalTest(h, w) != nil {
		t.Error("must be testable on its window")
	}
}

// tbillSource adds a synthetic cash-rate series, served by each rate's clock,
// to synthetic SPY bars.
type tbillSource struct {
	swings
	cash marketdata.CashRates
}

func (s tbillSource) CashRates(_ context.Context, at time.Time) (marketdata.CashRates, error) {
	out := s.cash
	out.Rates = nil
	for _, r := range s.cash.Rates {
		if !r.KnownAt.After(at) {
			out.Rates = append(out.Rates, r)
		}
	}
	return out, nil
}

// secondWeekday17 is the H.15 rule's clock, written out here apart from
// marketdata: 17:00 New York on the second weekday after the rate's date.
func secondWeekday17(date string) time.Time {
	newYork, _ := time.LoadLocation("America/New_York")
	d, _ := time.Parse(time.DateOnly, date)
	for n := 0; n < 2; {
		d = d.AddDate(0, 0, 1)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			n++
		}
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 17, 0, 0, 0, newYork)
}

// Each recipe holds all of SPY at a monthly re-target when the newest rate
// known at the decision is not above the mean of the latest n known rates, and
// nothing otherwise. The synthetic series has a rate on each weekday except
// the second Monday of October and November 11, so means count observations,
// not days. A re-target before 252 rates are known fails the base recipe and
// not the 126-observation one. The expectation is computed here, apart from
// the expression engine.
func TestTbillFilterSpyFollowsTheRate(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("tbill-filter-spy")
	rule := marketdata.CashSeriesRules[r.CashSeries]
	if rule != marketdata.FRBH15TB3SecondWeekday {
		t.Fatalf("cash series %s has rule %q", r.CashSeries, rule)
	}
	series := marketdata.CashRates{Series: r.CashSeries, Rule: rule}
	for d := time.Date(2004, 6, 1, 0, 0, 0, 0, time.UTC); d.Year() < 2008; d = d.AddDate(0, 0, 1) {
		columbus := d.Month() == time.October && d.Weekday() == time.Monday && d.Day() > 7 && d.Day() <= 14
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || columbus || d.Month() == time.November && d.Day() == 11 {
			continue
		}
		i := len(series.Rates)
		percent := strconv.FormatFloat(math.Round(100*(3+2*math.Sin(2*math.Pi*float64(i)/400)+.3*math.Sin(float64(i))))/100, 'f', 2, 64)
		date := d.Format(time.DateOnly)
		clock, err := marketdata.CashRateClock(rule, date)
		if err != nil || !clock.Equal(secondWeekday17(date)) {
			t.Fatalf("rule clock for %s: %v %v", date, clock, err)
		}
		series.Rates = append(series.Rates, marketdata.CashRate{Date: date, Percent: percent, KnownAt: clock})
	}
	sessions := []string{}
	for d := time.Date(2005, 4, 1, 0, 0, 0, 0, time.UTC); d.Year() < 2008; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions = append(sessions, d.Format(time.DateOnly))
		}
	}
	for i, cand := range h.Gate.Candidates {
		c, err := strategyspec.CompileFor(cand.Expression, 1)
		if err != nil {
			t.Fatal(err)
		}
		n := tbillMeans[i]
		held, out, short := 0, 0, 0
		for j, date := range sessions {
			if j == 0 || date[:7] == sessions[j-1][:7] {
				continue // only each month's first session re-targets
			}
			at := engine.DecisionClock(date)
			known := []float64{}
			for _, rate := range series.Rates {
				if !rate.KnownAt.After(at) {
					x, _ := strconv.ParseFloat(rate.Percent, 64)
					known = append(known, x)
				}
			}
			src := tbillSource{swings{amplitude: map[string]float64{"SPY": .01}, days: sessions[:j]}, series}
			v, err := strategy.Build(context.Background(), c.Spec(), src, at, []string{"SPY"}, strategy.Book{})
			if err != nil {
				t.Fatal(err)
			}
			d, err := strategy.Decide(c, v)
			if len(known) < n {
				if !errors.Is(err, marketdata.ErrCashRate) {
					t.Fatalf("%s on %s knows %d rates: %v", cand.Name, date, len(known), err)
				}
				short++
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			mean := 0.0
			for _, x := range known[len(known)-n:] {
				mean += x
			}
			mean /= float64(n)
			hold := slices.Equal(d.Targets, []strategy.Target{{Asset: "SPY", Weight: "1.000000000000"}})
			if !hold && len(d.Targets) != 0 {
				t.Fatalf("%s on %s: %+v", cand.Name, date, d.Targets)
			}
			if want := known[len(known)-1] <= mean; hold != want {
				t.Errorf("%s on %s: holds %v, want %v", cand.Name, date, hold, want)
			}
			if hold {
				held++
			} else {
				out++
			}
		}
		if held == 0 || out == 0 || n == 252 && short == 0 || n == 126 && short != 0 {
			t.Errorf("%s: %d held, %d out, %d short of history", cand.Name, held, out, short)
		}
	}
}
