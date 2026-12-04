package backtest

import (
	"math"
	"math/rand/v2"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// With a benchmark whose excess returns sum to zero, (ZᵀZ)⁻¹ is diagonal and
// the intercept's Newey-West variance reduces to n/(n−2) · S₀₀ / n², where
// S₀₀ = Σe² at lag 0 and Σe² + Σ e_t e_{t−1} at lag 1 (Bartlett weight 1/2,
// counted twice).
func TestNeweyWestAlphaMatchesTheClosedForm(t *testing.T) {
	x := []float64{}
	e := []float64{}
	for i := 0; i < 40; i++ {
		v := float64(i%5-2) / 100 // −0.02..0.02, mean zero over each 5
		x = append(x, v)
		e = append(e, []float64{.003, -.001, .002, -.004, .001, -.002, .001}[i%7])
	}
	// Remove e's mean and its projection on x so e is the exact OLS residual.
	var me, ex, xx float64
	for i := range e {
		me += e[i] / 40
	}
	for i := range e {
		e[i] -= me
		ex += e[i] * x[i]
		xx += x[i] * x[i]
	}
	for i := range e {
		e[i] -= ex / xx * x[i]
	}
	y := []float64{}
	for i := range x {
		y = append(y, .0005+1.2*x[i]+e[i])
	}
	n := 40.0
	var s0, s1 float64
	for i := range e {
		s0 += e[i] * e[i]
		if i > 0 {
			s1 += e[i] * e[i-1]
		}
	}
	for lag, s := range map[int]float64{0: s0, 1: s0 + s1} {
		got, err := NeweyWestAlpha(y, x, lag)
		if err != nil {
			t.Fatal(err)
		}
		se := math.Sqrt(n / (n - 2) * s / (n * n))
		if math.Abs(got.Alpha-.0005) > 1e-12 || math.Abs(got.Beta-1.2) > 1e-9 || math.Abs(got.SE-se) > 1e-12 || math.Abs(got.T-.0005/se) > 1e-6 {
			t.Fatal(lag, got, se)
		}
	}
	if _, err := NeweyWestAlpha(y, make([]float64, 40), 1); err == nil {
		t.Fatal("a constant benchmark was regressed")
	}
	if _, err := NeweyWestAlpha(y, x, 20); err == nil {
		t.Fatal("a lag of half the sessions was accepted")
	}
}

// nullFalsePassRates simulates strategies with zero true alpha: beta 0.8 on a
// benchmark whose volatility doubles for 50 sessions of every 250, plus
// AR(1) residuals with coefficient phi. It returns the share whose one-sided
// Newey-West t passes at K = 1 and K = 8.
func nullFalsePassRates(strategies, sessions, lag int, phi float64, seed uint64) map[int]float64 {
	r := rand.New(rand.NewPCG(seed, 158))
	passes := map[int]int{1: 0, 8: 0}
	y, x := make([]float64, sessions), make([]float64, sessions)
	for s := 0; s < strategies; s++ {
		prev := 0.0
		for i := range x {
			vol := .01
			if i%250 < 50 {
				vol = .02
			}
			x[i] = .0003 + vol*r.NormFloat64()
			prev = phi*prev + .004*r.NormFloat64()
			y[i] = .8*x[i] + prev
		}
		est, err := NeweyWestAlpha(y, x, lag)
		if err != nil {
			panic(err)
		}
		for k := range passes {
			if est.T >= CriticalT(k) {
				passes[k]++
			}
		}
	}
	out := map[int]float64{}
	for k, n := range passes {
		out[k] = float64(n) / float64(strategies)
	}
	return out
}

// Synthetic null (#158): about ten years of sessions, volatility regimes and
// mildly autocorrelated residuals, lag 5. The false-pass rate must be near
// the declared level at 5% (K = 1) and at the programme's 0.625% (K = 8):
// within three binomial standard errors plus 20% of the level, which allows
// the estimator's known small-sample excess.
func TestPooledAlphaFalsePassRateIsNearTheDeclaredLevel(t *testing.T) {
	const strategies = 20000
	for k, rate := range nullFalsePassRates(strategies, 2520, 5, .05, 1) {
		level := GateLevel / float64(k)
		t.Logf("K=%d level %.5f false-pass rate %.5f", k, level, rate)
		if math.Abs(rate-level) > 3*math.Sqrt(level*(1-level)/strategies)+.2*level {
			t.Fatalf("K=%d false-pass rate %.5f is not near %.5f", k, rate, level)
		}
	}
}

// With strongly autocorrelated residuals (coefficient 0.2) and a short lag
// the Bartlett kernel underestimates the variance and the test over-rejects:
// 5.5–6% at K = 1 and 0.7–1.0% at K = 8 over 1,000 sessions, depending on
// the draw. The declared lag
// must cover the residuals' dependence; this pins how far the rate drifts.
func TestPooledAlphaFalsePassRateWithPersistentResiduals(t *testing.T) {
	for k, rate := range nullFalsePassRates(20000, 1000, 5, .2, 2) {
		level := GateLevel / float64(k)
		t.Logf("K=%d level %.5f false-pass rate %.5f", k, level, rate)
		if rate < level || rate > 2*level {
			t.Fatalf("K=%d false-pass rate %.5f outside [%.5f, %.5f]", k, rate, level, 2*level)
		}
	}
}

// The declared power reproduces hypothesis 3's table: about 18.9 years at
// K = 8 passes an appraisal ratio of 0.3 about 12% and 1.0 about 97% of the
// time; 10 years (2,520 sessions), 6% and 75%.
func TestDeclaredPowerAtAppraisalRatiosPointThreeAndOne(t *testing.T) {
	for sessions, want := range map[int][2]string{4763: {"0.1163", "0.9678"}, 2520: {"0.0607", "0.7468"}} {
		p := DeclaredPower(sessions, 8)
		if p.Sessions != sessions || p.Level != "0.00625" || p.CriticalT != "2.4977" || p.Appraisal0_3 != want[0] || p.Appraisal1_0 != want[1] {
			t.Fatalf("%d: %+v", sessions, p)
		}
	}
	if p := DeclaredPower(2520, 1); p.CriticalT != "1.6449" || p.Level != "0.05" {
		t.Fatalf("%+v", p)
	}
}

// A composite holds fixed weights that drift within a month and reset at the
// close before each month's first session.
func TestCompositeReturnsRebalanceMonthly(t *testing.T) {
	calendar := []string{"2026-01-29", "2026-01-30", "2026-02-02", "2026-02-03"}
	bars := func(closes ...string) []marketdata.AdjustedBar {
		out := []marketdata.AdjustedBar{}
		for i, c := range closes {
			out = append(out, marketdata.AdjustedBar{Date: calendar[i], Close: c})
		}
		return out
	}
	series := map[string][]marketdata.AdjustedBar{"a": bars("100", "200", "200", "100"), "b": bars("100", "100", "100", "100")}
	for rebalance, want := range map[string][]string{
		// Jan 30: a doubles, so half the book gains 100%. Feb 2: weights reset
		// to 1/2 each before the session. Feb 3: a halves, costing a quarter.
		"monthly": {"0", "0.500000000000", "0.000000000000", "-0.250000000000"},
		// Without resets a is 2/3 of the book on Feb 3, so halving costs 1/3.
		"none": {"0", "0.500000000000", "0.000000000000", "-0.333333333333"},
	} {
		b := strategygate.BenchmarkDeclaration{Name: "equal-weight", Components: []strategygate.Component{{Asset: "a", Weight: "0.5"}, {Asset: "b", Weight: "0.5"}}, Rebalance: rebalance}
		got, err := CompositeReturns(series, calendar, b)
		if err != nil {
			t.Fatal(err)
		}
		for i := range want {
			if got[i].Date != calendar[i] || got[i].Return != want[i] {
				t.Fatal(rebalance, got)
			}
		}
	}
	for name, b := range map[string]strategygate.BenchmarkDeclaration{
		"weights":   {Name: "x", Components: []strategygate.Component{{Asset: "a", Weight: "0.5"}, {Asset: "b", Weight: "0.4"}}, Rebalance: "monthly"},
		"duplicate": {Name: "x", Components: []strategygate.Component{{Asset: "a", Weight: "0.5"}, {Asset: "a", Weight: "0.5"}}, Rebalance: "monthly"},
		"rule":      {Name: "x", Components: []strategygate.Component{{Asset: "a", Weight: "1"}}, Rebalance: "daily"},
		"missing":   {Name: "x", Components: []strategygate.Component{{Asset: "c", Weight: "1"}}, Rebalance: "none"},
	} {
		if _, err := CompositeReturns(series, calendar, b); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}

func TestPooledVerdictRules(t *testing.T) {
	est := func(alpha, tstat float64) *AlphaEstimate { return &AlphaEstimate{Alpha: alpha, T: tstat} }
	names := []string{"base", "n1", "n2"}
	good := func() map[string]map[string]*AlphaEstimate {
		return map[string]map[string]*AlphaEstimate{
			"base": {"pooled": est(.001, 2.6), "stress": est(.0002, 0.4)},
			"n1":   {"pooled": est(.0001, 0.2)},
			"n2":   {"pooled": est(.0005, 1.1)},
		}
	}
	if a, s, n := PooledVerdict(good(), "base", names, 8); !a || !s || !n {
		t.Fatal(a, s, n)
	}
	for name, mutate := range map[string]func(map[string]map[string]*AlphaEstimate){
		"alpha":      func(r map[string]map[string]*AlphaEstimate) { r["base"]["pooled"] = est(.001, 2.4) },
		"stress":     func(r map[string]map[string]*AlphaEstimate) { r["base"]["stress"] = est(-.00001, -.1) },
		"neighbours": func(r map[string]map[string]*AlphaEstimate) { r["n2"]["pooled"] = est(-.0001, -.2) },
		"missing":    func(r map[string]map[string]*AlphaEstimate) { delete(r["n1"], "pooled") },
	} {
		r := good()
		mutate(r)
		a, s, n := PooledVerdict(r, "base", names, 8)
		if map[string]bool{"alpha": a, "stress": s, "neighbours": n, "missing": n}[name] {
			t.Fatal(name, "passed")
		}
	}
	// At K = 1 the same t of 2.4 passes.
	r := good()
	r["base"]["pooled"] = est(.001, 2.4)
	if a, _, _ := PooledVerdict(r, "base", names, 1); !a {
		t.Fatal("K changes the level")
	}
}
