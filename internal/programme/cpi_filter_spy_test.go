package programme

import (
	"context"
	"encoding/json"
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
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// cpiLags are hypothesis 7's recipes: how many months before the latest
// 12-month inflation the comparison reads, base first.
var cpiLags = []int{12, 6, 18}

// Hypothesis 7 is imported from the candidates note unchanged: every text
// field appears in its design section or its registration section word for
// word, and the recipes, benchmark and power are the ones it states.
func TestHypothesisSevenMatchesItsNote(t *testing.T) {
	r := load(t)
	h, err := r.Hypothesis("cpi-filter-spy")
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
	if !strings.Contains(note, "Citation date: "+h.Citation.Date+".") || h.Number != 7 || h.Proposer.Kind != ProposerAgent || h.Proposer.Model != "Claude" || h.Registered != "2026-12-06" || h.Weights != "" || h.Cadence != "monthly" {
		t.Error("citation date, proposer, registration or cadence")
	}
	if !slices.Equal(h.Universe.Symbols, []string{"SPY"}) || h.Neighbours[0].Name != h.Name || len(h.Neighbours) != len(cpiLags) {
		t.Error("universe or base", h.Universe.Symbols)
	}
	growth := `{"op":"return","window":12,"args":[{"op":"macro","field":"PCPI"}]}`
	for i, n := range h.Neighbours {
		row := fmt.Sprintf("| `%s` | %s |", n.Name, n.Change)
		if i == 0 {
			row = fmt.Sprintf("| `%s` (base) | %s |", n.Name, n.Change)
		}
		if n.Change != fmt.Sprintf("%d months earlier", cpiLags[i]) || !strings.Contains(note, row) {
			t.Errorf("neighbour %s differs from the registration table", n.Name)
		}
		want := fmt.Sprintf(`{"op":"where","args":[{"op":"gt","args":[%s,{"op":"lag","window":%d,"args":[%s]}]},{"op":"const"},{"op":"const","value":1}]}`, growth, cpiLags[i], growth)
		e := h.Gate.Candidates[i].Expression
		got, _ := json.Marshal(e.Score)
		if string(got) != want || e.Name != n.Name || e.Gross != 1 || !e.LongOnly || !e.Universe || e.Cadence != "monthly" || e.FixedWeight != 1 || e.Top != 0 || e.RankBand != 0 {
			t.Errorf("neighbour %d %s", i, got)
		}
	}
	if !strings.Contains(note, "`where(gt(return(M, 12), lag(return(M, 12), 12)), 0, 1)` with `M` = `{\"op\": \"macro\", \"field\": \"PCPI\"}`, `fixed_weight` 1") {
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
	// states. The design table rounds the same window to 28.0 years.
	w, err := h.Gate.Window("from-1998")
	if err != nil {
		t.Fatal(err)
	}
	sessions := 0
	for d, _ := time.Parse(time.DateOnly, w.ScoredFrom); d.Format(time.DateOnly) <= w.To; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions++
		}
	}
	if len(h.Gate.Windows) != 1 || w.HistoryFrom != "" || !strings.Contains(h.TestWindow, w.ScoredFrom+" to "+w.To) || w.PlannedSessions != sessions || sessions != 7042 || w.Power.Appraisal0_3 != "0.1809" || w.Power.Appraisal1_0 != "0.9974" || !strings.Contains(note, fmt.Sprintf("scoring starts on %s and covers 7,042 sessions", w.ScoredFrom)) || !strings.Contains(note, "0.1809 at an appraisal ratio of 0.3, 0.5578 at 0.5 and 0.9974 at 1.0") || !strings.Contains(note, "| D | 1998-12-01 to 2026-11-30 | 28.0 | 18% | 56% |") {
		t.Error("window", w, sessions)
	}
	if HistoricalTest(h, w) != nil {
		t.Error("must be testable on its window")
	}
	// The first scored decision sees the first PCPI vintage; the session
	// before it sees none, so its warm-up decision holds T-bills.
	first, _ := marketdata.RTDSMVintageKnownAt(engine.DecisionClock(w.ScoredFrom))
	before, _ := marketdata.RTDSMVintageKnownAt(engine.DecisionClock("1998-11-30"))
	if first != storage.RTDSMSeries["PCPI"] || first != "1998-11" || before >= first {
		t.Error("first vintage", first, before)
	}
}

// cpiSource adds retained synthetic PCPI vintages, read at asOf under the
// accepted rule, to synthetic SPY bars.
type cpiSource struct {
	swings
	store *storage.Memory
	asOf  time.Time
}

func (s cpiSource) MacroVintage(ctx context.Context, series string, at time.Time) (marketdata.RTDSMVintage, error) {
	return marketdata.ReadRTDSMVintage(ctx, s.store, series, at, s.asOf)
}

