// Package probe is an operational lifecycle probe. It always targets equal
// long weights in its configured stocks so that the paper order, protection
// and reconciliation path can be exercised without depending on a market view.
// Its gate makes no performance claim and it can never qualify.
package probe

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

const (
	// Name and Version identify the probe; bump Version if its behaviour changes.
	Name    = "lifecycle_probe"
	Version = "probe-v1"
	// MaxAssets bounds one probe sleeve.
	MaxAssets = 8
)

// validSymbol accepts an uppercase stock symbol such as AAPL or BRK.B.
func validSymbol(a string) bool {
	if len(a) == 0 || len(a) > 16 || a[0] < 'A' || a[0] > 'Z' {
		return false
	}
	for _, r := range a {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-", r) {
			return false
		}
	}
	return true
}

// Config lists the stock symbols the probe holds, in any order.
type Config struct {
	Assets []string `json:"assets"`
}

// Strategy holds equal long weights in every configured asset.
type Strategy struct {
	assets []string
}

// New validates the configuration. Assets are sorted, so order does not
// change the strategy identity.
func New(c Config) (*Strategy, error) {
	assets := slices.Clone(c.Assets)
	slices.Sort(assets)
	if len(assets) == 0 || len(assets) > MaxAssets || len(slices.Compact(slices.Clone(assets))) != len(assets) {
		return nil, errors.New("probe requires 1 to 8 distinct assets")
	}
	for _, a := range assets {
		if !validSymbol(a) {
			return nil, fmt.Errorf("invalid probe asset %q", a)
		}
	}
	return &Strategy{assets: assets}, nil
}

// Spec is the probe's canonical identity.
func (s *Strategy) Spec() strategy.Spec {
	return strategy.Spec{Name: Name, Version: Version, Params: map[string]string{"assets": strings.Join(s.assets, ",")}, Data: []string{strategy.KindDailyBars}, Warmup: 1, Probe: true}
}

// Assets returns the sorted configured assets.
func (s *Strategy) Assets() []string { return slices.Clone(s.assets) }

// Decide targets 1/n of the sleeve in each asset, truncated to 12 decimals so
// the weights never sum above 1. Each asset needs a completed bar in the view,
// which shows the symbol exists in the retained source.
func (s *Strategy) Decide(v strategy.View) (strategy.Decision, error) {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)
	units := new(big.Int).Quo(scale, big.NewInt(int64(len(s.assets))))
	weight := strings.TrimRight(strings.TrimRight(new(big.Rat).SetFrac(units, scale).FloatString(12), "0"), ".")
	d := strategy.Decision{}
	for _, a := range s.assets {
		if len(v.Bars(a)) == 0 {
			return strategy.Decision{}, fmt.Errorf("probe asset %s has no completed bar", a)
		}
		d.Targets = append(d.Targets, strategy.Target{Asset: a, Weight: weight})
	}
	return d, nil
}
