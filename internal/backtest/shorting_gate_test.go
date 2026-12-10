package backtest

import (
	"context"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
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
