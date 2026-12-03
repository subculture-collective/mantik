package engine

import (
	"context"
	"math/big"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// A run's diagnostics name its worst day and summarise its trading: one cash
// session, then a whole-book position that halves on the third session.
func TestDiagnosticsSummariseTheRun(t *testing.T) {
	src := newSource(t, [][2]string{{"100", "100"}, {"100", "100"}, {"100", "50"}, {"50", "50"}, {"50", "50"}})
	p := planned{"2026-01-05": {{Asset: asset, Weight: "1"}}}
	for d := 6; d <= 9; d++ {
		p[closeAt(d).Format(time.DateOnly)] = []strategy.Target{{Asset: asset, Weight: "1"}}
	}
	cfg := config(src, p, free)
	cfg.Unlevered = true
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Ten shares bought at 100: traded 1000 against an average equity of
	// (1000+1000+500+500+500)/5 = 700. Gross is 0 on the first day, then 1.
	want := strategytrial.Diagnostics{WorstDate: "2026-01-07", WorstReturn: "-0.5", Turnover: "1.428571428571", AverageGross: "0.8", CashDays: 1, CostPaid: "0"}
	if r.Diagnostics != want {
		t.Fatalf("diagnostics %+v, want %+v", r.Diagnostics, want)
	}
	if err := r.Diagnostics.Validate(); err != nil {
		t.Fatal(err)
	}

	// With costs, the cost paid is the fee plus the slippage against the open:
	// exactly the cash the fill spent beyond the shares' value at the open.
	cfg.Cost = CostModel{Version: "costed", FeeBps: "10", SlippageBps: "5"}
	r, err = Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	shares, _ := new(big.Rat).SetString(r.Fills[0].Shares)
	cash, _ := new(big.Rat).SetString(r.Days[1].Cash)
	spent := new(big.Rat).Sub(big.NewRat(1000, 1), cash)
	spent.Sub(spent, new(big.Rat).Mul(shares, big.NewRat(100, 1)))
	paid, _ := new(big.Rat).SetString(r.Diagnostics.CostPaid)
	if gap, _ := new(big.Rat).Sub(paid, spent).Float64(); paid.Sign() <= 0 || gap > 1e-9 || gap < -1e-9 {
		t.Fatalf("cost paid %s, want %s", r.Diagnostics.CostPaid, render(spent))
	}
}

// The engine skips or reduces an unlevered buy that only unsettled sale
// proceeds could fund. The run now counts it instead of dropping it silently.
func TestDiagnosticsCountBuysClippedByUnsettledCash(t *testing.T) {
	const other = "asset-a"
	src := newSource(t, [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}})
	for day := 5; day <= 9; day++ {
		at := closeAt(day)
		if _, err := src.m.RecordDailyBars(context.Background(), []storage.DailyBar{{AssetID: other, Symbol: "ABC", Date: at.Format(time.DateOnly), Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 100, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at}}); err != nil {
			t.Fatal(err)
		}
	}
	p := planned{
		"2026-01-05": {{Asset: asset, Weight: "1"}},
		"2026-01-06": {{Asset: other, Weight: "1"}},
		"2026-01-07": {{Asset: other, Weight: "1"}},
		"2026-01-08": {{Asset: other, Weight: "1"}},
	}
	for _, kind := range []account.Type{account.Cash, account.Margin} {
		c := config(src, p, free)
		c.Assets, c.Account, c.InitialCash, c.Unlevered = []string{other, asset}, kind, "3000", true
		r, err := Run(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		// January 7 sells the first asset; its proceeds settle on January 8,
		// so the buy that day is skipped and placed one session later.
		if r.Diagnostics.UnsettledClippedBuys != 1 || len(r.Refusals) != 0 || r.Fills[len(r.Fills)-1].Date != "2026-01-08" {
			t.Fatalf("%s: %+v %+v", kind, r.Diagnostics, r.Fills)
		}
	}
	// A buy clipped only by its own costs is not an unsettled-cash clip.
	c := config(src, allIn{}, CostModel{Version: "costed", FeeBps: "10", SlippageBps: "5"})
	c.Unlevered = true
	r, err := Run(context.Background(), c)
	if err != nil || len(r.Fills) == 0 || r.Diagnostics.UnsettledClippedBuys != 0 {
		t.Fatal(r.Diagnostics, r.Fills, err)
	}
}
