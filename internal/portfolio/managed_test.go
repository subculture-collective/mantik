package portfolio

import (
	"math"
	"testing"
	"time"
)

func managedEvidence() CapitalEvidence {
	return CapitalEvidence{AccountID: "main-paper", Currency: "USD", Source: "account-receipt-v1", AsOf: clock,
		BrokerEquityMicros: 150 * cent, Results: []AttributableResult{
			{ID: "one", ClosedAt: clock.Add(-2 * time.Second), NetMicros: 10 * cent, Reviewed: true},
			{ID: "two", ClosedAt: clock.Add(-time.Second), NetMicros: -5 * cent, Reviewed: true},
		}}
}

func TestEvaluateCapitalModes(t *testing.T) {
	evidence := managedEvidence()
	for _, tc := range []struct {
		name   string
		policy CapitalPolicy
		want   int64
		count  int
	}{
		{"broker", CapitalPolicy{Mode: CapitalBroker, MaxAge: time.Minute}, 150 * cent, 0},
		{"capped", CapitalPolicy{Mode: CapitalCapped, CapMicros: 100 * cent, MaxAge: time.Minute}, 100 * cent, 0},
		{"simulated", CapitalPolicy{Mode: CapitalSimulated, StartingMicros: 100 * cent}, 105 * cent, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluateCapital(tc.policy, evidence, clock)
			if err != nil || got.Mode != string(tc.policy.Mode) || got.EquityMicros != tc.want || got.ResultCount != tc.count || got.Source != evidence.Source || got.AsOf != evidence.AsOf {
				t.Fatalf("managed capital = %+v, %v", got, err)
			}
		})
	}
}

func TestEvaluateCapitalRejectsAmbiguousEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*CapitalPolicy, *CapitalEvidence, *time.Time)
	}{
		{"mode", func(p *CapitalPolicy, _ *CapitalEvidence, _ *time.Time) { p.Mode = "other" }},
		{"source", func(_ *CapitalPolicy, e *CapitalEvidence, _ *time.Time) { e.Source = "" }},
		{"future", func(_ *CapitalPolicy, e *CapitalEvidence, at *time.Time) { e.AsOf = at.Add(time.Second) }},
		{"stale broker", func(_ *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			e.AsOf = e.AsOf.Add(-time.Minute - time.Nanosecond)
		}},
		{"zero equity", func(_ *CapitalPolicy, e *CapitalEvidence, _ *time.Time) { e.BrokerEquityMicros = 0 }},
		{"missing cap", func(p *CapitalPolicy, _ *CapitalEvidence, _ *time.Time) { p.Mode, p.CapMicros = CapitalCapped, 0 }},
		{"missing start", func(p *CapitalPolicy, _ *CapitalEvidence, _ *time.Time) {
			p.Mode, p.StartingMicros = CapitalSimulated, 0
		}},
		{"unreviewed", func(p *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			p.Mode, e.Results[0].Reviewed = CapitalSimulated, false
		}},
		{"duplicate", func(p *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			p.Mode, e.Results[1].ID = CapitalSimulated, e.Results[0].ID
		}},
		{"late result", func(p *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			p.Mode, e.Results[0].ClosedAt = CapitalSimulated, e.AsOf.Add(time.Second)
		}},
		{"exhausted", func(p *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			p.Mode, p.StartingMicros, e.Results = CapitalSimulated, cent, []AttributableResult{{ID: "loss", ClosedAt: e.AsOf, NetMicros: -cent, Reviewed: true}}
		}},
		{"overflow", func(p *CapitalPolicy, e *CapitalEvidence, _ *time.Time) {
			p.Mode, p.StartingMicros, e.Results = CapitalSimulated, math.MaxInt64, []AttributableResult{{ID: "gain", ClosedAt: e.AsOf, NetMicros: 1, Reviewed: true}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := CapitalPolicy{Mode: CapitalBroker, MaxAge: time.Minute}
			e := managedEvidence()
			at := clock
			tc.change(&p, &e, &at)
			if got, err := EvaluateCapital(p, e, at); err == nil || got != (ManagedCapital{}) {
				t.Fatalf("accepted %+v", got)
			}
		})
	}
}

func TestEvaluateCapitalDoesNotUseDepositsOrBrokerEquityForSimulation(t *testing.T) {
	e := managedEvidence()
	e.BrokerEquityMicros = math.MaxInt64
	got, err := EvaluateCapital(CapitalPolicy{Mode: CapitalSimulated, StartingMicros: 80 * cent}, e, clock)
	if err != nil || got.EquityMicros != 85*cent {
		t.Fatalf("simulated capital used unsupported funding: %+v, %v", got, err)
	}
}

func TestEvaluateCapitalOrderDoesNotChangeSameClockResults(t *testing.T) {
	e := managedEvidence()
	e.Results[0].ClosedAt, e.Results[1].ClosedAt = clock, clock
	first, err := EvaluateCapital(CapitalPolicy{Mode: CapitalSimulated, StartingMicros: 100 * cent}, e, clock)
	if err != nil {
		t.Fatal(err)
	}
	e.Results[0], e.Results[1] = e.Results[1], e.Results[0]
	second, err := EvaluateCapital(CapitalPolicy{Mode: CapitalSimulated, StartingMicros: 100 * cent}, e, clock)
	if err != nil || second != first {
		t.Fatalf("non-deterministic capital: %+v, %+v, %v", first, second, err)
	}
}
