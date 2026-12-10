package backtest

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// TestGateScaleRuntimeWallClock is a spike harness (#254): skipped unless
// MANTIK_SCALE_BENCH is set. It times PrepareWalkForwardGate (coverage,
// actions, digest) at universe scales with synthetic retained bars.
func TestGateScaleRuntimeWallClock(t *testing.T) {
	if testing.Short() || os.Getenv("MANTIK_SCALE_BENCH") == "" {
		t.Skip("set MANTIK_SCALE_BENCH=1 to run the scale spike")
	}
	receipt := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	calendar := []string{}
	for day := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC); len(calendar) < 520; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		calendar = append(calendar, day.Format(time.DateOnly))
	}
	rates := []storage.CashRate{}
	first, _ := time.Parse(time.DateOnly, calendar[0])
	for day := first.AddDate(0, 0, -40); day.Format(time.DateOnly) <= calendar[len(calendar)-1]; day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			rates = append(rates, storage.CashRate{Series: "DTB3", Date: day.Format(time.DateOnly), Percent: "3.6", Revision: 1, ReceivedAt: receipt})
		}
	}
	for _, n := range []int{10, 100, 500} {
		retained := map[string][]storage.DailyBar{}
		assets := []string{}
		for i := 0; i < n; i++ {
			asset := fmt.Sprintf("asset-%04d", i)
			assets = append(assets, asset)
			sym := fmt.Sprintf("S%04d", i)
			for _, d := range calendar {
				retained[asset] = append(retained[asset], storage.DailyBar{AssetID: asset, Symbol: sym, Date: d, Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
			}
		}
		def := strategyspec.Definition{Name: "hold-first", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: 1, LongOnly: true}
		plan := TradeabilityPlan{Account: account.Cash, Requirements: []TradeRequirement{{Asset: assets[0], Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)}
		g := WalkForwardGate{
			ID: "scale", Family: "scale", ExperimentID: "scale-exp", BaseCandidate: "base", Account: "cash", Balance: "200000",
			Benchmark: "declared", Unlevered: true, Assets: assets, AsOf: receipt.Add(time.Hour),
			PublicationRule: marketdata.AlpacaSIPDaily2015NY, CashSeries: "DTB3", Calendar: calendar, DailyReturnBound: "0.25",
			BaseCost: engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "2", SlippageBps: "10"},
			Policy: "backtest-gate-v3",
			Pooled: &PooledInput{Warmup: 20, Lag: 5, K: 8, Benchmark: pooledBenchmark(assets)},
		}
		for i, name := range []string{"base", "n1", "n2"} {
			_ = i
			g.Candidates = append(g.Candidates, WalkForwardCandidate{Name: name, Expression: &def, Minimum: plan})
		}
		// Action pages: one terminal page per asset per calendar month.
		pages := []alpacarecord.CorporateActionSnapshot{}
		empty := ""
		for _, asset := range assets {
			sym := retained[asset][0].Symbol
			for i, d := range calendar {
				if i > 0 && calendar[i-1][:7] == d[:7] {
					continue
				}
				start, _ := time.Parse(time.DateOnly, d[:7]+"-01")
				pages = append(pages, alpacarecord.CorporateActionSnapshot{CaptureID: "synthetic-" + sym + "-" + d[:7], Revision: 1, EvidenceClass: "synthetic_unqualified", Contract: alpacarecord.CorporateActionContract, Symbols: []string{sym}, Start: start.Format(time.DateOnly), End: start.AddDate(0, 1, -1).Format(time.DateOnly), AvailableAt: receipt, Records: []alpacarecord.CorporateActionRecord{}, NextPageToken: &empty, PageState: "terminal_page_only"})
			}
		}
		begin := time.Now()
		pp, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
		if err == nil {
			t.Logf(" decl validate=%v specIDmatch=%v", pp.Declaration.Validate(), len(pp.Declaration.Spec))
		}
		elapsed := time.Since(begin)
		t.Logf("prepare n=%d sessions=%d wall=%s err=%v declerr=%v", n, len(calendar), elapsed, err, func() error {
			if err != nil {
				return nil
			}
			return nil
		}())
	}
	_ = strategy.KindDailyBars
}

func pooledBenchmark(assets []string) strategygate.BenchmarkDeclaration {
	components := []strategygate.Component{{Asset: assets[0], Weight: "1"}}
	return strategygate.BenchmarkDeclaration{Name: "first-asset", Components: components, Rebalance: "none"}
}
