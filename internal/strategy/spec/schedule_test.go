package spec_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

func sectorMomentum(lookback int, threshold float64) *spec.Expr {
	ret := &spec.Expr{Op: "return", Window: lookback, Args: []*spec.Expr{{Op: "lag", Window: 21, Args: []*spec.Expr{field("close")}}}}
	return op("where", op("gt", op("rank", ret), constant(threshold)), constant(1), constant(0))
}

// Definitions that do not use the new fields hash exactly as before, so
// recorded strategy IDs and trials keep their meaning. The first ID is the
// base candidate of the recorded sector momentum gate
// (docs/plans/j3b-sector-momentum.md); the others were computed on main
// before the fields existed.
func TestExistingDefinitionIDsAreUnchanged(t *testing.T) {
	mix := op("sub", &spec.Expr{Op: "mean", Window: 20, Args: []*spec.Expr{field("close")}}, field("open"))
	for want, d := range map[string]spec.Definition{
		"strategy-fe28a97cdc44281b803668b6e233c45ed276987322c8f533bc39c161279577ce": {Name: "sector-mom-12-1-top3", Score: sectorMomentum(231, .7), Gross: .9, LongOnly: true, Universe: true},
		"strategy-3d9bfa05a4f6405bdd060c57295d100b6851cf62cf02839b2c591584a75faea5": {Name: "long-flat", Score: constant(1), Gross: .2, LongOnly: true},
		"strategy-3bbf5e02ffdda8b47213403c1ca7c1e381af476213fd3159a29a60d4c693be59": {Name: "mix", Score: mix, Gross: 1},
	} {
		for _, compile := range []func(spec.Definition) (*spec.Compiled, error){spec.Compile, func(d spec.Definition) (*spec.Compiled, error) { return spec.CompileFor(d, 5) }} {
			for _, cadence := range []string{"", "daily"} {
				d.Cadence = cadence
				c, err := compile(d)
				if err != nil {
					t.Fatal(err)
				}
				if id, err := c.Spec().ID(); err != nil || id != want {
					t.Fatalf("%s with cadence %q: %s, want %s", d.Name, cadence, id, want)
				}
			}
		}
		// Every new field is part of the identity when set.
		d.Cadence = ""
		base, _ := spec.Compile(d)
		baseID, _ := base.Spec().ID()
		for _, change := range []func(*spec.Definition){
			func(d *spec.Definition) { d.Cadence = "monthly" },
			func(d *spec.Definition) { d.Top = 1 },
			func(d *spec.Definition) { d.Top, d.RankBand = 1, 1 },
			func(d *spec.Definition) { d.FixedWeight = .1 },
		} {
			changed := d
			change(&changed)
			if changed.Top > 0 && !changed.LongOnly {
				continue // refused: top holds no shorts
			}
			c, err := spec.Compile(changed)
			if err != nil {
				t.Fatal(err)
			}
			if id, _ := c.Spec().ID(); id == baseID {
				t.Fatalf("%+v kept the ID %s", changed, id)
			}
		}
	}
}

func TestScheduleAndWeightDeclarationsAreBounded(t *testing.T) {
	for reason, d := range map[string]spec.Definition{
		"unknown cadence":            {Name: "x", Score: constant(1), Gross: 1, Cadence: "yearly"},
		"band without top":           {Name: "x", Score: constant(1), Gross: 1, RankBand: 1},
		"negative top":               {Name: "x", Score: constant(1), Gross: 1, LongOnly: true, Top: -1},
		"top without long only":      {Name: "x", Score: constant(1), Gross: 1, Top: 1},
		"fixed weight above gross":   {Name: "x", Score: constant(1), Gross: .5, FixedWeight: .6},
		"negative fixed weight":      {Name: "x", Score: constant(1), Gross: .5, FixedWeight: -.1},
		"library with cadence":       {Name: "x", Library: ptr(trendConfig()), Gross: trendConfig().Gross, Cadence: "monthly"},
		"library with fixed weights": {Name: "x", Library: ptr(trendConfig()), Gross: trendConfig().Gross, FixedWeight: .1},
	} {
		if _, err := spec.Compile(d); err == nil {
			t.Error("accepted", reason)
		}
	}
	if _, err := spec.CompileFor(def(constant(1)), 0); err == nil {
		t.Error("accepted zero assets")
	}
	if _, err := spec.CompileFor(def(constant(1)), strategy.MaxAssets+1); err == nil {
		t.Error("accepted too many assets")
	}
}

