package backtest

import (
	"context"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
)

// TestGateShortingEconomicsBindsAndRefusesCash covers Epic L #262 gate
// plumbing: shorting economics validate at preparation, bind into the
// declaration and evidence, and cash books refuse them entirely.
func TestGateShortingEconomicsBindsAndRefusesCash(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	asset := g.Assets[0]

	// Cash book with shorting economics: refused at preparation.
	g.BorrowRates = map[string]string{asset: "0.05"}
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("cash gate with borrow terms accepted")
	}
	g.BorrowRates = nil
	g.MaxGrossLeverage = "1.5"
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("cash gate with leverage ceiling accepted")
	}
	g.MaxGrossLeverage = ""

	// Margin book with full terms: binds into declaration + evidence.
	g.Account = "margin"
	for i := range g.Candidates {
		g.Candidates[i].Minimum.Account = account.Margin
	}
	g.BorrowRates = map[string]string{asset: "0.05"}
	g.FinancingRate = "0.04"
	g.MaxGrossLeverage = "1.5"
	g.Unlevered = false
	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Evidence.Shorting {
		t.Fatal("evidence does not name shorting")
	}
	if p.Declaration.BorrowRates[asset] != "0.05" || p.Declaration.FinancingRate != "0.04" || p.Declaration.MaxGrossLeverage != "1.5" {
		t.Fatalf("declaration terms = %+v", p.Declaration.BorrowRates)
	}

	// Unknown asset / bad rate refused.
	g.BorrowRates = map[string]string{"no-such-asset": "0.05"}
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("borrow terms for undeclared asset accepted")
	}
	g.BorrowRates = map[string]string{asset: "-1"}
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("negative borrow rate accepted")
	}
}

// A margin gate whose candidates can short must declare a borrow rate for
// every asset and a financing rate; without them the engine shorts for free.
func TestGateRefusesFreeShorts(t *testing.T) {
	trend := library.Default(library.Trend)
	for name, c := range map[string]struct {
		change func(*WalkForwardGate)
		ok     bool
	}{
		"no terms":           {func(*WalkForwardGate) {}, false},
		"empty borrow rates": {func(g *WalkForwardGate) { g.BorrowRates, g.FinancingRate = map[string]string{}, "0.04" }, false},
		"no financing rate":  {func(g *WalkForwardGate) { g.BorrowRates = map[string]string{pooledA: "0.05", pooledB: "0.05"} }, false},
		"one asset":          {func(g *WalkForwardGate) { g.BorrowRates, g.FinancingRate = map[string]string{pooledB: "0.05"}, "0.04" }, false},
		"leverage only":      {func(g *WalkForwardGate) { g.MaxGrossLeverage = "1.5" }, false},
		"library trend": {func(g *WalkForwardGate) {
			g.Candidates[0].Expression.LongOnly = true
			g.Candidates[1].Expression, g.Candidates[1].Library = nil, &trend
		}, false},
		"full terms": {func(g *WalkForwardGate) {
			g.BorrowRates, g.FinancingRate = map[string]string{pooledA: "0.05", pooledB: "0.05"}, "0.04"
		}, true},
		"long only": {func(g *WalkForwardGate) { g.Candidates[0].Expression.LongOnly = true }, true},
		"unlevered": {func(g *WalkForwardGate) { g.Unlevered = true }, true},
	} {
		t.Run(name, func(t *testing.T) {
			g, retained, pages, rates := pooledFixture(t, 300, .003)
			g.Assets = []string{pooledA, pooledB}
			g.Account, g.Balance, g.Unlevered = "margin", "100000", false
			for i := range g.Candidates {
				g.Candidates[i].Minimum.Account = account.Margin
			}
			g.Candidates[0].Expression.LongOnly = false
			c.change(&g)
			_, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, nil, nil)
			if c.ok && err != nil {
				t.Fatal(err)
			}
			if !c.ok && (err == nil || !strings.Contains(err.Error(), "can short")) {
				t.Fatal("free shorts accepted", err)
			}
		})
	}
}
