package backtest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/options"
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

// usableCalls retains, for each bar, a call about 4% out of the money and 30
// days from expiry, with an indicative close on that session priced at 30%
// volatility. References are known at avail, each close at 20:15 New York.
func usableCalls(t *testing.T, bars []storage.DailyBar, avail time.Time) []alpacarecord.OptionRecord {
	t.Helper()
	out := []alpacarecord.OptionRecord{}
	for _, b := range bars {
		spot, _ := strconv.ParseFloat(b.Close, 64)
		day, _ := time.Parse(time.DateOnly, b.Date)
		expiry, strike := day.AddDate(0, 0, 30), math.Ceil(spot*1.04)
		g, err := options.Price(options.Inputs{Type: "call", Spot: spot, Strike: strike, Years: 30.0 / 365, Rate: .03, Yield: .01, Volatility: .3})
		if err != nil {
			t.Fatal(err)
		}
		symbol := fmt.Sprintf("AAA%sC%08.0f", expiry.Format("060102"), strike*1000)
		ref := alpacarecord.OptionRecord{Kind: "contract", Symbol: symbol, Underlying: "AAA", Key: "id-" + symbol, Feed: "reference", OccurredAt: avail, ObservedAt: avail, AvailableAt: avail,
			Data: json.RawMessage(fmt.Sprintf(`{"id":"id-%s","symbol":%q,"underlying_symbol":"AAA","expiration_date":%q,"strike_price":"%.0f","type":"call","size":"100"}`, symbol, symbol, expiry.Format(time.DateOnly), strike))}
		bar := ref
		bar.Kind, bar.Feed, bar.FeedSelection, bar.Key = "bar", "indicative", "provider_default_unverified", b.Date
		bar.OccurredAt = time.Date(day.Year(), day.Month(), day.Day(), 15, 0, 0, 0, gateZone)
		bar.AvailableAt = time.Date(day.Year(), day.Month(), day.Day(), 20, 15, 0, 0, gateZone)
		bar.ObservedAt = bar.AvailableAt
		bar.Data = json.RawMessage(fmt.Sprintf(`{"c":%.6f}`, g.Price))
		out = append(out, ref, bar)
	}
	return out
}

// TestCoveredCallHoldGatesEndToEnd covers Epic L #263: a declared strategy
// reading indicative chains (#258 dataset) runs the full pooled gate
// lifecycle — preparation binds the dataset, runs buy and sell the underlying
// and produce a recorded decision. The strategy holds the underlying only
// while the day's chain offers a usable covered-call plan, here for 41
// sessions; option legs remain OptionBook simulation, never gate fills.
func TestCoveredCallHoldGatesEndToEnd(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	avail := time.Date(2023, 5, 31, 1, 0, 0, 0, time.UTC)
	// The recipe's reserve limit funds no contract on a stock above about $50.
	for i, b := range retained[pooledA] {
		price, _ := strconv.ParseFloat(b.Close, 64)
		p := fmt.Sprintf("%.4f", price/4)
		b.Open, b.High, b.Low, b.Close, b.VWAP = p, p, p, p, p
		retained[pooledA][i] = b
	}
	// The far contract keeps every chain present; only the calls are usable.
	g.OptionRecords = append(syntheticOptionRecords("AAA", avail), usableCalls(t, retained[pooledA][80:121], avail)...)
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
	if p.Evidence.OptionRecords != 2+2*41 {
		t.Fatalf("evidence option records = %d, want %d", p.Evidence.OptionRecords, 2+2*41)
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
		bought, sold := false, false
		for _, f := range run.Result.Fills {
			bought, sold = bought || !strings.HasPrefix(f.Shares, "-"), sold || strings.HasPrefix(f.Shares, "-")
		}
		if !bought || !sold {
			t.Fatalf("run %s never traded both ways: %+v", run.TrialID, run.Result.Fills)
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

// A candidate that reads option chains is refused at preparation when any
// declared asset has no option record by the first decision: the first view
// would fail after the one-shot claim, or the strategy would never trade.
func TestGateRefusesChainCandidatesWithoutOptionRecords(t *testing.T) {
	early, late := time.Date(2023, 5, 31, 1, 0, 0, 0, time.UTC), time.Date(2024, 1, 2, 1, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		records []alpacarecord.OptionRecord
		assets  []string
	}{
		"none":                 {nil, []string{pooledA}},
		"after first decision": {syntheticOptionRecords("AAA", late), []string{pooledA}},
		"one asset of two":     {syntheticOptionRecords("AAA", early), []string{pooledA, pooledB}},
	} {
		t.Run(name, func(t *testing.T) {
			g, retained, pages, rates := pooledFixture(t, 300, .003)
			g.Assets, g.OptionRecords = c.assets, c.records
			for i := range g.Candidates {
				g.Candidates[i].Minimum.Requirements[0].Asset = pooledA
			}
			if len(c.records) > 0 {
				g.OptionRate, g.OptionYield, g.OptionMaxAgeSeconds = "0.03", "0.01", 345600
			}
			cfg := library.Default(library.CoveredCallHold)
			g.Candidates[2] = coveredHoldCandidate(t, "n2", cfg)
			_, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "option chains") {
				t.Fatal("accepted", err)
			}
		})
	}
}
