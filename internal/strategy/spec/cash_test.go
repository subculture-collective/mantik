package spec_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// All rates below are synthetic. The series and rule names are invented: the
// op reads whatever series and rule the run declares.

func cashRate() *spec.Expr { return &spec.Expr{Op: "cash_rate"} }

// tbillFilter is programme hypothesis 8's shape: hold no position while the
// rate is above its mean over the last n observations, the asset otherwise.
func tbillFilter(n int) spec.Definition {
	return spec.Definition{Name: "tbill-filter", Score: op("where", op("gt", cashRate(), window("mean", cashRate(), n)), constant(0), constant(1)), Gross: 1, FixedWeight: 1}
}

// syntheticCash dates one rate on every weekday from from to to except skip,
// valued f(i) percent for the i-th rate. Each is known at 16:00 New York on
// the next weekday, so the 16:30 decision on that day sees it.
func syntheticCash(from, to string, skip []string, f func(i int) float64) marketdata.CashRates {
	out := marketdata.CashRates{Series: "SYNTH3M", Rule: "synthetic-next-weekday-1600-ny", Rates: []marketdata.CashRate{}}
	start, _ := time.Parse(time.DateOnly, from)
	for d := start; d.Format(time.DateOnly) <= to; d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || slices.Contains(skip, date) {
			continue
		}
		next := d.AddDate(0, 0, 1)
		for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
			next = next.AddDate(0, 0, 1)
		}
		text := strconv.FormatFloat(f(len(out.Rates)), 'f', 2, 64)
		out.Rates = append(out.Rates, marketdata.CashRate{Date: date, Percent: text, KnownAt: time.Date(next.Year(), next.Month(), next.Day(), 16, 0, 0, 0, newYork).UTC()})
	}
	return out
}

// cashBars adds a cash-rate series to synthetic session bars, serving the
// rates known at each clock as a gate source does.
type cashBars struct {
	sessionBars
	cash marketdata.CashRates
}

func (s cashBars) CashRates(_ context.Context, at time.Time) (marketdata.CashRates, error) {
	out := s.cash
	out.Rates = []marketdata.CashRate{}
	for _, r := range s.cash.Rates {
		if !r.KnownAt.After(at) {
			out.Rates = append(out.Rates, r)
		}
	}
	return out, nil
}

// percent is the published value of the series' rate dated date.
func percent(t *testing.T, c marketdata.CashRates, date string) float64 {
	t.Helper()
	for _, r := range c.Rates {
		if r.Date == date {
			x, _ := strconv.ParseFloat(r.Percent, 64)
			return x
		}
	}
	t.Fatal("no rate dated", date)
	return 0
}

func TestCashRateCompilesAndAddsNoBarWarmup(t *testing.T) {
	for _, n := range []int{126, 189, 252} {
		c, err := spec.CompileFor(tbillFilter(n), 1)
		if err != nil {
			t.Fatal(err)
		}
		s := c.Spec()
		if s.Version != "typed-expr-v2" || s.Warmup != 1 || !slices.Equal(s.Data, []string{strategy.KindCashRates, strategy.KindDailyBars}) || len(s.Params) != 1 || c.CashRateObservations() != n {
			t.Fatalf("%d: %+v, %d observations", n, s, c.CashRateObservations())
		}
		if _, err := s.ID(); err != nil {
			t.Fatal(err)
		}
	}
	// A window over bars still counts sessions; one over cash_rate counts
	// observations and adds none. Outside a window, cash_rate mixes freely.
	for _, c := range []struct {
		e          *spec.Expr
		warm, read int
	}{
		{window("lag", cashRate(), 5), 1, 6},
		{op("add", window("return", field("close"), 20), window("lag", cashRate(), 200)), 21, 201},
		{op("where", op("gt", field("close"), cashRate()), constant(1), constant(0)), 1, 1},
		{window("lag", op("where", op("gt", cashRate(), window("mean", cashRate(), 3)), constant(1), constant(0)), 2), 1, 5},
		{window("return", field("close"), 5), 6, 0},
	} {
		compiled, err := spec.CompileFor(def(c.e), 1)
		if err != nil {
			t.Fatal(err)
		}
		if compiled.Spec().Warmup != c.warm || compiled.CashRateObservations() != c.read {
			t.Errorf("warm-up %d and %d observations, want %d and %d", compiled.Spec().Warmup, compiled.CashRateObservations(), c.warm, c.read)
		}
	}
	for reason, e := range map[string]*spec.Expr{
		"field":                {Op: "cash_rate", Field: "DTB3"},
		"window":               {Op: "cash_rate", Window: 1},
		"value":                {Op: "cash_rate", Value: 1},
		"argument":             {Op: "cash_rate", Args: []*spec.Expr{constant(1)}},
		"window with bars":     window("mean", op("sub", cashRate(), field("close")), 5),
		"window with macro":    window("lag", op("div", cashRate(), macro("PCPI")), 1),
		"window with calendar": window("lag", op("add", cashRate(), nextSession("trading_day_of_month")), 1),
		"nested mix":           window("lag", op("sub", field("close"), window("mean", cashRate(), 5)), 2),
		"observation lookback": window("lag", window("lag", window("lag", cashRate(), 252), 252), 1),
	} {
		_, err := spec.Compile(def(e))
		mix := strings.Contains(reason, "with") || reason == "nested mix"
		if err == nil || mix != strings.Contains(err.Error(), "mixes cash_rate") {
			t.Error(reason, err)
		}
	}
}

