package spec_test

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// All vintages below are synthetic. No RTDSM workbook is read.

func macro(series string) *spec.Expr { return &spec.Expr{Op: "macro", Field: series} }
func window(name string, e *spec.Expr, n int) *spec.Expr {
	return &spec.Expr{Op: name, Window: n, Args: []*spec.Expr{e}}
}

// inflationRegime is the programme's example: hold the asset unless PCPI's
// 12-month growth is above its value 12 months earlier, all within one
// vintage.
func inflationRegime() spec.Definition {
	growth := func() *spec.Expr { return window("return", macro("PCPI"), 12) }
	return spec.Definition{Name: "inflation-regime", Score: op("where", op("gt", growth(), window("lag", growth(), 12)), constant(0), constant(1)), Gross: 1, FixedWeight: 1, Cadence: "monthly"}
}

// synthetic builds one vintage's values: every month from 2003-01 to the month
// before the vintage, valued by f.
func synthetic(series, vintage string, f func(month string) float64) []storage.RTDSMValue {
	out := []storage.RTDSMValue{}
	end, _ := time.Parse("2006-01", vintage)
	for m, _ := time.Parse("2006-01", "2003-01"); m.Before(end); m = m.AddDate(0, 1, 0) {
		month := m.Format("2006-01")
		text, _ := storage.CanonicalRTDSMValue(strconv.FormatFloat(f(month), 'f', 6, 64))
		out = append(out, storage.RTDSMValue{Series: series, Vintage: vintage, Observation: month, Value: text})
	}
	return out
}

// retain stores the vintages as one synthetic workbook response received at
// received.
func retain(t *testing.T, m *storage.Memory, series string, received time.Time, values []storage.RTDSMValue) string {
	t.Helper()
	body := []byte(fmt.Sprintf("synthetic %s workbook %d", series, len(values)))
	resp := storage.RTDSMResponse{Series: series, RequestURL: "https://example.test/" + series, ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}
	if _, err := m.RetainRTDSM(context.Background(), resp, values); err != nil {
		t.Fatal(err)
	}
	return resp.SHA256
}

// index counts months from 2003-01.
func index(month string) float64 {
	m, _ := time.Parse("2006-01", month)
	return float64((m.Year()-2003)*12 + int(m.Month()) - 1)
}

// macroBars adds retained vintages, read at asOf under the accepted rule, to
// synthetic session bars.
type macroBars struct {
	sessionBars
	store *storage.Memory
	asOf  time.Time
}

func (s macroBars) MacroVintage(ctx context.Context, series string, at time.Time) (marketdata.RTDSMVintage, error) {
	return marketdata.ReadRTDSMVintage(ctx, s.store, series, at, s.asOf)
}

// linearPCPI retains PCPI vintages 2005-06 to 2006-06, valued 100 plus the
// month index. From vintage 2006-01 a revision adds 50 to every month.
func linearPCPI(t *testing.T) *storage.Memory {
	t.Helper()
	m := storage.NewMemory()
	values := []storage.RTDSMValue{}
	for v, _ := time.Parse("2006-01", "2005-06"); v.Format("2006-01") <= "2006-06"; v = v.AddDate(0, 1, 0) {
		vintage := v.Format("2006-01")
		values = append(values, synthetic("PCPI", vintage, func(month string) float64 {
			x := 100 + index(month)
			if vintage >= "2006-01" {
				x += 50
			}
			return x
		})...)
	}
	retain(t, m, "PCPI", time.Date(2007, 1, 2, 12, 0, 0, 0, time.UTC), values)
	return m
}

func TestMacroCompilesBindsTheRuleAndAddsNoBarWarmup(t *testing.T) {
	c, err := spec.CompileFor(inflationRegime(), 1)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Spec()
	kind, _ := strategy.KindRTDSM("PCPI")
	if s.Version != "typed-expr-v2" || s.Warmup != 1 || !slices.Equal(s.Data, []string{strategy.KindDailyBars, kind}) || s.Params[spec.RTDSMRuleParam] != marketdata.RTDSMMonthlyVintage || len(s.Params) != 2 {
		t.Fatalf("%+v", s)
	}
	if _, err := s.ID(); err != nil {
		t.Fatal(err)
	}
	// A window over bars still counts sessions; one over a macro series
	// counts months and adds none.
	for want, e := range map[int]*spec.Expr{
		1:  window("mean", macro("EMPLOY"), 24),
		13: window("lag", op("mul", field("close"), macro("IPT")), 12),
		21: op("add", window("return", field("close"), 20), window("lag", macro("IPT"), 200)),
		9:  window("lag", op("add", constant(1), window("return", field("close"), 5)), 3),
	} {
		c, err := spec.CompileFor(def(e), 1)
		if err != nil {
			t.Fatal(err)
		}
		if c.Spec().Warmup != want {
			t.Errorf("warm-up %d, want %d", c.Spec().Warmup, want)
		}
	}
	deep := window("lag", window("lag", window("lag", macro("PCPI"), 252), 252), 1)
	for reason, e := range map[string]*spec.Expr{
		"unknown series":  macro("DTB3"),
		"no series":       {Op: "macro"},
		"window":          {Op: "macro", Field: "PCPI", Window: 1},
		"value":           {Op: "macro", Field: "PCPI", Value: 1},
		"argument":        {Op: "macro", Field: "PCPI", Args: []*spec.Expr{constant(1)}},
		"price field":     field("PCPI"),
		"month lookback":  deep,
		"lower-case name": macro("pcpi"),
	} {
		if _, err := spec.Compile(def(e)); err == nil {
			t.Error("accepted", reason)
		}
	}
}

