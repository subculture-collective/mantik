package programme

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// frozen pins the registry header and every registered entry. An entry is
// frozen before its data is read: changing one fails this test. Adding a
// hypothesis adds a pin and raises the registry version.
var frozen = struct {
	Version int
	Header  string
	Entries map[string]string
}{1, "7c34a2e1088a83a0ec84480278ae8c1dcfba308089ccf8740f2c425fddc47546", map[string]string{
	"j3-spy-tsmom":  "5c685334fcc890277c445472a1ca709e4e1109c68046218a0c1d06e887e39773",
	"j3-sector-mom": "7d349350924b521d946aca87038c07b4527cbb5b5cbf9a6c62ef4b7ff06f759d",
	"trend5-sma210": "06eeb95f3a707a7c22db0b8e9e4ce4bb337c9f4f158fb3a64c6d9dcd836cf026",
}}

func load(t *testing.T) Registry {
	t.Helper()
	r, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistryIsFrozen(t *testing.T) {
	r := load(t)
	if r.Version != frozen.Version || r.Header() != frozen.Header || len(r.Hypotheses) != len(frozen.Entries) {
		t.Fatal("registry header or version changed", r.Version, r.Header())
	}
	for _, h := range r.Hypotheses {
		if got := h.Digest(); got != frozen.Entries[h.Name] {
			t.Fatalf("entry %s changed after registration: %s", h.Name, got)
		}
	}
}

// Owner decisions 5 and 9 (2026-12-03): K = 8 counting the two spent
// hypotheses, one search family, backtest-gate-v3.
func TestProgrammeCountsSpentHypothesesTowardK(t *testing.T) {
	r := load(t)
	if r.K != 8 || r.Family != r.Programme || r.Policy != "backtest-gate-v3" {
		t.Fatal("programme", r.K, r.Family, r.Policy)
	}
	names := []string{}
	for _, h := range r.Hypotheses {
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "j3-spy-tsmom,j3-sector-mom,trend5-sma210" || r.Hypotheses[0].Spent == nil || r.Hypotheses[1].Spent == nil || r.Hypotheses[2].Gate == nil {
		t.Fatal("entries", names)
	}
	if b := r.Budget(nil); b != (Budget{K: 8, Registered: 3, Unregistered: 5, Spent: 2, Ran: 0, Open: 6}) {
		t.Fatal("budget", b)
	}
	if b := r.Budget([]string{"trend5-sma210"}); b.Ran != 1 || b.Open != 5 {
		t.Fatal("budget after a run", b)
	}
}

// Hypothesis 3 is imported from its plan note unchanged: every text field
// taken from the note appears in it word for word.
func TestHypothesisThreeMatchesItsPlanNote(t *testing.T) {
	r := load(t)
	h, err := r.Hypothesis("trend5-sma210")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../" + h.Source)
	if err != nil {
		t.Fatal(err)
	}
	note := plain(string(raw))
	for field, text := range map[string]string{"statement": h.Statement, "citation": h.Citation.Text, "proposer": h.Proposer.Note, "universe": h.Universe.Rule, "signal": h.Signal, "weights": h.Weights, "cadence": h.Cadence, "benchmark": h.Benchmark, "test window": h.TestWindow, "forward plan": h.ForwardPlan, "open": h.Open[0]} {
		if !strings.Contains(note, plain(text)) {
			t.Errorf("%s differs from the plan note", field)
		}
	}
	for i, n := range []string{"trend5-sma210", "trend5-sma168", "trend5-sma252"} {
		if h.Neighbours[i].Name != n || !strings.Contains(note, "`"+n+"`") || h.Gate.Candidates[i].Name != n {
			t.Error("neighbour", i, h.Neighbours[i])
		}
	}
	// The note's power table: 12% and 97% from 2008, 6% and 74% from 2016.
	for name, want := range map[string][2]string{"from-2008": {"0.1162", "0.9677"}, "from-2016": {"0.0600", "0.7410"}} {
		w, err := h.Gate.Window(name)
		if err != nil || w.Power.Appraisal0_3 != want[0] || w.Power.Appraisal1_0 != want[1] {
			t.Error("power", name, w.Power, err)
		}
	}
	if h.Citation.Date != "2007-06-30" || h.Proposer.Kind != ProposerAgent || HistoricalTest(h, h.Gate.Windows[0]) != nil || HistoricalTest(h, h.Gate.Windows[1]) != nil {
		t.Fatal("hypothesis 3 must be testable on both windows")
	}
	if w, _ := h.Gate.warmup(5); w != 252 {
		t.Fatal("warm-up", w)
	}
}

func TestSecondHypothesisMatchesItsPlanNote(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("j3-sector-mom")
	raw, err := os.ReadFile("../../" + h.Source)
	if err != nil {
		t.Fatal(err)
	}
	note := plain(string(raw))
	for _, text := range []string{h.Statement, h.Universe.Rule, h.Signal, h.TestWindow} {
		if !strings.Contains(note, plain(text)) {
			t.Error("differs from the plan note:", text)
		}
	}
}

// plain folds whitespace and drops bold markers, so wrapped and table text
// compares with the registry's single-line fields.
func plain(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "**", "")
}

func mutate(t *testing.T, f func(*Registry)) error {
	t.Helper()
	r := load(t)
	raw, _ := json.Marshal(r)
	var c Registry
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	f(&c)
	raw, _ = json.Marshal(c)
	_, err := Parse(raw)
	return err
}

func TestRegistryRefusesInvalidEntries(t *testing.T) {
	for name, f := range map[string]func(*Registry){
		"over budget": func(r *Registry) {
			for len(r.Hypotheses) <= r.K {
				h := r.Hypotheses[2]
				h.Number, h.Name = len(r.Hypotheses)+1, fmt.Sprintf("extra-%d", len(r.Hypotheses))
				r.Hypotheses = append(r.Hypotheses, h)
			}
		},
		"duplicate":        func(r *Registry) { r.Hypotheses[1].Name = r.Hypotheses[0].Name },
		"out of order":     func(r *Registry) { r.Hypotheses[2].Number = 4 },
		"other policy":     func(r *Registry) { r.Policy = "backtest-gate-v2" },
		"no family":        func(r *Registry) { r.Family = "" },
		"entry policy":     func(r *Registry) { r.Hypotheses[2].Policy = "backtest-gate-v2" },
		"typed power":      func(r *Registry) { r.Hypotheses[2].Gate.Windows[0].Power.Appraisal1_0 = "0.9900" },
		"power for 2 of K": func(r *Registry) { r.K = 7 },
		"unrecorded live":  func(r *Registry) { r.Hypotheses[2].Proposer.Kind = ProposerUnrecorded },
		"model unnamed":    func(r *Registry) { r.Hypotheses[2].Proposer = Proposer{Kind: ProposerModel} },
		"spent and gate":   func(r *Registry) { r.Hypotheses[2].Spent = r.Hypotheses[0].Spent },
		"no neighbours":    func(r *Registry) { r.Hypotheses[2].Neighbours = r.Hypotheses[2].Neighbours[:2] },
		"recipe order": func(r *Registry) {
			c := r.Hypotheses[2].Gate.Candidates
			c[0], c[1] = c[1], c[0]
		},
		"undated basis":   func(r *Registry) { r.Hypotheses[2].Citation.DateBasis = "" },
		"cheaper stress":  func(r *Registry) { r.Hypotheses[2].Gate.StressCost.FeeBps = "0" },
		"no statement":    func(r *Registry) { r.Hypotheses[2].Statement = "" },
		"bad recipe":      func(r *Registry) { r.Hypotheses[2].Gate.Candidates[0].Expression.Gross = 2 },
		"window reversed": func(r *Registry) { r.Hypotheses[2].Gate.Windows[0].To = "2007-01-01" },
	} {
		if mutate(t, f) == nil {
			t.Error(name, "accepted")
		}
	}
	if err := mutate(t, func(*Registry) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(`{"programme":"x","extra":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

// Owner decision 9: an agent or model entry may use history only with a
// citation dated before its test window.
func TestHistoricalTestNeedsAnEarlierCitation(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("trend5-sma210")
	w := h.Gate.Windows[0]
	for name, c := range map[string]struct {
		kind, date string
		ok         bool
	}{
		"agent cited before":   {ProposerAgent, "2007-06-30", true},
		"agent undated":        {ProposerAgent, "", false},
		"agent cited on start": {ProposerAgent, w.ScoredFrom, false},
		"model cited after":    {ProposerModel, "2009-01-01", false},
		"owner undated":        {ProposerOwner, "", true},
	} {
		e := h
		e.Proposer.Kind, e.Citation.Date = c.kind, c.date
		if err := HistoricalTest(e, w); (err == nil) != c.ok {
			t.Error(name, err)
		}
	}
	for _, spent := range r.Hypotheses[:2] {
		if HistoricalTest(spent, w) == nil {
			t.Error("spent entry may run", spent.Name)
		}
	}
}

func bars(symbol, id string, dates []string) []storage.DailyBar {
	out := []storage.DailyBar{}
	for _, d := range dates {
		out = append(out, storage.DailyBar{AssetID: id, Symbol: symbol, Date: d, Close: "100"})
	}
	return out
}

func weekdays(from string, n int) []string {
	out := []string{}
	for d, _ := time.Parse(time.DateOnly, from); len(out) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

func TestCalendarStartsScoringAtAMonthStartAfterTheWarmUp(t *testing.T) {
	days := weekdays("2015-01-01", 400)
	// From a date: the first month start on or after it, with the warm-up
	// taken from the sessions before it.
	c, err := Calendar(Window{Name: "w", ScoredFrom: "2015-06-01", To: "2016-12-31"}, 50, days)
	if err != nil || c[50] != "2015-06-01" || len(c) != 50+len(days)-slicesIndex(days, "2015-06-01") {
		t.Fatal(c[:3], err)
	}
	// From the history start: the first month start after the warm-up.
	c, err = Calendar(Window{Name: "w", HistoryFrom: "2015-01-01", ScoredFrom: "2015-01-01", To: "2016-12-31"}, 30, days)
	if err != nil || c[30] != "2015-03-02" || c[0] != days[slicesIndex(days, "2015-03-02")-30] {
		t.Fatal(c[:3], c[30], err)
	}
	if _, err = Calendar(Window{Name: "w", ScoredFrom: "2017-06-01", To: "2017-12-31"}, 50, days); err == nil {
		t.Fatal("window beyond the calendar accepted")
	}
	// Without a history start, too little warm-up refuses instead of moving
	// the first scored session.
	if _, err = Calendar(Window{Name: "w", ScoredFrom: "2015-02-01", To: "2016-12-31"}, 50, days); err == nil {
		t.Fatal("warm-up moved the scored start")
	}
	if _, err = Calendar(Window{Name: "w", ScoredFrom: "2015-06-01", To: "2016-12-31"}, 50, append([]string{"2016-01-01"}, days...)); err == nil {
		t.Fatal("unordered calendar accepted")
	}
}

func slicesIndex(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

func TestWalkForwardBuildsTheRegisteredGate(t *testing.T) {
	r := load(t)
	h, _ := r.Hypothesis("trend5-sma210")
	days := weekdays("2015-06-01", 900)
	ids := map[string]string{}
	retained := map[string][]storage.DailyBar{}
	for _, s := range h.Symbols() {
		ids[s] = "id-" + strings.ToLower(s)
		retained[ids[s]] = bars(s, ids[s], days)
	}
	in := RunInput{Hypothesis: h.Name, Window: "from-2016", AsOf: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), PublicationRule: "rule", Calendar: days, Balance: "2000", AssetIDs: ids, Minimum: map[string]backtest.TradeabilityPlan{"trend5-sma210": {}, "trend5-sma168": {}, "trend5-sma252": {}}}
	g, err := WalkForward(r, h, in, retained)
	if err != nil {
		t.Fatal(err)
	}
	p := g.Pooled
	if g.ID != "k8-2026-12-trend5-sma210" || g.Family != r.Family || g.ExperimentID != g.ID || g.BaseCandidate != "trend5-sma210" || g.Policy != "backtest-gate-v3" || g.Benchmark != "declared" || p.Warmup != 252 || p.K != 8 || p.Lag != 5 || g.Calendar[252][:7] != "2017-01" || g.Calendar[0] < "2016-01-04" || len(g.Candidates) != 3 || g.CashSeries != "DTB3" {
		t.Fatal("gate", g.ID, g.Family, p.Warmup, g.Calendar[252], g.Calendar[0])
	}
	if len(p.Benchmark.Components) != 5 || p.Benchmark.Components[0].Asset != "id-spy" || p.Benchmark.Components[0].Weight != "0.2" || len(g.Assets) != 5 {
		t.Fatal("benchmark", p.Benchmark)
	}
	for name, change := range map[string]func(*RunInput, map[string][]storage.DailyBar){
		"reused ticker":   func(_ *RunInput, m map[string][]storage.DailyBar) { m["id-efa"] = bars("EFAX", "id-efa", days) },
		"missing symbol":  func(in *RunInput, _ map[string][]storage.DailyBar) { delete(in.AssetIDs, "DBC") },
		"missing plan":    func(in *RunInput, _ map[string][]storage.DailyBar) { delete(in.Minimum, "trend5-sma252") },
		"unknown window":  func(in *RunInput, _ map[string][]storage.DailyBar) { in.Window = "from-2010" },
		"other entry":     func(in *RunInput, _ map[string][]storage.DailyBar) { in.Hypothesis = "j3-spy-tsmom" },
		"no history 2008": func(in *RunInput, _ map[string][]storage.DailyBar) { in.Window = "from-2008" },
	} {
		in := in
		in.AssetIDs = map[string]string{}
		for k, v := range ids {
			in.AssetIDs[k] = v
		}
		in.Minimum = map[string]backtest.TradeabilityPlan{"trend5-sma210": {}, "trend5-sma168": {}, "trend5-sma252": {}}
		m := map[string][]storage.DailyBar{}
		for k, v := range retained {
			m[k] = v
		}
		change(&in, m)
		if _, err := WalkForward(r, h, in, m); err == nil {
			t.Error(name, "accepted")
		}
	}
}
