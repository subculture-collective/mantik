package backtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// syntheticOptionRecords builds one contract reference + same-session bar
// pair for underlying AAA (pooledFixture's symbol), following the shape of
// the options package fixtures. AvailableAt is the dataset clock.
func syntheticOptionRecords(underlying string, avail time.Time) []alpacarecord.OptionRecord {
	symbol := underlying + "260116C00100000"
	ref := alpacarecord.OptionRecord{
		Kind: "contract", Symbol: symbol, Underlying: underlying, Key: "id", Feed: "reference",
		OccurredAt: avail, ObservedAt: avail, AvailableAt: avail,
		Data: json.RawMessage(fmt.Sprintf(`{"id":"id","symbol":%q,"underlying_symbol":%q,"expiration_date":"2026-01-16","strike_price":"100","type":"call","size":"100"}`, symbol, underlying)),
	}
	bar := ref
	bar.Kind = "bar"
	bar.Feed = "indicative"
	bar.FeedSelection = "provider_default_unverified"
	// Bar session is the avail session in New York; occurred before avail.
	ny, _ := time.LoadLocation("America/New_York")
	bar.Key = avail.In(ny).Format(time.DateOnly)
	bar.OccurredAt = time.Date(avail.In(ny).Year(), avail.In(ny).Month(), avail.In(ny).Day(), 15, 0, 0, 0, ny).UTC()
	if bar.OccurredAt.After(avail) {
		bar.OccurredAt = avail.Add(-time.Hour)
	}
	bar.Data = json.RawMessage(`{"o":2,"h":2.1,"l":1.9,"c":2}`)
	return []alpacarecord.OptionRecord{ref, bar}
}

// TestGateOptionDatasetBindsAndServesChains covers Epic L #258: the gate
// preparation validates and binds the retained indicative dataset, refuses
// before the first available session, and serves point-in-time chains
// through GateSource.
func TestGateOptionDatasetBindsAndServesChains(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	avail := time.Date(2024, 6, 14, 1, 0, 0, 0, time.UTC)
	g.OptionRecords = syntheticOptionRecords("AAA", avail)
	g.OptionRate, g.OptionYield, g.OptionMaxAgeSeconds = "0.03", "0.01", 345600

	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Evidence.OptionRecords != 2 || p.Evidence.OptionModel == "" {
		t.Fatalf("evidence = %+v", p.Evidence)
	}
	asset := pooledA

	// Before the first available session the chain read fails closed.
	if _, err := p.Source.OptionChain(context.Background(), asset, avail.Add(-time.Hour)); err == nil {
		t.Fatal("chain served before first availability")
	}
	chain, err := p.Source.OptionChain(context.Background(), asset, avail)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain.Entries) != 1 || chain.Entries[0].EstimateStatus != "ok" || chain.Entries[0].Close != 2 {
		t.Fatalf("chain = %+v", chain)
	}

	// Undeclared/underlying-mismatched records and a missing scenario are
	// refused at preparation.
	g.OptionRecords = syntheticOptionRecords("ZZZ", avail)
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("undeclared-underlying option record accepted")
	}
	g.OptionRecords = syntheticOptionRecords("AAA", avail)
	g.OptionRate = ""
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("option records without scenario accepted")
	}
	// Scenario without records is refused too.
	g.OptionRate, g.OptionYield = "0.03", "0.01"
	g.OptionRecords = nil
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("option scenario without records accepted")
	}
	// No dataset at all: chains refuse in the source, preparation passes.
	g.OptionRate, g.OptionYield, g.OptionMaxAgeSeconds = "", "", 0
	p2, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Source.OptionChain(context.Background(), asset, avail); err == nil {
		t.Fatal("chain served from empty dataset")
	}
}

// Strikes are raw, so the chain's spot is the raw close. The close adjusted at
// the declaration clock carries a split the decision cannot know yet.
func TestGateOptionChainSpotIsTheRawClose(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	ex := g.Calendar[290] // after the chain's decision time
	for i, b := range retained[pooledA] {
		if b.Date >= ex {
			c, _ := strconv.ParseFloat(b.Close, 64)
			p := fmt.Sprintf("%.4f", c/2)
			retained[pooledA][i].Open, retained[pooledA][i].High, retained[pooledA][i].Low, retained[pooledA][i].Close, retained[pooledA][i].VWAP = p, p, p, p, p
		}
	}
	for i, page := range pages {
		if page.Symbols[0] == "AAA" && page.Start <= ex && ex <= page.End {
			pages[i].Records = []alpacarecord.CorporateActionRecord{{Kind: "forward_splits", SourceID: "s", OriginalJSON: `{"id":"s","symbol":"AAA","new_rate":2,"old_rate":1,"process_date":"` + ex + `","ex_date":"` + ex + `"}`}}
		}
	}
	avail := time.Date(2024, 6, 14, 1, 0, 0, 0, time.UTC)
	g.OptionRecords = syntheticOptionRecords("AAA", avail)
	g.OptionRate, g.OptionYield, g.OptionMaxAgeSeconds = "0.03", "0.01", 345600
	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := p.Source.OptionChain(context.Background(), pooledA, avail)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range p.Source.Series[pooledA] {
		if b.Date != chain.Spot.Date {
			continue
		}
		raw, _ := strconv.ParseFloat(b.Raw.Close, 64)
		if b.Close == b.Raw.Close || chain.Spot.Price != raw {
			t.Fatal("spot", chain.Spot.Price, "raw", b.Raw.Close, "adjusted", b.Close)
		}
		return
	}
	t.Fatal("no bar on the spot date")
}
