package backtest

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// TestGateEarningsInputValidatesAndBinds covers Epic L #259 gate plumbing:
// retained earnings dates validate at preparation, count in the evidence,
// enter the data digest only when present, and serve through GateSource
// known-at filtered.
func TestGateEarningsInputValidatesAndBinds(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	asset := g.Assets[0]
	known := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g.EarningsDates = []marketdata.EarningDate{{AssetID: asset, Date: "2026-02-02", KnownAt: known, SourceID: "synthetic"}}

	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Evidence.EarningsDates != 1 {
		t.Fatalf("evidence earnings = %d, want 1", p.Evidence.EarningsDates)
	}
	if _, err := p.Source.EarningsDates(context.Background(), asset, known.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	before, err := p.Source.EarningsDates(context.Background(), asset, known.Add(-time.Second))
	if err != nil || len(before) != 0 {
		t.Fatalf("before KnownAt = %+v %v", before, err)
	}
	after, err := p.Source.EarningsDates(context.Background(), asset, known)
	if err != nil || len(after) != 1 || after[0].Date != "2026-02-02" {
		t.Fatalf("at KnownAt = %+v %v", after, err)
	}

	// An earnings date for an undeclared asset is refused at preparation.
	g.EarningsDates[0].AssetID = "not-an-asset"
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("undeclared-asset earnings date accepted")
	}
	// Unordered dates are refused, never silently sorted into evidence.
	g.EarningsDates = []marketdata.EarningDate{
		{AssetID: asset, Date: "2026-04-02", KnownAt: known, SourceID: "synthetic"},
		{AssetID: asset, Date: "2026-02-02", KnownAt: known, SourceID: "synthetic"},
	}
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("unordered earnings dates accepted")
	}
}