// Definitions without a macro node keep their strategy IDs. These were
// computed before the macro op existed.
func TestMacroLeavesExistingIDsUnchanged(t *testing.T) {
	for want, d := range map[string]spec.Definition{
		"strategy-dd82aff08947b8ecf7fd708db5bcfac35cbeb4979864d12012d723badf82e3f0": {Name: "tom", Score: turnOfMonth(1, 3), Gross: 1, LongOnly: true},
		"strategy-64e8509a774603c70badecce33632dbc1ef9693cbb8dadb067f2a385d15c51c1": {Name: "lagged-const", Score: window("lag", op("add", constant(1), window("return", field("close"), 5)), 3), Gross: 1},
	} {
		c, err := spec.Compile(d)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := c.Spec().ID(); err != nil || got != want {
			t.Errorf("%s: %s %v", d.Name, got, err)
		}
	}
}

// read evaluates a macro expression for two assets at a clock and returns
// asset A's weight, or "" when it has none. Fixed weight 0.001 makes the
// weight a thousandth of the value.
func read(t *testing.T, e *spec.Expr, src strategy.BarSource, at time.Time) string {
	t.Helper()
	c, err := spec.CompileFor(spec.Definition{Name: "read", Score: e, Gross: 1, FixedWeight: .001}, 2)
	if err != nil {
		t.Fatal(err)
	}
	v, err := strategy.Build(context.Background(), c.Spec(), src, at, []string{"A", "B"}, strategy.Book{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := strategy.Decide(c, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Targets) == 0 {
		return ""
	}
	if len(d.Targets) != 2 || d.Targets[0].Weight != d.Targets[1].Weight {
		t.Fatalf("assets differ: %+v", d.Targets)
	}
	return d.Targets[0].Weight
}

func thousandths(x float64) string { return strconv.FormatFloat(x/1000, 'f', 12, 64) }

func TestMacroValuesFollowTheVintageClock(t *testing.T) {
	src := macroBars{newSessionBars("2005-06-01", "2006-07-31"), linearPCPI(t), time.Date(2007, 6, 1, 0, 0, 0, 0, time.UTC)}
	// Vintage 2006-01 is known from 09:30 New York on 2006-02-01, the first
	// session of February.
	before := time.Date(2006, 2, 1, 9, 29, 59, 0, newYork)
	after := time.Date(2006, 2, 1, 9, 30, 0, 0, newYork)
	for _, c := range []struct {
		name string
		e    *spec.Expr
		at   time.Time
		want float64
	}{
		// Before the clock the latest observation, 2005-11, is unseen and
		// unrevised; from the clock 2005-12 is seen and every month revised.
		{"latest before", macro("PCPI"), before, 100 + 34},
		{"latest after", macro("PCPI"), after, 150 + 35},
		{"revision before", window("lag", macro("PCPI"), 1), before, 100 + 33},
		{"revision after", window("lag", macro("PCPI"), 1), after, 150 + 34},
		{"month-end decision", macro("PCPI"), decision("2006-01-31"), 100 + 34},
		// Offsets count months in the one vintage: 2005-12 over 2004-12.
		{"return", op("mul", window("return", macro("PCPI"), 12), constant(1000)), after, 1000 * ((150+35)/(150+23.0) - 1)},
		{"mean", window("mean", macro("PCPI"), 3), after, 150 + 34},
	} {
		got := read(t, c.e, src, c.at)
		if want := thousandths(c.want); got != want {
			if a, _ := strconv.ParseFloat(got, 64); math.Abs(a-c.want/1000) > 1e-11 {
				t.Errorf("%s: %s, want %s", c.name, got, want)
			}
		}
	}
	// A month the vintage does not hold is missing, and so is a series
	// before the rule knows any vintage of it.
	if got := read(t, window("lag", macro("PCPI"), 36), src, after); got != "" {
		t.Errorf("month before the vintage: %s", got)
	}
	early := macroBars{newSessionBars("1998-10-01", "1998-11-30"), storage.NewMemory(), src.asOf}
	if got := read(t, op("add", macro("PCPI"), constant(1)), early, decision("1998-11-30")); got != "" {
		t.Errorf("PCPI before its first vintage is known: %s", got)
	}
}

// Bars and macro values mix in one expression: each offset counts sessions
// on bars and months on the macro series.
func TestMacroMixesWithBars(t *testing.T) {
	src := macroBars{newSessionBars("2005-06-01", "2006-07-31"), linearPCPI(t), time.Date(2007, 6, 1, 0, 0, 0, 0, time.UTC)}
	at := decision("2006-03-15")
	bars, _ := src.AdjustedBars(context.Background(), "A", at)
	close := func(k int) float64 {
		x, _ := strconv.ParseFloat(bars.Bars[len(bars.Bars)-1-k].Close, 64)
		return x
	}
	// Vintage 2006-02 holds 2003-01 to 2006-01; lag 2 reads 2005-11.
	e := window("lag", op("div", macro("PCPI"), field("close")), 2)
	got, _ := strconv.ParseFloat(read(t, op("mul", e, constant(100)), src, at), 64)
	if want := 100 * (150 + 34) / close(2) / 1000; math.Abs(got-want) > 1e-11 {
		t.Errorf("mixed: %v, want %v", got, want)
	}
}

func TestMacroRefusesUnretainedVintagesAndIncapableSources(t *testing.T) {
	c, err := spec.CompileFor(inflationRegime(), 1)
	if err != nil {
		t.Fatal(err)
	}
	at := decision("2006-03-15")
	bars := newSessionBars("2005-06-01", "2006-07-31")
	if _, err := strategy.Build(context.Background(), c.Spec(), bars, at, []string{"A"}, strategy.Book{}); err == nil {
		t.Error("built without a macro-capable source")
	}
	// Retained after the read clock: refused, not an older vintage.
	late := macroBars{bars, linearPCPI(t), time.Date(2006, 12, 1, 0, 0, 0, 0, time.UTC)}
	if _, err := strategy.Build(context.Background(), c.Spec(), late, at, []string{"A"}, strategy.Book{}); err == nil {
		t.Error("built from a vintage retained after the read clock")
	}
	// A source serving another vintage than the one known is refused.
	wrong := wrongVintage{macroBars{bars, linearPCPI(t), time.Date(2007, 6, 1, 0, 0, 0, 0, time.UTC)}}
	if _, err := strategy.Build(context.Background(), c.Spec(), wrong, at, []string{"A"}, strategy.Book{}); err == nil {
		t.Error("built from a vintage not yet known")
	}
}

type wrongVintage struct{ macroBars }

func (s wrongVintage) MacroVintage(ctx context.Context, series string, at time.Time) (marketdata.RTDSMVintage, error) {
	return s.macroBars.MacroVintage(ctx, series, at.AddDate(0, 1, 0))
}

// The programme's example runs through the engine. PCPI grows at a rising
// rate in every vintage, so 12-month growth always exceeds its value a year
// earlier and the rule holds no position; with a falling rate it holds the
// asset in full from its first monthly decision. The condition is checked
// directly too, so an empty book cannot come from missing values.
func TestInflationRegimeRunsThroughTheEngine(t *testing.T) {
	for _, c := range []struct {
		name    string
		rate    func(i float64) float64
		holding bool
	}{
		{"rising", func(i float64) float64 { return 0.0004 * i * i }, false},
		{"falling", func(i float64) float64 { return 2 * math.Sqrt(i+1) }, true},
	} {
		m := storage.NewMemory()
		values := []storage.RTDSMValue{}
		for v, _ := time.Parse("2006-01", "2005-12"); v.Format("2006-01") <= "2006-05"; v = v.AddDate(0, 1, 0) {
			values = append(values, synthetic("PCPI", v.Format("2006-01"), func(month string) float64 { return 100 * math.Exp(c.rate(index(month))/100) })...)
		}
		retain(t, m, "PCPI", time.Date(2007, 1, 2, 12, 0, 0, 0, time.UTC), values)
		src := macroBars{newSessionBars("2006-01-03", "2006-05-31"), m, time.Date(2007, 6, 1, 0, 0, 0, 0, time.UTC)}
		growth := func() *spec.Expr { return window("return", macro("PCPI"), 12) }
		probe := op("where", op("gt", growth(), window("lag", growth(), 12)), constant(300), constant(400))
		if got, want := read(t, probe, src, decision("2006-03-15")), map[bool]string{false: thousandths(300), true: thousandths(400)}[c.holding]; got != want {
			t.Errorf("%s: condition gives %q, want %s", c.name, got, want)
		}
		s, err := spec.CompileFor(inflationRegime(), 1)
		if err != nil {
			t.Fatal(err)
		}
		r, err := engine.Run(context.Background(), engine.Config{Strategy: s, Source: src, Assets: []string{"SPY"}, Start: decision(src.dates[0]).Add(-time.Hour), End: available(src.dates[len(src.dates)-1]).Add(time.Hour), InitialCash: "100000", Cost: engine.CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}, Account: account.Cash, Unlevered: true})
		if err != nil {
			t.Fatal(c.name, err)
		}
		held := false
		for _, d := range r.Days {
			held = held || len(d.Positions) > 0
		}
		if held != c.holding || c.holding && len(r.Fills) != 1 {
			t.Errorf("%s: held %v, fills %d", c.name, held, len(r.Fills))
		}
	}
}
