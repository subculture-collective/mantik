package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const walkForwardAsset = "b28f4066-752a-432f-804f-32f42e9c2b7f"

func receipt() time.Time { return time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC) }

// actionPages returns complete synthetic SPY corporate-action pages, one per
// calendar month, received at the given clock. Records go on the first page.
func actionPages(calendar []string, at time.Time, records []alpacarecord.CorporateActionRecord) []alpacarecord.CorporateActionSnapshot {
	out := []alpacarecord.CorporateActionSnapshot{}
	empty := ""
	for _, d := range calendar {
		month := d[:7]
		if len(out) > 0 && out[len(out)-1].Start[:7] == month {
			continue
		}
		start, _ := time.Parse(time.DateOnly, month+"-01")
		out = append(out, alpacarecord.CorporateActionSnapshot{CaptureID: "synthetic-" + month, Revision: 1, EvidenceClass: "synthetic_unqualified", Contract: alpacarecord.CorporateActionContract, Symbols: []string{"SPY"}, Start: start.Format(time.DateOnly), End: start.AddDate(0, 1, -1).Format(time.DateOnly), AvailableAt: at, Records: []alpacarecord.CorporateActionRecord{}, NextPageToken: &empty, PageState: "terminal_page_only"})
	}
	out[0].Records = records
	return out
}

// walkForwardFixture retains synthetic backfill bars, received in one later
// chunk as the real backfill does, and a three-candidate long/flat declaration.
// The calendar crosses the March 2025 daylight-saving change.
func walkForwardFixture(t *testing.T, price func(int) int, skip string) (*storage.Memory, backtest.WalkForwardGate) {
	t.Helper()
	receipt := receipt()
	calendar := []string{}
	bars := []storage.DailyBar{}
	for day := time.Date(2025, 1, 6, 0, 0, 0, 0, time.UTC); len(calendar) < 70; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		date := day.Format(time.DateOnly)
		calendar = append(calendar, date)
		if date == skip {
			continue
		}
		p := fmt.Sprint(price(len(calendar) - 1))
		bars = append(bars, storage.DailyBar{AssetID: walkForwardAsset, Symbol: "SPY", Date: date, Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt})
	}
	s := storage.NewMemory()
	if _, e := s.RecordDailyBars(context.Background(), bars); e != nil {
		t.Fatal(e)
	}
	retainSyntheticCash(t, s, "2024-12-02", calendar[len(calendar)-1], receipt)
	g := backtest.WalkForwardGate{ID: "spy-long-flat", Family: "spy-long-flat", ExperimentID: "spy-long-flat-wf", BaseCandidate: "base", Account: "cash", Balance: "2000", Benchmark: "cash", BenchmarkAsset: walkForwardAsset, Unlevered: true, Assets: []string{walkForwardAsset}, AsOf: receipt.Add(time.Hour), PublicationRule: marketdata.AlpacaSIPDaily2015NY, CashSeries: "DTB3", Calendar: calendar, DailyReturnBound: "0.25", Train: 20, Test: 20, Purge: 2, Embargo: 2, BaseCost: engine.CostModel{Version: "base", FeeBps: "0", SlippageBps: "0"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "1", SlippageBps: "5"}}
	for i, gross := range []float64{.2, .3, .4} {
		name := []string{"base", "neighbour1", "neighbour2"}[i]
		def := strategyspec.Definition{Name: "long-flat", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: gross, LongOnly: true}
		plan := backtest.TradeabilityPlan{Account: account.Cash, Requirements: []backtest.TradeRequirement{{Asset: walkForwardAsset, Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}
		g.Candidates = append(g.Candidates, backtest.WalkForwardCandidate{Name: name, Expression: &def, Minimum: plan})
	}
	return s, g
}

// retainSyntheticCash retains a synthetic 3.6% DTB3 rate for every weekday
// from first to last, in one later response, as a backfill would.
func retainSyntheticCash(t *testing.T, s *storage.Memory, first, last string, receipt time.Time) {
	t.Helper()
	body := "observation_date,DTB3\n"
	rates := []storage.CashRate{}
	start, _ := time.Parse(time.DateOnly, first)
	for day := start; day.Format(time.DateOnly) <= last; day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			body += day.Format(time.DateOnly) + ",3.6\n"
			rates = append(rates, storage.CashRate{Series: "DTB3", Date: day.Format(time.DateOnly), Percent: "3.6"})
		}
	}
	res := storage.CashRateResponse{Series: "DTB3", RequestURL: "https://example.test/graph/fredgraph.csv?id=DTB3", ReceivedAt: receipt, Body: []byte(body), SHA256: workerplan.Digest([]byte(body))}
	if _, e := s.RetainCashRates(context.Background(), res, rates); e != nil {
		t.Fatal(e)
	}
}

