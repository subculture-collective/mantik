package backtest

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// GateLevel is the programme's family-wise level. A backtest-gate-v3 test runs
// at GateLevel/K.
const GateLevel = 0.05

// SessionsPerYear annualises per-session alpha and the power calculation.
const SessionsPerYear = 252

// AlphaEstimate is an OLS regression y = alpha + beta·x + e with a Newey-West
// standard error for alpha.
type AlphaEstimate struct {
	N                  int
	Alpha, Beta, T, SE float64
}

// NeweyWestAlpha regresses y on x with an intercept and returns the
// intercept's t statistic under the Newey-West (Bartlett kernel) covariance
// with the given lag:
//
//	S = Σ_t e_t² z_t z_tᵀ + Σ_{l=1..L} (1 − l/(L+1)) Σ_{t>l} e_t e_{t−l} (z_t z_{t−l}ᵀ + z_{t−l} z_tᵀ)
//	V = n/(n−2) · (ZᵀZ)⁻¹ S (ZᵀZ)⁻¹,  t = alpha / √V₀₀
//
// where z_t = (1, x_t). The n/(n−2) factor is the usual small-sample
// correction for two estimated coefficients.
func NeweyWestAlpha(y, x []float64, lag int) (AlphaEstimate, error) {
	n := len(y)
	if n != len(x) || n < 8 || lag < 0 || lag >= n/2 {
		return AlphaEstimate{}, errors.New("alpha regression needs aligned returns and a lag below half the sessions")
	}
	var mx, my float64
	for i := range y {
		if !finite(y[i]) || !finite(x[i]) {
			return AlphaEstimate{}, errors.New("non-finite return")
		}
		mx += x[i]
		my += y[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var sxx, sxy float64
	for i := range y {
		sxx += (x[i] - mx) * (x[i] - mx)
		sxy += (x[i] - mx) * (y[i] - my)
	}
	if sxx <= 0 {
		return AlphaEstimate{}, errors.New("benchmark excess returns have no variance")
	}
	beta := sxy / sxx
	alpha := my - beta*mx
	e := make([]float64, n)
	for i := range y {
		e[i] = y[i] - alpha - beta*x[i]
	}
	// S as a symmetric 2×2 matrix: s00, s01, s11.
	var s00, s01, s11 float64
	for l := 0; l <= lag; l++ {
		w := 1.0
		if l > 0 {
			w = 2 * (1 - float64(l)/float64(lag+1))
		}
		var a00, a01, a11 float64
		for t := l; t < n; t++ {
			u := e[t] * e[t-l]
			a00 += u
			// For l > 0 the cross term is (x_t + x_{t−l})/2 after symmetrising.
			a01 += u * (x[t] + x[t-l]) / 2
			a11 += u * x[t] * x[t-l]
		}
		s00 += w * a00
		s01 += w * a01
		s11 += w * a11
	}
	// (ZᵀZ)⁻¹ for z = (1, x).
	fn := float64(n)
	var sx, sxx2 float64
	for _, v := range x {
		sx += v
		sxx2 += v * v
	}
	det := fn*sxx2 - sx*sx
	if det <= 0 {
		return AlphaEstimate{}, errors.New("singular regression")
	}
	i00, i01 := sxx2/det, -sx/det
	// V₀₀ = row 0 of (ZᵀZ)⁻¹ · S · column 0 of (ZᵀZ)⁻¹.
	v00 := i00*(s00*i00+s01*i01) + i01*(s01*i00+s11*i01)
	v00 *= fn / (fn - 2)
	if !(v00 > 0) || !finite(v00) {
		return AlphaEstimate{}, errors.New("alpha variance unavailable")
	}
	se := math.Sqrt(v00)
	return AlphaEstimate{N: n, Alpha: alpha, Beta: beta, T: alpha / se, SE: se}, nil
}

// CriticalT is the one-sided normal critical value at GateLevel/k.
func CriticalT(k int) float64 { return invNormal(1 - GateLevel/float64(k)) }

// GatePower is the normal-approximation chance that the one-sided test at
// GateLevel/k passes a strategy whose true appraisal ratio (annual alpha over
// annual residual volatility) is ar, over the given number of sessions:
//
//	Φ(ar·√(sessions/252) − z(1 − 0.05/k))
func GatePower(ar float64, sessions, k int) float64 {
	return normalCDF(ar*math.Sqrt(float64(sessions)/SessionsPerYear) - CriticalT(k))
}

// DeclaredPower is the power record a backtest-gate-v3 declaration must carry.
func DeclaredPower(sessions, k int) strategygate.Power {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }
	return strategygate.Power{Sessions: sessions, Level: strconv.FormatFloat(GateLevel/float64(k), 'f', -1, 64), CriticalT: f(CriticalT(k)), Appraisal0_3: f(GatePower(.3, sessions, k)), Appraisal1_0: f(GatePower(1, sessions, k))}
}

// CompositeReturns is the declared benchmark's daily total return on each
// calendar session, from adjusted closes: zero on the first session, then the
// weighted return of the components. Weights start at the declared weights,
// drift with returns, and under "monthly" reset to the declared weights at
// the close before the first session of each calendar month. Every component
// needs a bar on every session.
func CompositeReturns(series map[string][]marketdata.AdjustedBar, calendar []string, b strategygate.BenchmarkDeclaration) ([]strategygate.ReferenceReturn, error) {
	if err := validBenchmark(b); err != nil {
		return nil, err
	}
	closes := make([][]float64, len(b.Components))
	weights := make([]float64, len(b.Components))
	for c, comp := range b.Components {
		w, _ := decimal(comp.Weight)
		weights[c], _ = w.Float64()
		byDate := map[string]string{}
		for _, bar := range series[comp.Asset] {
			byDate[bar.Date] = bar.Close
		}
		for _, d := range calendar {
			v, err := strconv.ParseFloat(byDate[d], 64)
			if err != nil || !(v > 0) || !finite(v) {
				return nil, fmt.Errorf("benchmark component %s has no close on %s", comp.Asset, d)
			}
			closes[c] = append(closes[c], v)
		}
	}
	out := make([]strategygate.ReferenceReturn, 0, len(calendar))
	held := append([]float64(nil), weights...)
	for i, d := range calendar {
		if i == 0 {
			out = append(out, strategygate.ReferenceReturn{Date: d, Return: "0"})
			continue
		}
		if b.Rebalance == "monthly" && d[:7] != calendar[i-1][:7] {
			copy(held, weights)
		}
		total, ret := 0.0, 0.0
		for c := range held {
			r := closes[c][i]/closes[c][i-1] - 1
			ret += held[c] * r
			held[c] *= 1 + r
			total += held[c]
		}
		for c := range held {
			held[c] /= total
		}
		out = append(out, strategygate.ReferenceReturn{Date: d, Return: strconv.FormatFloat(ret, 'f', 12, 64)})
	}
	return out, nil
}

// validBenchmark requires 1 to 32 distinct assets with positive decimal
// weights summing to exactly 1, a name and a known rebalance rule.
func validBenchmark(b strategygate.BenchmarkDeclaration) error {
	if !strategygateName(b.Name) || len(b.Components) == 0 || len(b.Components) > 32 || b.Rebalance != "monthly" && b.Rebalance != "none" {
		return errors.New("benchmark needs a name, 1 to 32 components and a monthly or none rebalance")
	}
	sum := new(big.Rat)
	seen := map[string]bool{}
	for _, c := range b.Components {
		w, ok := decimal(c.Weight)
		if c.Asset == "" || seen[c.Asset] || !ok || w.Sign() <= 0 {
			return errors.New("benchmark components need distinct assets and positive weights")
		}
		seen[c.Asset] = true
		sum.Add(sum, w)
	}
	if sum.Cmp(big.NewRat(1, 1)) != 0 {
		return errors.New("benchmark weights must sum to exactly 1")
	}
	return nil
}

func strategygateName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}
