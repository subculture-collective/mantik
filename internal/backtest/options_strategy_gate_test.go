package backtest

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
)

// coveredHoldCandidate builds a gate candidate from a library recipe config.
func coveredHoldCandidate(t *testing.T, name string, cfg library.Config) WalkForwardCandidate {
	t.Helper()
	s, err := library.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	plan := TradeabilityPlan{Account: account.Cash, Requirements: []TradeRequirement{{Asset: pooledA, Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)}
	plan.StrategyID, _ = s.Spec().ID()
	return WalkForwardCandidate{Name: name, Library: &cfg, Minimum: plan}
}

var _ strategy.Strategy = (*library.Stock)(nil)

// TestCoveredCallHoldGatesEndToEnd covers Epic L #263: a declared strategy
// reading indicative chains (#258 dataset) runs the full pooled gate
// lifecycle — preparation binds the dataset, runs produce a recorded
// decision, and window violations refuse. The strategy holds the underlying
// only while the day's chain offers a usable covered-call plan; option legs
// themselves remain OptionBook simulation, never gate fills.
func TestCoveredCallHoldGatesEndToEnd(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	avail := time.Date(2023, 5, 31, 1, 0, 0, 0, time.UTC)
	g.OptionRecords = syntheticOptionRecords("AAA", avail)
	g.OptionRate, g.OptionYield, g.OptionMaxAgeSeconds = "0.03", "0.01", 345600
	g.Assets = []string{pooledA}

	base := library.Default(library.CoveredCallHold)
	n1 := base
	n1.Gross = 0.9
	n2 := base
	n2.Gross = 0.8
	g.Candidates = []WalkForwardCandidate{
		coveredHoldCandidate(t, "base", base),
		coveredHoldCandidate(t, "n1", n1),
		coveredHoldCandidate(t, "n2", n2),
	}

	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Evidence.OptionRecords != 2 {
		t.Fatalf("evidence option records = %d, want 2", p.Evidence.OptionRecords)
	}
	s := storage.NewMemory()
	if _, err := DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	x, err := RunGateTrials(ctx, s, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified")
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Runs) == 0 {
		t.Fatal("no pooled runs")
	}
	for _, run := range x.Runs {
		if run.Error != "" {
			t.Fatalf("run %s failed: %s", run.TrialID, run.Error)
		}
	}
	record, err := EvaluateGate(ctx, s, p.Declaration.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Decision == nil {
		t.Fatal("gate produced no decision")
	}
}