// decideAt evaluates e for assets A and B at a clock.
func decideAt(t *testing.T, e *spec.Expr, src strategy.BarSource, at time.Time) (strategy.Decision, error) {
	t.Helper()
	c, err := spec.CompileFor(spec.Definition{Name: "read", Score: e, Gross: 1, FixedWeight: .001}, 2)
	if err != nil {
		t.Fatal(err)
	}
	v, err := strategy.Build(context.Background(), c.Spec(), src, at, []string{"A", "B"}, strategy.Book{})
	if err != nil {
		t.Fatal(err)
	}
	return strategy.Decide(c, v)
}

func TestCashRateValuesFollowTheClockAndCountObservations(t *testing.T) {
	// No rate is dated 2024-03-06, a stock-market session.
	cash := syntheticCash("2024-01-02", "2024-03-29", []string{"2024-03-06"}, func(i int) float64 { return 4 + float64(i)/100 })
	src := cashBars{newSessionBars("2024-01-02", "2024-03-29"), cash}
	p := func(date string) float64 { return percent(t, cash, date) }
	// The rate dated 2024-03-07 is known from 16:00 New York on 2024-03-08.
	known := time.Date(2024, 3, 8, 16, 0, 0, 0, newYork)
	for _, c := range []struct {
		name string
		e    *spec.Expr
		at   time.Time
		want float64
	}{
		{"before its clock", cashRate(), known.Add(-time.Second), p("2024-03-05")},
		{"at its clock", cashRate(), known, p("2024-03-07")},
		{"decision", cashRate(), decision("2024-03-08"), p("2024-03-07")},
		// Offsets count observations: one back from 2024-03-07 is 2024-03-05.
		{"lag 1", window("lag", cashRate(), 1), decision("2024-03-08"), p("2024-03-05")},
		{"lag 2", window("lag", cashRate(), 2), decision("2024-03-08"), p("2024-03-04")},
		{"mean 3", window("mean", cashRate(), 3), decision("2024-03-08"), (p("2024-03-07") + p("2024-03-05") + p("2024-03-04")) / 3},
		// Before its clock, offset 1 is the rate before 2024-03-05.
		{"lag 1 before", window("lag", cashRate(), 1), known.Add(-time.Second), p("2024-03-04")},
	} {
		if got := read(t, c.e, src, c.at); got != thousandths(c.want) {
			t.Errorf("%s: %s, want %s", c.name, got, thousandths(c.want))
		}
	}
	// The value is the published percent, not the bill's money-market yield.
	d := p("2024-03-07")
	if got := read(t, cashRate(), src, decision("2024-03-08")); got != thousandths(d) || got == thousandths(36000*d/(36000-91*d)) {
		t.Errorf("published percent: %s, want %s", got, thousandths(d))
	}
}

