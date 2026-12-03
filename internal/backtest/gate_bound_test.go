package backtest

import (
	"context"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// A declared one-day return bound is an integrity check on every retained
// attempt, naming the first session beyond it. A declaration without a bound,
// as every v1 and v2 gate before #156 was, gets no such check.
func TestGateOneDayReturnBound(t *testing.T) {
	for _, bound := range []string{"", "0.5", "0.001"} {
		t.Run("bound "+bound, func(t *testing.T) {
			s, d, cs, cfg := gateFixture(t)
			d.Coverage, d.Availability = true, true
			d.Benchmark = "cash"
			for i := range d.SPY.Returns {
				d.SPY.Returns[i].Return = "0"
			}
			d.MaxDailyReturn = bound
			ctx := context.Background()
			if _, e := DeclareGate(ctx, s, d); e != nil {
				t.Fatal(e)
			}
			if _, e := WalkForward(ctx, s, cfg, d.Calendar, Design{d.Train, d.Test, d.Purge, d.Embargo}, engine.CostModel{Version: "stress", FeeBps: "1", SlippageBps: "5"}, cs, engine.Trial{ID: d.ExperimentID, Family: d.Family, DataSHA256: d.DataSHA256, EvidenceClass: "historical_market_unqualified"}); e != nil {
				t.Fatal(e)
			}
			r, e := EvaluateGate(ctx, s, d.ID)
			if e != nil {
				t.Fatal(e)
			}
			checked, failed := 0, []strategygate.Check{}
			for _, c := range r.Decision.Checks {
				if strings.HasSuffix(c.Code, "/daily_return_bound") {
					checked++
					if !c.Passed {
						failed = append(failed, c)
					}
				}
			}
			want := map[string]string{"": "passed", "0.5": "passed", "0.001": "failed"}[bound]
			if r.Decision.Status != want || bound == "" && checked != 0 || bound != "" && checked != 18 {
				t.Fatal(r.Decision.Status, checked, failed)
			}
			// Prices rise by one a session from 100, so a 0.2 weight returns
			// 0.2/101 on the first session it holds through a close.
			if bound == "0.001" && (len(failed) != 18 || failed[0].Code != "fold_0/base/train/daily_return_bound" || failed[0].Reason != "one_day_return_beyond_declared_bound_0.001; first: 2026-01-03 returned 0.00198019802; sessions: 18") {
				t.Fatal("bound failure does not name the date", failed)
			}
			if len(r.Decision.Diagnostics) != 2 || r.Decision.Diagnostics[0].Run.WorstDate == "" {
				t.Fatal("run diagnostics missing from the decision", r.Decision.Diagnostics)
			}
		})
	}
	s, d, _, _ := gateFixture(t)
	d.MaxDailyReturn = "-0.1"
	if _, e := DeclareGate(context.Background(), s, d); e == nil {
		t.Fatal("negative bound declared")
	}
}
