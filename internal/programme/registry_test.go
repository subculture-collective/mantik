package programme

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// frozen pins the registry header and every registered entry. An entry is
// frozen before its data is read: changing one fails this test. Adding a
// hypothesis adds a pin and raises the registry version.
var frozen = struct {
	Version int
	Header  string
	Entries map[string]string
}{5, "2087474db9570b22a7fd01f94f7ed12cd8004d0ee270940746630102bca33891", map[string]string{
	"j3-spy-tsmom":     "5c685334fcc890277c445472a1ca709e4e1109c68046218a0c1d06e887e39773",
	"j3-sector-mom":    "7d349350924b521d946aca87038c07b4527cbb5b5cbf9a6c62ef4b7ff06f759d",
	"trend5-sma210":    "06eeb95f3a707a7c22db0b8e9e4ce4bb337c9f4f158fb3a64c6d9dcd836cf026",
	"rp6-invvol63":     "ad946e383957706fb0f42d4ccccab868d600ac3f6b4df2cdaae718256d45fae4",
	"lowvol-sector3":   "9ebbb4eb9b259c534532d8d9f5701919d304f0e5017701cdbe8388158faa94c6",
	"tom-spy":          "7553cf61145bf0bf5376b5e71423a07de2874788a55392984a6dc6c87134df11",
	"cpi-filter-spy":   "6c97c97679439e23123a2bd391160c273abcf0d9aaa5da8fe15f0940d5f216db",
	"tbill-filter-spy": "85e5d125e17c7fff42a5f82b4ca5edc610095039e11a3a392bb5a7ab86a4e351",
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
	if strings.Join(names, ",") != "j3-spy-tsmom,j3-sector-mom,trend5-sma210,rp6-invvol63,lowvol-sector3,tom-spy,cpi-filter-spy,tbill-filter-spy" || r.Hypotheses[0].Spent == nil || r.Hypotheses[1].Spent == nil || r.Hypotheses[2].Gate == nil || r.Hypotheses[3].Gate == nil || r.Hypotheses[4].Gate == nil || r.Hypotheses[5].Gate == nil || r.Hypotheses[6].Gate == nil || r.Hypotheses[7].Gate == nil {
		t.Fatal("entries", names)
	}
	if b := r.Budget(nil); b != (Budget{K: 8, Registered: 8, Unregistered: 0, Spent: 2, Ran: 0, Open: 6}) {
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

// Hypotheses 4 and 5 are imported from the candidates note unchanged: every
// text field appears in its design sections or its registration section word
// for word, and the recipes, benchmark and power are the ones it states.
func TestHypothesesFourAndFiveMatchTheirNote(t *testing.T) {
	r := load(t)
	for _, c := range []struct {
		name, op, window, symbols string
		sign, top, warmup         int
		vols                      []int
		power                     [2]string
		half                      float64 // the note's power at appraisal ratio 0.5, in percent
	}{
		{"rp6-invvol63", "div", "from-2008", "SPY,EFA,IEF,VNQ,DBC,GLD", 1, 0, 127, []int{63, 42, 126}, [2]string{"0.1162", "0.9677"}, 37},
		{"lowvol-sector3", "mul", "from-2000", "XLB,XLE,XLF,XLI,XLK,XLP,XLU,XLV,XLY", -1, 3, 253, []int{252, 126, 189}, [2]string{"0.1728", "0.9964"}, 54},
	} {
		h, err := r.Hypothesis(c.name)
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
				t.Errorf("%s: %s differs from the note", c.name, field)
			}
		}
		if !strings.Contains(note, "Citation date: "+h.Citation.Date+".") || h.Proposer.Kind != ProposerAgent || h.Proposer.Model != "Claude" || h.Registered != "2026-12-05" || h.Weights != "" {
			t.Error(c.name, "citation date, proposer or registration")
		}
		if strings.Join(h.Universe.Symbols, ",") != c.symbols || h.Neighbours[0].Name != h.Name {
			t.Error(c.name, "universe or base", h.Universe.Symbols)
		}
		for i, n := range h.Neighbours {
			want := fmt.Sprintf(`{"op":%q,"args":[{"op":"const","value":%d},{"op":"std","window":%d,"args":[{"op":"return","window":1,"args":[{"op":"field","field":"close"}]}]}]}`, c.op, c.sign, c.vols[i])
			e := h.Gate.Candidates[i].Expression
			got, _ := json.Marshal(e.Score)
			if string(got) != want || e.Name != n.Name || e.Gross != 1 || !e.LongOnly || !e.Universe || e.Cadence != "monthly" || e.Top != c.top || e.RankBand != 0 || e.FixedWeight != 0 || n.Change != fmt.Sprintf("%d sessions", c.vols[i]) || !strings.Contains(note, fmt.Sprintf("`%s`", n.Name)) {
				t.Errorf("%s: neighbour %d %s", c.name, i, got)
			}
		}
		if w, err := h.Gate.warmup(len(h.Universe.Symbols)); err != nil || w != c.warmup {
			t.Error(c.name, "warm-up", w, err)
		}
		// Equal weight, to the 12 places a declared weight may carry, summing
		// to exactly 1, on the universe's own symbols.
		b := h.Gate.Benchmark
		sum, n := new(big.Rat), int64(len(h.Universe.Symbols))
		for i, comp := range b.Components {
			w, ok := new(big.Rat).SetString(comp.Weight)
			off := new(big.Rat).Sub(w, big.NewRat(1, n))
			if !ok || comp.Asset != h.Universe.Symbols[i] || len(comp.Weight) != 14 || off.Abs(off).Cmp(big.NewRat(1, 1_000_000_000_000)) > 0 {
				t.Error(c.name, "benchmark component", comp)
			}
			sum.Add(sum, w)
		}
		if sum.Cmp(big.NewRat(1, 1)) != 0 || len(b.Components) != int(n) || b.Rebalance != "monthly" || h.Gate.Account != "cash" || !h.Gate.Unlevered || h.Gate.BaseCost != r.Hypotheses[2].Gate.BaseCost || h.Gate.StressCost != r.Hypotheses[2].Gate.StressCost {
			t.Error(c.name, "benchmark or costs", b)
		}
		// The note's power table: 0.3, 0.5 and 1.0 for the window.
		w, err := h.Gate.Window(c.window)
		if err != nil || len(h.Gate.Windows) != 1 || w.HistoryFrom != "" || !strings.Contains(h.TestWindow, w.ScoredFrom+" to "+w.To) || w.Power.Appraisal0_3 != c.power[0] || w.Power.Appraisal1_0 != c.power[1] || math.Round(backtest.GatePower(.5, w.PlannedSessions, r.K)*100) != c.half {
			t.Error(c.name, "window", w, err)
		}
		if HistoricalTest(h, w) != nil {
			t.Error(c.name, "must be testable on its window")
		}
	}
}

// swings is a synthetic source: each asset alternates between two closes,
// so its daily returns have a fixed, asset-specific spread. Every asset is in
// the universe.
type swings struct {
	amplitude map[string]float64
	days      []string
}

func (s swings) close(a string, i int) float64 { return 100 * (1 + s.amplitude[a]*float64(i%2)) }

func (s swings) AdjustedBars(_ context.Context, a string, at time.Time) (marketdata.Series, error) {
	out := marketdata.Series{AssetID: a, AsOf: at}
	for i, d := range s.days {
		p := strconv.FormatFloat(s.close(a, i), 'f', -1, 64)
		day, _ := time.Parse(time.DateOnly, d)
		out.Bars = append(out.Bars, marketdata.AdjustedBar{Date: d, Open: p, High: p, Low: p, Close: p, Volume: "1000", Raw: storage.DailyBar{AssetID: a, Symbol: a, Date: d, Open: p, Close: p, AvailableAt: day.Add(20 * time.Hour)}})
	}
	return out, nil
}

func (s swings) StockUniverse(_ context.Context, at time.Time) (marketdata.UniverseReport, error) {
	u := marketdata.UniverseReport{AsOf: at, ReferenceObservedAt: at, Members: []marketdata.UniverseMember{}}
	for a := range s.amplitude {
		u.Members = append(u.Members, marketdata.UniverseMember{AssetID: a, Symbol: a, LastSession: s.days[len(s.days)-1], Close: "100", Sessions: len(s.days)})
	}
	return u, nil
}

// volatility is the population standard deviation of the last n one-session
// returns, computed independently of the expression engine.
func (s swings) volatility(a string, n int) float64 {
	rs := []float64{}
	for i := len(s.days) - n; i < len(s.days); i++ {
		rs = append(rs, s.close(a, i)/s.close(a, i-1)-1)
	}
	mean, v := 0.0, 0.0
	for _, r := range rs {
		mean += r / float64(n)
	}
	for _, r := range rs {
		v += (r - mean) * (r - mean) / float64(n)
	}
	return math.Sqrt(v)
}

// On synthetic bars, each registered base recipe weights as its note says:
// hypothesis 4 by inverse volatility normalised to gross 1.0, hypothesis 5
// the three least volatile assets at one third each.
func TestRegisteredRecipesWeightAsTheirNoteStates(t *testing.T) {
	r := load(t)
	decide := func(h Hypothesis, src swings) map[string]float64 {
		t.Helper()
		c, err := strategyspec.CompileFor(h.Gate.Candidates[0].Expression, len(h.Universe.Symbols))
		if err != nil {
			t.Fatal(err)
		}
		last, _ := time.Parse(time.DateOnly, src.days[len(src.days)-1])
		v, err := strategy.Build(context.Background(), c.Spec(), src, last.Add(36*time.Hour), h.Universe.Symbols, strategy.Book{})
		if err != nil {
			t.Fatal(err)
		}
		d, err := strategy.Decide(c, v)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, target := range d.Targets {
			out[target.Asset], _ = strconv.ParseFloat(target.Weight, 64)
		}
		return out
	}
	days := weekdays("2025-01-01", 300)

	h, _ := r.Hypothesis("rp6-invvol63")
	src := swings{amplitude: map[string]float64{}, days: days}
	inverse := 0.0
	for i, s := range h.Universe.Symbols {
		src.amplitude[s] = .01 * float64(i+1)
		inverse += 1 / src.volatility(s, 63)
	}
	got := decide(h, src)
	for _, s := range h.Universe.Symbols {
		if want := 1 / src.volatility(s, 63) / inverse; math.Abs(got[s]-want) > 1e-9 {
			t.Error("inverse volatility weight", s, got[s], want)
		}
	}

	h, _ = r.Hypothesis("lowvol-sector3")
	src = swings{amplitude: map[string]float64{"XLB": .05, "XLE": .09, "XLF": .02, "XLI": .07, "XLK": .08, "XLP": .01, "XLU": .03, "XLV": .06, "XLY": .04}, days: days}
	got = decide(h, src)
	if len(got) != 3 || got["XLP"] != 0.333333333333 || got["XLF"] != 0.333333333333 || got["XLU"] != 0.333333333333 {
		t.Error("three least volatile", got)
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
		"undated basis":  func(r *Registry) { r.Hypotheses[2].Citation.DateBasis = "" },
		"cheaper stress": func(r *Registry) { r.Hypotheses[2].Gate.StressCost.FeeBps = "0" },
		"no statement":   func(r *Registry) { r.Hypotheses[2].Statement = "" },
		"bad recipe":     func(r *Registry) { r.Hypotheses[2].Gate.Candidates[0].Expression.Gross = 2 },
		"no rebalance":   func(r *Registry) { r.Hypotheses[2].Gate.Benchmark.Rebalance = "" },
		"benchmark above the component limit": func(r *Registry) {
			b := &r.Hypotheses[2].Gate.Benchmark
			b.Components = nil
			for i := range 40 {
				b.Components = append(b.Components, strategygate.Component{Asset: fmt.Sprint("A", i), Weight: "0.025"})
			}
		},
		"agent citation undated": func(r *Registry) {
			r.Hypotheses[2].Citation.Date, r.Hypotheses[2].Citation.DateBasis = "", ""
		},
		"agent citation inside the window": func(r *Registry) { r.Hypotheses[2].Citation.Date = "2012-01-31" },
		"option chains": func(r *Registry) {
			cfg := library.Default(library.CoveredCallHold)
			c := &r.Hypotheses[2].Gate.Candidates[0]
			c.Expression = strategyspec.Definition{Name: c.Name, Library: &cfg, Gross: 1}
		},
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
	if g.ID != "k8-2026-12-trend5-sma210" || g.Family != r.Family || g.ExperimentID != g.ID || g.BaseCandidate != "trend5-sma210" || g.Policy != "backtest-gate-v3" || g.Benchmark != "declared" || p.Warmup != 252 || p.K != 8 || p.Lag != 5 || g.Calendar[252][:7] != "2017-01" || g.Calendar[0] < "2016-01-04" || len(g.Candidates) != 3 || g.CashSeries != "RIFSGFSM03_N.B" {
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