func TestStrategyGateWalkForwardRegistersTrialsForEvaluate(t *testing.T) {
	for name, price := range map[string]func(int) int{"rising": func(i int) int { return 100 + i }, "falling": func(i int) int { return 200 - i }} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, g := walkForwardFixture(t, price, "")
			report, e := gateWalkForward(ctx, s, s, actionPages(g.Calendar, receipt(), nil), g)
			if e != nil {
				t.Fatal(e)
			}
			d := report.Gate.Declaration
			if !d.Coverage || !d.Availability || d.PublicationRule != marketdata.AlpacaSIPDaily2015NY || report.Evidence.DataSHA256 != d.DataSHA256 || report.Evidence.Coverage.Bars != 70 || report.Evidence.RuleClocks != 70 || report.Runs != 2*3*3 || len(report.Failed) != 0 {
				t.Fatal("walk-forward report", report.Evidence, report.Runs, report.Failed, d.PublicationRule)
			}
			// The cash reference is the dated rate: a 3.6% discount is a money-market
			// yield of about 3.633%, which earns 9/89181 over one calendar day.
			if d.Cash.Name != "dated-DTB3-cash" || d.Cash.Returns[0].Return != "0" || d.Cash.Returns[1].Return != "0.000100918357" || report.Evidence.CashSeries != "DTB3" || report.Evidence.CashRule != marketdata.FREDDTB3SecondWeekday || report.Evidence.CashRuleClocks != report.Evidence.CashRates || report.Evidence.CashRates < 70 {
				t.Fatal("cash reference", d.Cash.Name, d.Cash.Returns[:2], report.Evidence)
			}
			trials, e := s.StrategyTrials(ctx, g.Family)
			if e != nil || len(trials) == 0 || !strings.Contains(string(trials[0].Start.Config), `"cash_rate":"DTB3/`+marketdata.FREDDTB3SecondWeekday+`"`) {
				t.Fatal("trial does not record its cash rate", e)
			}
			retained, e := s.DailyBarsAsOf(ctx, walkForwardAsset, g.AsOf)
			if e != nil || !retained[0].AvailableAt.Equal(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)) {
				t.Fatal("retained receipt changed", retained[0], e)
			}
			if _, e = gateWalkForward(ctx, s, s, actionPages(g.Calendar, receipt(), nil), g); e == nil || !strings.Contains(e.Error(), "already has registered attempts") {
				t.Fatal("rerun added family starts", e)
			}
			r, e := backtest.EvaluateGate(ctx, s, g.ID)
			if e != nil || r.Decision == nil {
				t.Fatal(r, e)
			}
			want := map[string]string{"rising": "passed", "falling": "failed"}[name]
			if r.Decision.Status != want {
				t.Fatal("decision", r.Decision.Status, r.Decision.Checks)
			}
			for _, c := range r.Decision.Checks {
				if (c.Code == "source_coverage" || c.Code == "point_in_time" || strings.HasSuffix(c.Code, "/dates")) && !c.Passed {
					t.Fatal("computed source review or session layout failed", c)
				}
			}
		})
	}
}

func TestStrategyGateWalkForwardRefusesUncoveredOrEarlyBarsBeforeDeclaring(t *testing.T) {
	reasons := map[string]string{"gap": "2025-02-12 missing", "intraday receipt": "precedes the session close", "unknown rule": "unknown rule", "no cash series": "cash-rate series", "cash correction": "not a first revision"}
	for name, mutate := range map[string]func(*storage.Memory, *backtest.WalkForwardGate){
		"gap": nil,
		"intraday receipt": func(s *storage.Memory, g *backtest.WalkForwardGate) {
			at := time.Date(2025, 4, 14, 15, 0, 0, 0, time.UTC) // 11:00 New York, before the close
			p := "500"
			if _, e := s.RecordDailyBars(context.Background(), []storage.DailyBar{{AssetID: walkForwardAsset, Symbol: "SPY", Date: "2025-04-14", Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at}}); e != nil {
				t.Fatal(e)
			}
			g.Calendar = append(g.Calendar, "2025-04-14")
		},
		"unknown rule":   func(_ *storage.Memory, g *backtest.WalkForwardGate) { g.PublicationRule = "receipt-only" },
		"no cash series": func(_ *storage.Memory, g *backtest.WalkForwardGate) { g.CashSeries = "" },
		// The rule covers first revisions only; a later corrected value is refused.
		"cash correction": func(s *storage.Memory, g *backtest.WalkForwardGate) {
			body := []byte("observation_date,DTB3\n2025-02-03,3.7\n")
			res := storage.CashRateResponse{Series: "DTB3", RequestURL: "https://example.test/graph/fredgraph.csv?id=DTB3", ReceivedAt: g.AsOf.Add(-time.Minute), Body: body, SHA256: workerplan.Digest(body)}
			if _, e := s.RetainCashRates(context.Background(), res, []storage.CashRate{{Series: "DTB3", Date: "2025-02-03", Percent: "3.7"}}); e != nil {
				t.Fatal(e)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			skip := ""
			if mutate == nil {
				skip = "2025-02-12"
			}
			s, g := walkForwardFixture(t, func(i int) int { return 100 + i }, skip)
			if mutate != nil {
				mutate(s, &g)
			}
			if _, e := gateWalkForward(ctx, s, s, actionPages(g.Calendar, receipt(), nil), g); e == nil || !strings.Contains(e.Error(), reasons[name]) {
				t.Fatal("unchecked source accepted", e)
			}
			if _, e := s.StrategyGate(ctx, g.ID); !errors.Is(e, strategygate.ErrNotFound) {
				t.Fatal("refused source was declared", e)
			}
			if n, e := s.StrategyTrialSearchTotal(ctx, g.Family); e != nil || n != 0 {
				t.Fatal("refused source registered attempts", n, e)
			}
		})
	}
}

