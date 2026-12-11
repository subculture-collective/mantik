package backtest

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

const (
	pooledA = "0f6c1d6e-0000-4000-8000-00000000000a"
	pooledB = "0f6c1d6e-0000-4000-8000-00000000000b"
)

// pooledFixture retains synthetic bars for two assets, complete action pages,
// and a 3.6% DTB3 rate. The candidates hold B at gross 1, 0.9 and 0.8; the
// benchmark is an equal-weight, monthly-rebalanced mix of A and B. B drifts
// up by drift a session; both have 1% daily noise.
func pooledFixture(t *testing.T, sessions int, drift float64) (WalkForwardGate, map[string][]storage.DailyBar, []alpacarecord.CorporateActionSnapshot, []storage.CashRate) {
	t.Helper()
	receipt := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	r := rand.New(rand.NewPCG(158, 1))
	calendar := []string{}
	retained := map[string][]storage.DailyBar{}
	price := map[string]float64{pooledA: 100, pooledB: 100}
	symbol := map[string]string{pooledA: "AAA", pooledB: "BBB"}
	for day := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC); len(calendar) < sessions; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		date := day.Format(time.DateOnly)
		calendar = append(calendar, date)
		for _, asset := range []string{pooledA, pooledB} {
			if len(calendar) > 1 {
				mu := 0.0
				if asset == pooledB {
					mu = drift
				}
				price[asset] *= 1 + mu + .01*r.NormFloat64()
			}
			p := fmt.Sprintf("%.4f", price[asset])
			retained[asset] = append(retained[asset], storage.DailyBar{AssetID: asset, Symbol: symbol[asset], Date: date, Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
		}
	}
	pages := []alpacarecord.CorporateActionSnapshot{}
	empty := ""
	for _, sym := range []string{"AAA", "BBB"} {
		for i, d := range calendar {
			if i > 0 && calendar[i-1][:7] == d[:7] {
				continue
			}
			start, _ := time.Parse(time.DateOnly, d[:7]+"-01")
			pages = append(pages, alpacarecord.CorporateActionSnapshot{CaptureID: "synthetic-" + sym + "-" + d[:7], Revision: 1, EvidenceClass: "synthetic_unqualified", Contract: alpacarecord.CorporateActionContract, Symbols: []string{sym}, Start: start.Format(time.DateOnly), End: start.AddDate(0, 1, -1).Format(time.DateOnly), AvailableAt: receipt, Records: []alpacarecord.CorporateActionRecord{}, NextPageToken: &empty, PageState: "terminal_page_only"})
		}
	}
	rates := []storage.CashRate{}
	first, _ := time.Parse(time.DateOnly, calendar[0])
	for day := first.AddDate(0, 0, -40); day.Format(time.DateOnly) <= calendar[len(calendar)-1]; day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			rates = append(rates, storage.CashRate{Series: "DTB3", Date: day.Format(time.DateOnly), Percent: "3.6", Revision: 1, ReceivedAt: receipt})
		}
	}
	g := WalkForwardGate{ID: "pooled", Family: "pooled", ExperimentID: "pooled-exp", BaseCandidate: "base", Account: "cash", Balance: "2000", Benchmark: "declared", Unlevered: true, Assets: []string{pooledB}, AsOf: receipt.Add(time.Hour), PublicationRule: marketdata.AlpacaSIPDaily2015NY, CashSeries: "DTB3", Calendar: calendar, DailyReturnBound: "0.25", BaseCost: engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "2", SlippageBps: "10"}, Policy: strategygate.PolicyV3,
		Pooled: &PooledInput{Warmup: 20, Lag: 5, K: 8, Benchmark: strategygate.BenchmarkDeclaration{Name: "equal-weight-a-b", Components: []strategygate.Component{{Asset: pooledA, Weight: "0.5"}, {Asset: pooledB, Weight: "0.5"}}, Rebalance: "monthly"}}}
	for i, gross := range []float64{1, .9, .8} {
		def := strategyspec.Definition{Name: "hold-b", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: gross, LongOnly: true}
		plan := TradeabilityPlan{Account: account.Cash, Requirements: []TradeRequirement{{Asset: pooledB, Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)}
		g.Candidates = append(g.Candidates, WalkForwardCandidate{Name: []string{"base", "n1", "n2"}[i], Expression: &def, Minimum: plan})
	}
	return g, retained, pages, rates
}