// The per-asset work budget follows the declared asset count: a 200-session
// moving average is too costly across the 1,000-asset maximum but compiles
// for a small universe, and Decide still bounds the actual view.
func TestWorkBudgetFollowsTheAssetCount(t *testing.T) {
	for _, window := range []int{200, 210, 252} {
		above := op("gt", field("close"), &spec.Expr{Op: "mean", Window: window, Args: []*spec.Expr{field("close")}})
		d := def(op("where", above, constant(1), constant(0)))
		if _, err := spec.Compile(d); err == nil {
			t.Fatalf("mean(close,%d) compiled for the maximum universe", window)
		}
		c, err := spec.CompileFor(d, 5)
		if err != nil {
			t.Fatalf("mean(close,%d) on 5 assets: %v", window, err)
		}
		if c.Spec().Warmup != window {
			t.Fatalf("warmup %d", c.Spec().Warmup)
		}
	}
}

func trendConfig() library.Config { return library.Default(library.Trend) }
func ptr[T any](v T) *T           { return &v }

// FixedWeight gives each asset its score times the weight without
// normalising; the rest stays in cash. Above gross, targets scale down.
func TestFixedWeightDoesNotRenormalise(t *testing.T) {
	// A rises and B falls in the fixture, so only A is "in".
	in := op("where", op("gt", field("close"), &spec.Expr{Op: "lag", Window: 1, Args: []*spec.Expr{field("close")}}), constant(1), constant(0))
	for name, tc := range map[string]struct {
		d    spec.Definition
		want []strategy.Target
	}{
		"normalised":   {spec.Definition{Name: "x", Score: in, Gross: 1}, []strategy.Target{{Asset: "A", Weight: "1.000000000000"}}},
		"fixed fifth":  {spec.Definition{Name: "x", Score: in, Gross: 1, FixedWeight: .2}, []strategy.Target{{Asset: "A", Weight: "0.200000000000"}}},
		"both in":      {spec.Definition{Name: "x", Score: constant(1), Gross: 1, FixedWeight: .2}, []strategy.Target{{Asset: "A", Weight: "0.200000000000"}, {Asset: "B", Weight: "0.200000000000"}}},
		"capped":       {spec.Definition{Name: "x", Score: constant(1), Gross: .9, FixedWeight: .9}, []strategy.Target{{Asset: "A", Weight: "0.450000000000"}, {Asset: "B", Weight: "0.450000000000"}}},
		"scaled score": {spec.Definition{Name: "x", Score: constant(.5), Gross: 1, FixedWeight: .3}, []strategy.Target{{Asset: "A", Weight: "0.150000000000"}, {Asset: "B", Weight: "0.150000000000"}}},
	} {
		c, err := spec.Compile(tc.d)
		if err != nil {
			t.Fatal(name, err)
		}
		d, err := strategy.Decide(c, view(t, c.Spec()))
		if err != nil || !slices.Equal(d.Targets, tc.want) || d.State != nil {
			t.Fatalf("%s: %+v %v", name, d, err)
		}
	}
}

