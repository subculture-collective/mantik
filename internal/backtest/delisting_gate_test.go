package backtest

import (
	"context"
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

// delistingGateFixture builds a pooled gate where asset A (traded) leaves
// mid-window and asset B (benchmark only) keeps full bars.
func delistingGateFixture(t *testing.T, leaveIdx int) (WalkForwardGate, map[string][]storage.DailyBar, []alpacarecord.CorporateActionSnapshot, []storage.CashRate) {
	t.Helper()
	receipt := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	calendar := []string{}
	retained := map[string][]storage.DailyBar{}
	for day := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC); len(calendar) < 300; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		calendar = append(calendar, day.Format(time.DateOnly))
	}
	for idx, d := range calendar {
		retained[pooledB] = append(retained[pooledB], storage.DailyBar{AssetID: pooledB, Symbol: "BBB", Date: d, Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
		if idx <= leaveIdx {
			retained[pooledA] = append(retained[pooledA], storage.DailyBar{AssetID: pooledA, Symbol: "AAA", Date: d, Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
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
	g := WalkForwardGate{ID: "delist-gate", Family: "delist-gate", ExperimentID: "delist-exp", BaseCandidate: "base", Account: "cash", Balance: "2000", Benchmark: "declared", Unlevered: true, Assets: []string{pooledA}, AsOf: receipt.Add(time.Hour), PublicationRule: marketdata.AlpacaSIPDaily2015NY, CashSeries: "DTB3", Calendar: calendar, DailyReturnBound: "0.25", BaseCost: engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "2", SlippageBps: "10"}, Policy: strategygate.PolicyV3,
		Pooled: &PooledInput{Warmup: 20, Lag: 5, K: 8, Benchmark: strategygate.BenchmarkDeclaration{Name: "only-b", Components: []strategygate.Component{{Asset: pooledB, Weight: "1"}}, Rebalance: "none"}}}
	for i, gross := range []float64{1, .9, .8} {
		def := strategyspec.Definition{Name: "hold-a", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: gross, LongOnly: true}
		plan := TradeabilityPlan{Account: account.Cash, Requirements: []TradeRequirement{{Asset: pooledA, Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)}
		g.Candidates = append(g.Candidates, WalkForwardCandidate{Name: []string{"base", "n1", "n2"}[i], Expression: &def, Minimum: plan})
	}
	return g, retained, pages, rates
}

// The engine does not apply terminal returns, so a gate with an asset that
// leaves before its last session is refused at preparation, before any
// one-shot claim. An asset that leaves on the last session has every bar.
func TestGateRefusesMidWindowLeaver(t *testing.T) {
	prepare := func(g WalkForwardGate, retained map[string][]storage.DailyBar, pages []alpacarecord.CorporateActionSnapshot, rates []storage.CashRate) (PreparedGate, error) {
		return PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, nil, nil)
	}
	known := time.Date(2024, 3, 1, 1, 0, 0, 0, time.UTC)
	leaver := func(date string) marketdata.Delisting {
		return marketdata.Delisting{AssetID: pooledA, LeaveDate: date, KnownAt: known, SourceID: "sec-edgar-form25/0000000329-26-000001", TerminalReturn: "-0.5", ReturnBasis: "cash"}
	}

	g, retained, pages, rates := delistingGateFixture(t, 200)
	g.Delistings = []marketdata.Delisting{leaver(g.Calendar[200])}
	if _, err := prepare(g, retained, pages, rates); err == nil || !strings.Contains(err.Error(), "terminal returns are not applied") {
		t.Fatal("observed mid-window leaver accepted", err)
	}
	g.Delistings[0].ReturnBasis, g.Delistings[0].TerminalReturn = "unavailable", ""
	if _, err := prepare(g, retained, pages, rates); err == nil || !strings.Contains(err.Error(), "terminal returns are not applied") {
		t.Fatal("unavailable mid-window leaver accepted", err)
	}

	g, retained, pages, rates = delistingGateFixture(t, 299)
	g.Delistings = []marketdata.Delisting{leaver(g.Calendar[299])}
	p, err := prepare(g, retained, pages, rates)
	if err != nil || !p.Declaration.Coverage {
		t.Fatal("last-session leaver refused", err)
	}
	if got := p.Source.DelistingsKnown(known); len(got) != 1 || len(p.Source.DelistingsKnown(known.Add(-time.Hour))) != 0 {
		t.Fatalf("known = %+v", got)
	}

	// Undeclared asset refused.
	g.Delistings[0].AssetID = "not-an-asset"
	if _, err := prepare(g, retained, pages, rates); err == nil {
		t.Fatal("undeclared-asset delisting accepted")
	}
}