func runPooledGate(t *testing.T, g WalkForwardGate, retained map[string][]storage.DailyBar, pages []alpacarecord.CorporateActionSnapshot, rates []storage.CashRate) (*storage.Memory, PreparedGate, strategygate.Decision) {
	t.Helper()
	ctx := context.Background()
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := storage.NewMemory()
	if _, err = DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	x, err := RunGateTrials(ctx, s, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified")
	if err != nil || len(x.Runs) != 6 || x.Version != PooledVersion {
		t.Fatal(len(x.Runs), err)
	}
	r, err := EvaluateGate(ctx, s, g.ID)
	if err != nil || r.Decision == nil {
		t.Fatal(r, err)
	}
	return s, p, *r.Decision
}

// backtest-gate-v3 end to end on synthetic bars (#158): the declaration
// freezes the composite benchmark, power, lag and K before any run; each
// candidate runs once at base and once at stress cost over every post-warm-up
// session; the one alpha test decides; years are reported, not checked.
func TestPooledGateScoresOneRecordAgainstTheDeclaredBenchmark(t *testing.T) {
	for name, tc := range map[string]struct {
		drift  float64
		status string
	}{"alpha": {.003, "passed"}, "no alpha": {0, "failed"}} {
		t.Run(name, func(t *testing.T) {
			g, retained, pages, rates := pooledFixture(t, 420, tc.drift)
			_, p, d := runPooledGate(t, g, retained, pages, rates)
			decl := p.Declaration
			if decl.Policy != strategygate.PolicyV3 || decl.Benchmark != "declared" || decl.Pooled == nil || decl.Pooled.Power != DeclaredPower(400, 8) || decl.SPY.Name != "equal-weight-a-b" || decl.Cash.Name != "dated-DTB3-cash" || decl.Train != 0 || decl.Test != 0 {
				t.Fatalf("declaration %+v", decl.Pooled)
			}
			if m := decl.Measurement; len(m.Components) != 2 || !m.Components[0].Passed || !m.Components[1].Passed || m.Components[0].Asset != pooledA {
				t.Fatalf("self-checks %+v", m.Components)
			}
			if d.Status != tc.status || d.Policy != strategygate.PolicyV3 {
				t.Fatal(d.Status, d.Checks)
			}
			codes := map[string]strategygate.Check{}
			for _, c := range d.Checks {
				codes[c.Code] = c
			}
			want := []string{"evidence_class", "source_coverage", "source_actions", "benchmark_self_check", "minimum_plan_clock/base", "point_in_time", "pooled_alpha", "cost_stress", "neighbour_sensitivity", "minimum"}
			for _, c := range []string{"base", "n1", "n2"} {
				for _, role := range []string{"pooled", "stress"} {
					for _, suffix := range []string{"completed", "declaration", "engine_settings", "minimum_plan", "dates", "daily_return_bound"} {
						want = append(want, c+"/"+role+"/"+suffix)
					}
				}
				want = append(want, c+"/stress/harsher_cost")
			}
			for _, code := range want {
				c, ok := codes[code]
				if !ok {
					t.Fatal("missing check", code)
				}
				if code != "pooled_alpha" && code != "cost_stress" && code != "neighbour_sensitivity" && !c.Passed {
					t.Fatal("integrity check failed", c)
				}
			}
			for code := range codes {
				if strings.Contains(code, "fold_") || strings.HasSuffix(code, "/DSR") || strings.HasSuffix(code, "/PBO") {
					t.Fatal("per-fold check under v3", code)
				}
			}
			if tc.status == "passed" && !(codes["pooled_alpha"].Passed && codes["cost_stress"].Passed && codes["neighbour_sensitivity"].Passed) {
				t.Fatal(codes["pooled_alpha"], codes["cost_stress"])
			}
			if tc.status == "failed" && codes["pooled_alpha"].Passed {
				t.Fatal("zero-drift strategy passed the alpha test")
			}
			pooled, years := 0, []string{}
			for _, x := range d.Diagnostics {
				if x.Alpha == nil {
					t.Fatal("v3 diagnostic without alpha", x)
				}
				if x.Alpha.Period == "" {
					pooled++
					if x.Alpha.Sessions != 400 || x.Alpha.T == nil {
						t.Fatalf("pooled diagnostic %+v", x.Alpha)
					}
				} else {
					years = append(years, x.Alpha.Period)
				}
			}
			if pooled != 6 || !slices.Equal(years, []string{"2023", "2024", "2025"}) {
				t.Fatal(pooled, years)
			}
		})
	}
}

// v3 refuses what it cannot score: a fold design, a power record that does
// not match the scored sessions and K, too few sessions, a probe or runtime
// model, and inputs that mix a benchmark asset with a declared benchmark.
func TestPooledGateRefusals(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*strategygate.Declaration){
		"folds":   func(d *strategygate.Declaration) { d.Train, d.Test, d.Purge, d.Embargo = 20, 20, 2, 2 },
		"power":   func(d *strategygate.Declaration) { d.Pooled.Power.Appraisal1_0 = "0.9999" },
		"K":       func(d *strategygate.Declaration) { d.Pooled.K = 0 },
		"lag":     func(d *strategygate.Declaration) { d.Pooled.Lag = -1 },
		"short":   func(d *strategygate.Declaration) { d.Pooled.Warmup = 100; d.Pooled.Power = DeclaredPower(200, 8) },
		"cash":    func(d *strategygate.Declaration) { d.Cash.Name = "zero-rate-cash-scenario" },
		"checks":  func(d *strategygate.Declaration) { d.Measurement.Components = d.Measurement.Components[:1] },
		"policy":  func(d *strategygate.Declaration) { d.Policy = strategygate.PolicyV2 },
		"spybool": func(d *strategygate.Declaration) { d.Benchmark = "spy" },
		"probe": func(d *strategygate.Declaration) {
			var spec map[string]any
			_ = json.Unmarshal(d.Spec, &spec)
			spec["probe"] = true
			d.Spec, _ = json.Marshal(spec)
		},
	} {
		d := p.Declaration
		pooled := *d.Pooled
		d.Pooled = &pooled
		m := *d.Measurement
		d.Measurement = &m
		mutate(&d)
		if _, err := DeclareGate(ctx, storage.NewMemory(), d); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	for name, mutate := range map[string]func(*WalkForwardGate){
		"benchmark asset": func(g *WalkForwardGate) { g.BenchmarkAsset = pooledA },
		"no pooled":       func(g *WalkForwardGate) { g.Pooled = nil },
		"v2 with pooled":  func(g *WalkForwardGate) { g.Policy = strategygate.PolicyV2; g.BenchmarkAsset = pooledA },
		"weights":         func(g *WalkForwardGate) { g.Pooled.Benchmark.Components[1].Weight = "0.4" },
	} {
		g2 := g
		pooled := *g.Pooled
		pooled.Benchmark.Components = slices.Clone(pooled.Benchmark.Components)
		g2.Pooled = &pooled
		mutate(&g2)
		if _, err := PrepareWalkForwardGate(ctx, g2, retained, pages, rates, nil, nil); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}

// Missing attempts fail closed under v3, like v1 and v2.
func TestPooledGateWithoutRunsFails(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := storage.NewMemory()
	if _, err = DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	r, err := EvaluateGate(ctx, s, g.ID)
	if err != nil || r.Decision == nil || r.Decision.Status != "failed" {
		t.Fatal(r, err)
	}
	for _, c := range r.Decision.Checks {
		if (c.Code == "pooled_alpha" || c.Code == "cost_stress" || c.Code == "neighbour_sensitivity") && c.Passed {
			t.Fatal("check passed without runs", c)
		}
	}
}

// #166: the v3 minimum check compares against the incubation budget (5% of
// balance), not the whole balance; fractional minimum plans fit it.
func TestPooledGateMinimumUsesIncubationBudget(t *testing.T) {
	minimumCheck := func(t *testing.T, dec strategygate.Decision) bool {
		t.Helper()
		for _, c := range dec.Checks {
			if c.Code == "minimum" {
				return c.Passed
			}
		}
		t.Fatalf("no minimum check in %+v", dec.Checks)
		return false
	}

	// Whole-share plan needing $300 against a $100 incubation budget fails
	// even though the $2,000 whole balance could fund it. Both figures are
	// known beforehand, so preparation refuses it before the slot is spent.
	ctx := context.Background()
	g, retained, pages, rates := pooledFixture(t, 290, 0.002)
	g.Candidates[0].Minimum.Requirements[0].Price = "300"
	if _, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil); err == nil || !strings.Contains(err.Error(), "incubation budget") {
		t.Fatal("unfundable minimum prepared", err)
	}

	// A declaration retained before that refusal keeps its failed check.
	g, retained, pages, rates = pooledFixture(t, 290, 0.002)
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Candidates[0].Minimum.Requirements[0].Price = "300"
	if p.Declaration.Candidates[0].Minimum, err = json.Marshal(p.Candidates[0].Minimum); err != nil {
		t.Fatal(err)
	}
	s := storage.NewMemory()
	if _, err = DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	if _, err = RunGateTrials(ctx, s, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified"); err != nil {
		t.Fatal(err)
	}
	r, err := EvaluateGate(ctx, s, g.ID)
	if err != nil || r.Decision == nil {
		t.Fatal(r, err)
	}
	if minimumCheck(t, *r.Decision) {
		t.Fatal("whole-share $300 minimum passed against $100 incubation budget")
	}

	// Fractional plan (0.01 share at $100) needs ~$1 and fits the budget.
	g, retained, pages, rates = pooledFixture(t, 290, 0.002)
	g.Candidates[0].Minimum.Requirements[0].Quantity = "0.01"
	_, _, dec := runPooledGate(t, g, retained, pages, rates)
	if !minimumCheck(t, dec) {
		t.Fatal("fractional minimum plan failed the incubation budget check")
	}
}