func TestCashRateReadsRefuseShortWindowsAndStaleRates(t *testing.T) {
	cash := syntheticCash("2024-01-02", "2024-03-29", nil, func(i int) float64 { return 5 - float64(i)/100 })
	src := cashBars{newSessionBars("2023-12-01", "2024-04-30"), cash}
	// At the 2024-01-05 decision three rates are known: 01-02, 01-03, 01-04.
	if d, err := decideAt(t, window("mean", cashRate(), 3), src, decision("2024-01-05")); err != nil || len(d.Targets) != 2 {
		t.Fatalf("three known rates: %v %+v", err, d)
	}
	for name, c := range map[string]struct {
		e  *spec.Expr
		at time.Time
	}{
		"window longer than known": {window("mean", cashRate(), 4), decision("2024-01-05")},
		"lag past the first rate":  {window("lag", cashRate(), 3), decision("2024-01-05")},
		"no rate known":            {op("add", cashRate(), constant(1)), decision("2024-01-02")},
		// At the 2024-04-08 decision the newest known rate, dated
		// 2024-03-29, is more than 10 days old.
		"stale": {cashRate(), decision("2024-04-08")},
	} {
		d, err := decideAt(t, c.e, src, c.at)
		if !errors.Is(err, marketdata.ErrCashRate) || len(d.Targets) != 0 {
			t.Errorf("%s: %v %+v", name, err, d)
		}
	}
	// A week old, it is still read.
	if _, err := decideAt(t, cashRate(), src, decision("2024-04-05")); err != nil {
		t.Errorf("week-old rate refused: %v", err)
	}
	// A branch that is not selected is not read.
	if _, err := decideAt(t, op("where", op("gt", constant(1), constant(0)), constant(1), window("mean", cashRate(), 50)), src, decision("2024-01-05")); err != nil {
		t.Errorf("unselected branch refused: %v", err)
	}
	// A source without cash rates cannot build the view.
	c, err := spec.CompileFor(tbillFilter(3), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strategy.Build(context.Background(), c.Spec(), src.sessionBars, decision("2024-02-01"), []string{"A"}, strategy.Book{}); err == nil {
		t.Error("built without a cash-rate-capable source")
	}
}

// Hypothesis 8's shape, with the 252-observation mean, runs through the
// engine. With rates rising every observation the rate is above its mean and
// the rule holds nothing; with rates falling it holds the asset from its
// first decision. The condition is checked directly too, so an empty book
// cannot come from a refusal or a missing value.
func TestTBillFilterRunsThroughTheEngine(t *testing.T) {
	for _, c := range []struct {
		name    string
		rate    func(i int) float64
		holding bool
	}{
		{"rising", func(i int) float64 { return 1 + float64(i)/100 }, false},
		{"falling", func(i int) float64 { return 6 - float64(i)/100 }, true},
	} {
		cash := syntheticCash("2024-01-02", "2025-04-30", nil, c.rate)
		src := cashBars{newSessionBars("2025-03-03", "2025-04-30"), cash}
		probe := op("where", op("gt", cashRate(), window("mean", cashRate(), 252)), constant(300), constant(400))
		if got, want := read(t, probe, src, decision("2025-03-03")), map[bool]string{false: thousandths(300), true: thousandths(400)}[c.holding]; got != want {
			t.Errorf("%s: condition gives %q, want %s", c.name, got, want)
		}
		s, err := spec.CompileFor(tbillFilter(252), 1)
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
	// With fewer than 252 rates known at the first decision the run fails
	// instead of deciding on a short window.
	short := cashBars{newSessionBars("2025-03-03", "2025-04-30"), syntheticCash("2024-04-01", "2025-04-30", nil, func(int) float64 { return 4 })}
	s, _ := spec.CompileFor(tbillFilter(252), 1)
	_, err := engine.Run(context.Background(), engine.Config{Strategy: s, Source: short, Assets: []string{"SPY"}, Start: decision(short.dates[0]).Add(-time.Hour), End: available(short.dates[len(short.dates)-1]).Add(time.Hour), InitialCash: "100000", Cost: engine.CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}, Account: account.Cash, Unlevered: true})
	if !errors.Is(err, marketdata.ErrCashRate) {
		t.Errorf("short history: %v", err)
	}
}