// backtest-gate-v2 (#148) flows from the walk-forward input to the declared
// and decided gate; an empty policy stays v1 and an unknown one is refused.
func TestStrategyGateWalkForwardPolicy(t *testing.T) {
	ctx := context.Background()
	for policy, want := range map[string]string{"": "backtest-gate-v1", "backtest-gate-v2": "backtest-gate-v2", "backtest-gate-v9": ""} {
		s, g := walkForwardFixture(t, func(i int) int { return 100 + i }, "")
		g.Policy = policy
		report, e := gateWalkForward(ctx, s, s, actionPages(g.Calendar, receipt(), nil), g)
		if want == "" {
			if e == nil {
				t.Fatal("unknown policy accepted")
			}
			continue
		}
		if e != nil || report.Gate.Declaration.Policy != want {
			t.Fatal(policy, report.Gate.Declaration.Policy, e)
		}
		r, e := backtest.EvaluateGate(ctx, s, g.ID)
		if e != nil || r.Decision == nil || r.Decision.Policy != want || r.Decision.Status != "passed" {
			t.Fatal(policy, r.Decision, e)
		}
	}
}

// A hand-declared v3 input could choose its own K, so one hypothesis could be
// rerun at K = 1. Only the programme registry runs v3 (#163).
func TestStrategyGateWalkForwardRefusesHandDeclaredPooledGates(t *testing.T) {
	ctx := context.Background()
	s, g := walkForwardFixture(t, func(i int) int { return 100 + i }, "")
	g.Policy, g.Benchmark, g.BenchmarkAsset, g.Train, g.Test, g.Purge, g.Embargo = strategygate.PolicyV3, "declared", "", 0, 0, 0, 0
	g.Pooled = &backtest.PooledInput{Lag: 5, K: 1, Benchmark: strategygate.BenchmarkDeclaration{Name: "spy", Components: []strategygate.Component{{Asset: walkForwardAsset, Weight: "1"}}, Rebalance: "none"}}
	_, e := gateWalkForward(ctx, s, s, actionPages(g.Calendar, receipt(), nil), g)
	if e == nil || !strings.Contains(e.Error(), "programme --action run") {
		t.Fatal("hand-declared v3 gate", e)
	}
	if n, e := s.StrategyTrialSearchTotal(ctx, g.Family); e != nil || n != 0 {
		t.Fatal("refused gate registered attempts", n, e)
	}
}

// A gate declares fully invested unlevered candidates (gross 1.0), a monthly
// cadence and fixed weights, and a 200-session moving average compiles for
// its one-asset universe (#161). Every attempt completes under both costs.
func TestStrategyGateWalkForwardAcceptsGrossOneAndScheduledExpressions(t *testing.T) {
	s, g := walkForwardFixture(t, func(i int) int { return 100 + i%7 }, "")
	above := &strategyspec.Expr{Op: "gt", Args: []*strategyspec.Expr{{Op: "field", Field: "close"}, {Op: "mean", Window: 200, Args: []*strategyspec.Expr{{Op: "field", Field: "close"}}}}}
	defs := []strategyspec.Definition{
		{Name: "long-flat", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: 1, LongOnly: true},
		{Name: "long-flat", Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: 1, LongOnly: true, Cadence: "monthly", FixedWeight: 1},
		{Name: "trend", Score: &strategyspec.Expr{Op: "where", Args: []*strategyspec.Expr{above, {Op: "const", Value: 1}, {Op: "const", Value: 0}}}, Gross: 1, LongOnly: true, Cadence: "monthly", FixedWeight: .2},
	}
	for i := range defs {
		g.Candidates[i].Expression = &defs[i]
	}
	report, e := gateWalkForward(context.Background(), s, s, actionPages(g.Calendar, receipt(), nil), g)
	if e != nil || report.Runs != 2*3*3 || len(report.Failed) != 0 {
		t.Fatal(report.Runs, report.Failed, e)
	}
}

