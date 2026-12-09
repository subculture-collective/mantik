package storage

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperfill"
)

func baselineObservation(id, status string, entry, delta int64, at time.Time) PaperOutcomeRecord {
	return PaperOutcomeRecord{Command: PaperOutcomeCommand{ID: id}, EvaluatedAt: at, Evaluation: PaperOutcomeEvaluation{Status: status, EntryPriceCents: entry, ObservedPriceCents: entry + delta, PriceDeltaCents: delta}}
}

func TestPaperAttributionBaselineKnownResults(t *testing.T) {
	at := time.Date(2026, 11, 9, 15, 0, 0, 0, time.UTC)
	number := func(v int64) *int64 { return &v }
	closed := PaperEconomicAttribution{Status: "position_closed", RealizedPnLCents: number(150), ClosedCostCents: number(10000)}
	rising := []PaperOutcomeRecord{baselineObservation("waiting", "waiting_horizon", 0, 0, at), baselineObservation("old", "observed", 10000, 10, at), baselineObservation("new", "observed", 10000, 100, at.Add(time.Hour))}
	cases := []struct {
		name                      string
		economics                 PaperEconomicAttribution
		observations              []PaperOutcomeRecord
		status                    string
		outcome                   string
		passive, strategy, excess *int64
	}{
		{"beats cash and passive", closed, rising, "passive_and_no_action_compared", "new", number(100), number(150), number(50)},
		{"closed without a forward quote", closed, []PaperOutcomeRecord{baselineObservation("waiting", "waiting_horizon", 0, 0, at)}, "passive_observation_unavailable", "", nil, nil, nil},
		{"loss trails passive", PaperEconomicAttribution{Status: "position_closed", RealizedPnLCents: number(-25), ClosedCostCents: number(10000)}, rising, "passive_and_no_action_compared", "new", number(100), number(-25), number(-125)},
		{"open position has no strategy return", PaperEconomicAttribution{Status: "position_open"}, rising, "position_not_closed", "new", number(100), nil, nil},
		{"no-action shows only the move it passed on", PaperEconomicAttribution{Status: "owned_execution_unavailable"}, rising, "no_capital_committed", "new", number(100), nil, nil},
		{"no-action without an observation", PaperEconomicAttribution{Status: "owned_execution_unavailable"}, nil, "no_capital_committed", "", nil, nil, nil},
	}
	equal := func(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, got := PaperAttributionBaseline(c.economics, c.observations)
			if status != c.status {
				t.Fatal(status)
			}
			if c.passive == nil {
				if got != nil {
					t.Fatal("figures from no observation", got)
				}
				return
			}
			if got.Method != PaperBaselineMethod || got.OutcomeID != c.outcome || !equal(got.PassiveReturnBPS, c.passive) || !equal(got.StrategyReturnBPS, c.strategy) || !equal(got.ExcessOverPassiveBPS, c.excess) || !equal(got.ExcessOverNoActionBPS, c.strategy) {
				t.Fatal(*got)
			}
		})
	}
}

func TestPaperAttributionMarkOpenPosition(t *testing.T) {
	at := time.Date(2026, 11, 9, 15, 0, 0, 0, time.UTC)
	// Two shares bought for 2003c all-in, one sold (close cost 1001c,
	// proceeds 1096c): one share remains with 1002c remaining basis.
	effects := []PaperExecutionEffect{
		{Kind: "fill", AmountCents: 2003, Execution: &paperfill.Fill{Quantity: 2, FeeCents: 3}},
		{Kind: "close", AmountCents: 1001, ProceedsCents: 1096, Execution: &paperfill.Fill{Quantity: 1, FeeCents: 4}},
	}
	e := paperEconomicsFromEffects(3000, effects)
	if e.Status != "position_open" {
		t.Fatalf("status = %s", e.Status)
	}
	observations := []PaperOutcomeRecord{
		baselineObservation("old", "observed", 1000, 10, at),
		baselineObservation("new", "observed", 1000, 100, at.Add(time.Hour)),
		baselineObservation("waiting", "waiting_horizon", 0, 0, at.Add(2*time.Hour)),
	}
	price, markAt, outcomeID, unrealized := PaperAttributionMark(e, observations)
	if price == nil || *price != 1100 || markAt == nil || !markAt.Equal(at.Add(time.Hour)) || outcomeID != "new" {
		t.Fatalf("mark = %v %v %q", price, markAt, outcomeID)
	}
	// Remaining basis 2003-1001=1002; mark value 1*1100; unrealized +98.
	if unrealized == nil || *unrealized != 98 {
		t.Fatalf("unrealized = %v", unrealized)
	}
	// Incomplete fill detail, closed positions, and missing observations
	// never fabricate a mark.
	broken := paperEconomicsFromEffects(3000, []PaperExecutionEffect{
		{Kind: "fill", AmountCents: 2003},
		{Kind: "close", AmountCents: 1001, ProceedsCents: 1096, Execution: &paperfill.Fill{Quantity: 1}},
	})
	if p, _, _, u := PaperAttributionMark(broken, observations); p != nil || u != nil {
		t.Fatal("mark from incomplete effects", p, u)
	}
	closed := e
	closed.Status = "position_closed"
	if p, _, _, u := PaperAttributionMark(closed, observations); p != nil || u != nil {
		t.Fatal("mark for closed position", p, u)
	}
	if p, _, _, u := PaperAttributionMark(e, nil); p != nil || u != nil {
		t.Fatal("mark without observations", p, u)
	}
}