// Top selects the best-scoring assets at equal score. The rank band keeps
// an asset selected last time while it ranks within Top+RankBand.
func TestTopAndRankBand(t *testing.T) {
	decide := func(d spec.Definition, state []byte) strategy.Decision {
		t.Helper()
		c, err := spec.Compile(d)
		if err != nil {
			t.Fatal(err)
		}
		v, err := strategy.Build(context.Background(), c.Spec(), source{}, time.Date(2026, 1, 9, 22, 0, 0, 0, time.UTC), []string{"A", "B"}, strategy.Book{State: state})
		if err != nil {
			t.Fatal(err)
		}
		out, err := strategy.Decide(c, v)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// On January 9, A closes at 9 and B at 5.
	top := spec.Definition{Name: "x", Score: field("close"), Gross: .9, LongOnly: true, Top: 1}
	if d := decide(top, nil); !slices.Equal(d.Targets, []strategy.Target{{Asset: "A", Weight: "0.900000000000"}}) || d.State != nil {
		t.Fatalf("top: %+v", d)
	}
	band := top
	band.RankBand = 1
	if d := decide(band, []byte(`{"selected":["B"]}`)); !slices.Equal(d.Targets, []strategy.Target{{Asset: "B", Weight: "0.900000000000"}}) || string(d.State) != `{"selected":["B"]}` {
		t.Fatalf("band keeps B: %+v %s", d, d.State)
	}
	if d := decide(band, nil); !slices.Equal(d.Targets, []strategy.Target{{Asset: "A", Weight: "0.900000000000"}}) {
		t.Fatalf("band without history: %+v", d)
	}
	band.RankBand = 0
	band.Top = 2
	if d := decide(band, nil); len(d.Targets) != 2 {
		t.Fatalf("top two: %+v", d)
	}
	if _, err := spec.Compile(spec.Definition{Name: "x", Score: field("close"), Gross: 1, LongOnly: true, Top: 1, RankBand: 1}); err != nil {
		t.Fatal(err)
	}
	c, _ := spec.Compile(spec.Definition{Name: "x", Score: field("close"), Gross: 1, LongOnly: true, Top: 1, RankBand: 1})
	v, _ := strategy.Build(context.Background(), c.Spec(), source{}, time.Date(2026, 1, 9, 22, 0, 0, 0, time.UTC), []string{"A", "B"}, strategy.Book{State: []byte("not json")})
	if _, err := strategy.Decide(c, v); err == nil {
		t.Fatal("accepted malformed state")
	}
}

// days is a synthetic five-asset source over weekdays from 2026-01-05. Each
// asset's price moves every session, so a daily re-target would trade daily.
type days struct{ sessions []time.Time }

func newDays(n int) days {
	out := days{}
	for d := time.Date(2026, 1, 5, 21, 0, 0, 0, time.UTC); len(out.sessions) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out.sessions = append(out.sessions, d)
		}
	}
	return out
}

func (s days) AdjustedBars(_ context.Context, a string, at time.Time) (marketdata.Series, error) {
	out := marketdata.Series{AssetID: a, AsOf: at}
	k := int(a[0] - 'A')
	for i, day := range s.sessions {
		if day.After(at) {
			break
		}
		p := fmt.Sprint(100 + k + i%(3+k))
		date := day.Format(time.DateOnly)
		out.Bars = append(out.Bars, marketdata.AdjustedBar{Date: date, Open: p, High: p, Low: p, Close: p, Volume: "1000", Raw: storage.DailyBar{AssetID: a, Date: date, Open: p, Close: p, AvailableAt: day}})
	}
	return out, nil
}

