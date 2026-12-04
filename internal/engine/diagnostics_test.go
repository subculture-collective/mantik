package engine

import (
	"context"
	"math/big"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
)

func rat(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("bad decimal %q", s)
	}
	return r
}

// The diagnostics restate the run's own fills and closes; they never change it.
func TestDiagnosticsRestateTheRun(t *testing.T) {
	src := newSource(t, [][2]string{{"100", "101"}, {"102", "104"}, {"103", "95"}, {"105", "106"}, {"106", "108"}})
	cfg := config(src, allIn{}, CostModel{Version: "test-v1", FeeBps: "10", SlippageBps: "5"})
	cfg.Account, cfg.Unlevered = account.Cash, true
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d := r.Diagnostics
	if err := d.Validate(); err != nil {
		t.Fatal(d, err)
	}
	cost, traded, equity := new(big.Rat), new(big.Rat), new(big.Rat)
	for _, f := range r.Fills {
		shares := new(big.Rat).Abs(rat(t, f.Shares))
		price := rat(t, f.Price)
		traded.Add(traded, new(big.Rat).Mul(shares, price))
		slip := new(big.Rat).Abs(new(big.Rat).Sub(price, rat(t, f.Open)))
		cost.Add(cost, new(big.Rat).Add(rat(t, f.Fee), slip.Mul(slip, shares)))
	}
	cash := 0
	for _, day := range r.Days {
		equity.Add(equity, rat(t, day.Equity))
		if len(day.Positions) == 0 {
			cash++
		}
	}
	equity.Quo(equity, big.NewRat(int64(len(r.Days)), 1))
	if d.Sessions != 5 || d.CashDays != cash || cash != 1 || d.CostPaid != render(cost) || d.Turnover != render(traded.Quo(traded, equity)) {
		t.Fatalf("diagnostics differ from the run: %+v", d)
	}
	// The Jan 7 close falls from 104 to 95 while fully invested.
	if d.WorstDate != "2026-01-07" || rat(t, d.WorstReturn).Cmp(big.NewRat(-8, 100)) > 0 {
		t.Fatalf("worst day %+v", d)
	}
	// A full target cannot pay its own costs from settled cash, so the first
	// buy is clipped.
	if d.ClippedBuys < 1 {
		t.Fatalf("clipped buys %+v", d)
	}
	gross := rat(t, d.AverageGross)
	if gross.Cmp(big.NewRat(7, 10)) < 0 || gross.Cmp(big.NewRat(1, 1)) > 0 {
		t.Fatalf("average gross %+v", d)
	}
}