// cpiLevel is a synthetic CPI level whose monthly growth swings on a 30-month
// cycle, so 12-month inflation both rises and falls against each lag. No
// RTDSM workbook is read.
func cpiLevel(month string) float64 {
	m, _ := time.Parse("2006-01", month)
	n := (m.Year()-2000)*12 + int(m.Month()) - 1
	level := 100.0
	for i := range n {
		level *= 1.002 + .002*math.Sin(2*math.Pi*float64(i)/30)
	}
	return level
}

// Each recipe holds all of SPY at a monthly re-target when the latest 12-month
// inflation in the vintage known at the decision is not above its value the
// recipe's lag earlier, and nothing otherwise. Every vintage from 2006-11
// lacks 2006-10, as RTDSM may lack October 2025; a comparison that needs it
// has no score and holds nothing. The expectation is computed here, apart from
// the expression engine.
func TestCpiFilterSpyFollowsInflation(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("cpi-filter-spy")
	const gap = "2006-10"
	store := storage.NewMemory()
	values := []storage.RTDSMValue{}
	held := map[string]map[string]float64{}
	for v, _ := time.Parse("2006-01", "2005-12"); v.Format("2006-01") <= "2008-11"; v = v.AddDate(0, 1, 0) {
		vintage := v.Format("2006-01")
		held[vintage] = map[string]float64{}
		for m, _ := time.Parse("2006-01", "2000-01"); m.Before(v); m = m.AddDate(0, 1, 0) {
			month := m.Format("2006-01")
			if month == gap && vintage > gap {
				continue
			}
			text, _ := storage.CanonicalRTDSMValue(strconv.FormatFloat(cpiLevel(month), 'f', 6, 64))
			x, _ := strconv.ParseFloat(text, 64)
			held[vintage][month] = x
			values = append(values, storage.RTDSMValue{Series: "PCPI", Vintage: vintage, Observation: month, Value: text})
		}
	}
	body := []byte("synthetic PCPI workbook")
	received := time.Date(2009, 1, 2, 12, 0, 0, 0, time.UTC)
	if _, err := store.RetainRTDSM(context.Background(), storage.RTDSMResponse{Series: "PCPI", RequestURL: "https://example.test/PCPI", ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}, values); err != nil {
		t.Fatal(err)
	}

	sessions := []string{}
	for d := time.Date(2005, 11, 1, 0, 0, 0, 0, time.UTC); d.Format(time.DateOnly) <= "2008-12-31"; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions = append(sessions, d.Format(time.DateOnly))
		}
	}
	month := func(m time.Time, back int) string { return m.AddDate(0, -back, 0).Format("2006-01") }
	counts := map[string][3]int{}
	for i, cand := range h.Gate.Candidates {
		c, err := strategyspec.CompileFor(cand.Expression, 1)
		if err != nil {
			t.Fatal(err)
		}
		lag := cpiLags[i]
		var c3 [3]int
		for j, date := range sessions {
			if date < "2006-01-01" || date[:7] == sessions[j-1][:7] {
				continue // only each month's first session re-targets
			}
			at := engine.DecisionClock(date)
			vintage, _ := marketdata.RTDSMVintageKnownAt(at)
			known := held[vintage]
			latest := time.Time{}
			for m := range known {
				if mt, _ := time.Parse("2006-01", m); mt.After(latest) {
					latest = mt
				}
			}
			inflation := func(back int) (float64, bool) {
				x, okX := known[month(latest, back)]
				y, okY := known[month(latest, back+12)]
				return x/y - 1, okX && okY
			}
			now, okNow := inflation(0)
			then, okThen := inflation(lag)
			src := cpiSource{swings{amplitude: map[string]float64{"SPY": .01}, days: sessions[:j]}, store, received}
			v, err := strategy.Build(context.Background(), c.Spec(), src, at, []string{"SPY"}, strategy.Book{})
			if err != nil {
				t.Fatal(err)
			}
			d, err := strategy.Decide(c, v)
			if err != nil {
				t.Fatal(err)
			}
			hold := slices.Equal(d.Targets, []strategy.Target{{Asset: "SPY", Weight: "1.000000000000"}})
			if !hold && len(d.Targets) != 0 {
				t.Fatalf("%s on %s: %+v", cand.Name, date, d.Targets)
			}
			switch want := okNow && okThen && now <= then; {
			case hold != want:
				t.Errorf("%s on %s (vintage %s): holds %v, want %v", cand.Name, date, vintage, hold, want)
			case !okNow || !okThen:
				c3[2]++
			case hold:
				c3[0]++
			default:
				c3[1]++
			}
		}
		counts[cand.Name] = c3
	}
	// Every recipe both holds SPY and stays out over the 36 re-targets, and
	// the missing month leaves at least one comparison unscored.
	for name, c := range counts {
		if c[0] == 0 || c[1] == 0 || c[0]+c[1]+c[2] != 36 {
			t.Errorf("%s: %d held, %d out, %d unscored", name, c[0], c[1], c[2])
		}
	}
	if counts["cpi-filter-spy-lag6"][2] == 0 {
		t.Error("the 6-month neighbour never met the missing month", counts)
	}
}