// Corporate actions come only from retained provider pages (#156). A split on
// the pages reaches the bars and the book; one missing from them shows up as
// a one-day loss that fails the declared bound, naming the date.
func TestStrategyGateWalkForwardTakesActionsFromRetainedPages(t *testing.T) {
	splitAt := 55 // inside fold 1's test sessions, after the runs have bought
	split := func(i int) int {
		if i < splitAt {
			return 2 * (100 + i)
		}
		return 100 + i
	}
	record := func(kind, body string) alpacarecord.CorporateActionRecord {
		return alpacarecord.CorporateActionRecord{Kind: kind, SourceID: kind + "-1", OriginalJSON: body}
	}
	for name, tc := range map[string]struct {
		price   func(int) int
		records func(ex string) []alpacarecord.CorporateActionRecord
		pages   bool
		refusal string
	}{
		"split on pages": {split, func(ex string) []alpacarecord.CorporateActionRecord {
			r := record("forward_splits", `{"id":"s","symbol":"SPY","new_rate":2,"old_rate":1,"process_date":"`+ex+`","ex_date":"`+ex+`"}`)
			return []alpacarecord.CorporateActionRecord{r, r}
		}, true, ""},
		"split missing": {split, nil, true, ""},
		"dividend without pay date": {func(i int) int { return 100 + i }, func(ex string) []alpacarecord.CorporateActionRecord {
			return []alpacarecord.CorporateActionRecord{record("cash_dividends", `{"id":"d","symbol":"SPY","rate":1,"ex_date":"`+ex+`"}`)}
		}, true, "dividend_without_pay_date"},
		"in-kind outside calendar": {func(i int) int { return 100 + i }, func(string) []alpacarecord.CorporateActionRecord {
			return []alpacarecord.CorporateActionRecord{record("spin_offs", `{"id":"x","source_symbol":"SPY","new_symbol":"NEW","ex_date":"2024-12-02"}`)}
		}, true, ""},
		"no pages": {func(i int) int { return 100 + i }, nil, false, "no complete retained action page for 2025-01-06"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, g := walkForwardFixture(t, tc.price, "")
			if name == "split missing" {
				// The candidates hold 20-40% gross, so a halved price costs 10-20%.
				g.DailyReturnBound = "0.05"
			}
			var records []alpacarecord.CorporateActionRecord
			if tc.records != nil {
				records = tc.records(g.Calendar[splitAt])
			}
			pages := actionPages(g.Calendar, receipt(), records)
			if !tc.pages {
				pages = pages[1:]
			}
			report, e := gateWalkForward(ctx, s, s, pages, g)
			if tc.refusal != "" {
				if e == nil || !strings.Contains(e.Error(), tc.refusal) {
					t.Fatal("incomplete actions accepted", e)
				}
				if _, e := s.StrategyGate(ctx, g.ID); !errors.Is(e, strategygate.ErrNotFound) {
					t.Fatal("refused source was declared", e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			m := report.Gate.Declaration.Measurement
			if m == nil || !m.Actions.Complete || !m.Benchmark.Passed || !report.Gate.Declaration.Coverage || report.Gate.Declaration.DailyReturnBound != g.DailyReturnBound {
				t.Fatal("measurement", m)
			}
			a := m.Actions.Assets[0]
			switch name {
			case "split on pages":
				if a.Splits != 1 || a.Duplicates != 1 || a.RuleClocks != 1 {
					t.Fatalf("split review %+v", a)
				}
			case "in-kind outside calendar":
				if len(a.Excluded) != 1 || a.Excluded[0].Reason != "in_kind_distribution" || len(a.Refused) != 0 {
					t.Fatalf("exclusion %+v", a)
				}
			}
			r, e := backtest.EvaluateGate(ctx, s, g.ID)
			if e != nil || r.Decision == nil {
				t.Fatal(r, e)
			}
			beyond := []string{}
			for _, c := range r.Decision.Checks {
				if (c.Code == "source_actions" || c.Code == "benchmark_self_check") && !c.Passed {
					t.Fatal(c)
				}
				if strings.HasSuffix(c.Code, "/daily_return_bound") && !c.Passed {
					beyond = append(beyond, c.Reason)
				}
			}
			if name == "split missing" {
				if len(beyond) == 0 || !strings.HasSuffix(beyond[0], g.Calendar[splitAt]) {
					t.Fatal("unapplied split passed the integrity check", beyond)
				}
			} else if len(beyond) != 0 || r.Decision.Status != "passed" {
				t.Fatal("decision", r.Decision.Status, beyond)
			}
		})
	}
}