// With a monthly cadence the engine re-targets only on the first decision of
// each month and holds in between; daily re-targets every session.
func TestMonthlyCadenceRetargetsOnlyOnSchedule(t *testing.T) {
	src := newDays(60) // 2026-01-05 to 2026-03-27
	assets := []string{"A", "B", "C", "D", "E"}
	run := func(cadence string) engine.Result {
		t.Helper()
		d := spec.Definition{Name: "five-fifths", Score: constant(1), Gross: 1, LongOnly: true, Cadence: cadence, FixedWeight: .2}
		c, err := spec.CompileFor(d, len(assets))
		if err != nil {
			t.Fatal(err)
		}
		r, err := engine.Run(context.Background(), engine.Config{Strategy: c, Source: src, Assets: assets, Start: src.sessions[0].Add(-time.Hour), End: src.sessions[len(src.sessions)-1].Add(time.Hour), InitialCash: "100000", Cost: engine.CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}, Account: account.Cash, Unlevered: true})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	decided := func(r engine.Result) []string {
		out := []string{}
		for _, f := range r.Fills {
			if !slices.Contains(out, f.DecidedOn) {
				out = append(out, f.DecidedOn)
			}
		}
		return out
	}
	monthly := run("monthly")
	if got := decided(monthly); !slices.Equal(got, []string{"2026-01-05", "2026-02-02", "2026-03-02"}) {
		t.Fatalf("monthly fills decided on %v", got)
	}
	// Re-targeting sells some assets and buys others on the same open. A buy
	// that only the unsettled proceeds could fund fills on the next session.
	for _, r := range monthly.Refusals {
		filled := slices.ContainsFunc(monthly.Fills, func(f engine.Fill) bool {
			return f.Asset == r.Asset && f.DecidedOn == r.DecidedOn && f.Date > r.Date
		})
		if r.Code != account.UnsettledFunds || !filled {
			t.Fatalf("refusal %+v not retried: %+v", r, monthly.Fills)
		}
	}
	if daily := decided(run("")); len(daily) < 50 {
		t.Fatalf("daily re-targets only on %d sessions", len(daily))
	}
	// Held between re-targets, the state names the month.
	for _, day := range monthly.Days {
		if !day.Decided {
			t.Fatalf("%s undecided", day.Date)
		}
	}
	var state struct{ Period string }
	c, _ := spec.CompileFor(spec.Definition{Name: "five-fifths", Score: constant(1), Gross: 1, LongOnly: true, Cadence: "monthly", FixedWeight: .2}, 5)
	v, _ := strategy.Build(context.Background(), c.Spec(), src, src.sessions[30].Add(time.Hour), assets, strategy.Book{})
	d, err := strategy.Decide(c, v)
	if err != nil || json.Unmarshal(d.State, &state) != nil || state.Period != "2026-02" || len(d.Targets) != 5 {
		t.Fatalf("%+v %s %v", d, d.State, err)
	}
	// A held asset outside the view forces a re-target within the period.
	v, _ = strategy.Build(context.Background(), c.Spec(), src, src.sessions[31].Add(time.Hour), assets[:4], strategy.Book{State: d.State, Positions: []strategy.Position{{Asset: "E", Quantity: "1"}}})
	if d, err = strategy.Decide(c, v); err != nil || d.KeepPositions || len(d.Targets) != 4 {
		t.Fatalf("forced: %+v %v", d, err)
	}
	if !strings.Contains(string(d.State), "2026-02") {
		t.Fatalf("state %s", d.State)
	}
}

func TestMonthlyClockAtEveningPublication(t *testing.T) {
	d := spec.Definition{Name: "month_clock", NewYorkCadence: true, Score: field("close"), LongOnly: true, Gross: 1, Cadence: "monthly"}
	c, err := spec.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	src := newSessionBars("2026-11-20", "2026-12-01")
	var book strategy.Book
	for i, date := range []string{"2026-11-27", "2026-11-30", "2026-12-01"} {
		v, err := strategy.Build(t.Context(), c.Spec(), src, available(date), []string{"A"}, book)
		if err != nil {
			t.Fatal(err)
		}
		result, err := strategy.Decide(c, v)
		if err != nil {
			t.Fatal(err)
		}
		if result.KeepPositions != (i == 1) {
			t.Errorf("%s keep=%t, state=%s", date, result.KeepPositions, result.State)
		}
		book.State = result.State
	}
}

func TestNewYorkCadenceHasSeparateIdentity(t *testing.T) {
	d := spec.Definition{Name: "clock", Score: field("close"), LongOnly: true, Gross: 1, Cadence: "monthly"}
	legacy, err := spec.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	d.NewYorkCadence = true
	ny, err := spec.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	oldID, _ := legacy.Spec().ID()
	newID, _ := ny.Spec().ID()
	if oldID == newID {
		t.Fatal("clock change reused an identity")
	}
	d.Cadence = "daily"
	if _, err := spec.Compile(d); err == nil {
		t.Fatal("accepted clock without scheduled cadence")
	}
}
