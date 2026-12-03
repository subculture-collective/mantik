package backtest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// actionGate is a synthetic 70-session gate on one asset, XYZ, which is also
// the benchmark. It splits 2-for-1 at session 30 and pays $1 from session 45.
// The retained Alpaca page also repeats the dividend under a second ID and
// reports an in-kind distribution that the owner excluded.
func actionGate(t *testing.T, pageEnd func(last time.Time) time.Time) (WalkForwardGate, map[string][]storage.DailyBar, []alpacarecord.CorporateActionSnapshot, [3]string) {
	t.Helper()
	receipt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	calendar, bars := []string{}, []storage.DailyBar{}
	for day := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC); len(calendar) < 70; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		i := len(calendar)
		calendar = append(calendar, day.Format(time.DateOnly))
		price := float64(100 + i)
		if i >= 30 {
			price /= 2
		}
		if i >= 45 {
			price--
		}
		p := fmt.Sprint(price)
		bars = append(bars, storage.DailyBar{AssetID: "a", Symbol: "XYZ", Date: calendar[i], Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
	}
	split, ex := calendar[30], calendar[45]
	exDay, _ := time.Parse(time.DateOnly, ex)
	pay := exDay.AddDate(0, 0, 10).Format(time.DateOnly)
	first, _ := time.Parse(time.DateOnly, calendar[0])
	last, _ := time.Parse(time.DateOnly, calendar[len(calendar)-1])
	requested := pageEnd(last).AddDate(0, 0, 2)
	page := alpacarecord.CorporateActionSnapshot{CaptureID: "xyz-actions", RequestedAt: &requested, AvailableAt: requested.Add(time.Minute), Contract: alpacarecord.CorporateActionContract, Symbols: []string{"XYZ"}, Start: first.AddDate(0, 0, -40).Format(time.DateOnly), End: pageEnd(last).Format(time.DateOnly), PageState: "terminal_page_only", Records: []alpacarecord.CorporateActionRecord{
		{Kind: "forward_splits", SourceID: "s1", OriginalJSON: `{"id":"s1","symbol":"XYZ","old_rate":1,"new_rate":2,"process_date":"` + split + `","ex_date":"` + split + `"}`},
		{Kind: "cash_dividends", SourceID: "d1", OriginalJSON: `{"id":"d1","symbol":"XYZ","rate":1,"process_date":"` + pay + `","ex_date":"` + ex + `","payable_date":"` + pay + `"}`},
		{Kind: "cash_dividends", SourceID: "d2", OriginalJSON: `{"id":"d2","symbol":"XYZ","rate":1.00,"process_date":"` + pay + `","ex_date":"` + ex + `","payable_date":"` + pay + `"}`},
		{Kind: "spin_offs", SourceID: "x1", OriginalJSON: `{"id":"x1","source_symbol":"XYZ","new_symbol":"NEW","process_date":"` + calendar[50] + `","ex_date":"` + calendar[50] + `"}`},
	}}
	g := WalkForwardGate{ID: "xyz-gate", Family: "xyz", ExperimentID: "xyz-wf", BaseCandidate: "base", Account: "cash", Balance: "2000", Benchmark: "spy", BenchmarkAsset: "a", Unlevered: true, Assets: []string{"a"}, AsOf: receipt.Add(time.Hour), PublicationRule: marketdata.AlpacaSIPDaily2015NY, ActionProcessLagDays: 30, ActionExclusions: []marketdata.ActionExclusion{{AssetID: "a", SourceID: "x1", Reason: "distribution in kind; not modelled"}}, MaxDailyReturn: "0.2", Calendar: calendar, Train: 20, Test: 20, Purge: 2, Embargo: 2, BaseCost: engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "2", SlippageBps: "10"}}
	for i, gross := range []float64{.5, .6, .7} {
		def := strategyspec.Definition{Name: "long-flat", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: gross, LongOnly: true}
		plan := TradeabilityPlan{Account: account.Cash, Requirements: []TradeRequirement{{Asset: "a", Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		g.Candidates = append(g.Candidates, WalkForwardCandidate{Name: []string{"base", "n1", "n2"}[i], Expression: &def, Minimum: plan})
	}
	return g, map[string][]storage.DailyBar{"a": bars}, []alpacarecord.CorporateActionSnapshot{page}, [3]string{split, ex, pay}
}

func TestWalkForwardGateTakesActionsFromRetainedResponses(t *testing.T) {
	ctx := context.Background()
	g, bars, pages, dates := actionGate(t, func(last time.Time) time.Time { return last.AddDate(0, 0, 40) })
	p, err := PrepareWalkForwardGate(ctx, g, bars, pages)
	if err != nil {
		t.Fatal(err)
	}
	d, c := p.Declaration, p.Evidence.Actions
	if !d.Coverage || d.ActionCoverage != marketdata.ActionCoverageMethod || d.MaxDailyReturn != "0.2" || len(d.ExcludedActions) != 1 || d.ExcludedActions[0].SourceID != "x1" || d.ExcludedActions[0].Reason != "distribution in kind; not modelled" {
		t.Fatalf("declaration %+v", d)
	}
	if len(c) != 1 || !c[0].Covered() || c[0].Splits != 1 || c[0].Dividends != 1 || len(c[0].Duplicates) != 1 || c[0].Duplicates[0] != "d2" {
		t.Fatalf("coverage %+v", c)
	}
	applied := p.Source.Applied["a"]
	if len(applied) != 2 || applied[0].SourceID != "s1" || applied[0].ExDate != dates[0] || applied[1].SourceID != "d1" || applied[1].PayDate != dates[2] {
		t.Fatalf("applied %+v", applied)
	}
	// Holding the benchmark through the split and the dividend, the engine
	// stays within about a basis point of the adjusted reference each session.
	// The unpaid dividend, 1.4% of the book while prices rise 0.7% a session,
	// costs about 8 bps over the calendar against a 20 bps allowance.
	b := p.Evidence.BenchmarkCheck
	if !b.Passed || b.Dividends != 1 || b.Sessions != 67 || b.DailyToleranceBPS != "10" || b.TrackingToleranceBPS != "20.0000" {
		t.Fatalf("self-check %+v", b)
	}

	// The engine given no actions, as gate runs were before #152, splits no
	// held shares: the self-check names the split day and refuses.
	broken := p.Source
	broken.Applied = map[string][]marketdata.CorporateAction{}
	b, err = checkBenchmark(ctx, broken, "a", d.SPY, d.Account, d.Balance, g.BaseCost)
	if err != nil || b.Passed || b.MaxDailyGapDate != dates[0] {
		t.Fatalf("broken self-check %+v %v", b, err)
	}
}

func TestWalkForwardGateRefusesIncompleteActionCoverage(t *testing.T) {
	ctx := context.Background()
	// The page stops at the last session, short of the pay dates processed
	// within the declared lag after it.
	g, bars, pages, _ := actionGate(t, func(last time.Time) time.Time { return last })
	if _, err := PrepareWalkForwardGate(ctx, g, bars, pages); err == nil || !strings.Contains(err.Error(), "XYZ alpaca_process_span_incomplete") {
		t.Fatal("incomplete coverage accepted", err)
	}
	// Without the owner's exclusion the in-kind distribution refuses the gate.
	g, bars, pages, _ = actionGate(t, func(last time.Time) time.Time { return last.AddDate(0, 0, 40) })
	g.ActionExclusions = nil
	if _, err := PrepareWalkForwardGate(ctx, g, bars, pages); err == nil || !strings.Contains(err.Error(), "XYZ alpaca_unsupported_action_kind:spin_offs:x1") {
		t.Fatal("in-kind distribution accepted", err)
	}
	// An exclusion for an asset outside the gate is refused, not ignored.
	g.ActionExclusions = []marketdata.ActionExclusion{{AssetID: "a", SourceID: "x1", Reason: "in kind"}, {AssetID: "other", SourceID: "y", Reason: "in kind"}}
	if _, err := PrepareWalkForwardGate(ctx, g, bars, pages); err == nil || !strings.Contains(err.Error(), "exclusion_for_undeclared_asset:y") {
		t.Fatal("stray exclusion accepted", err)
	}
}
