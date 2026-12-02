package backtest

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

type holdAll struct{}

func (holdAll) Spec() strategy.Spec {
	return strategy.Spec{Name: "hold-all", Version: "1", Data: []string{strategy.KindDailyBars}}
}
func (holdAll) Decide(strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{{Asset: "a", Weight: "1"}}}, nil
}

// A gate run marks holdings at raw prices, so the source must hand the engine
// the actions: a forward split, a reverse split and a dividend that become
// known only during the run must leave a held position's value intact.
func TestGateSourceCarriesActionsToTheBook(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 1, day, 21, 0, 0, 0, time.UTC) }
	raw := []storage.DailyBar{}
	for i, p := range []string{"100", "100", "50", "50", "200", "199", "200"} {
		c := at(5 + i)
		raw = append(raw, storage.DailyBar{AssetID: "a", Symbol: "XYZ", Date: c.Format(time.DateOnly), Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 10, PublishedAt: c, ObservedAt: c, AvailableAt: c})
	}
	// Known the evening before each ex-date, after the first decisions.
	actions := []marketdata.CorporateAction{
		{SourceID: "s", Kind: "split", ExDate: "2026-01-07", From: "1", To: "2", KnownAt: at(6)},
		{SourceID: "r", Kind: "split", ExDate: "2026-01-09", From: "4", To: "1", KnownAt: at(8)},
		{SourceID: "d", Kind: "cash_dividend", ExDate: "2026-01-10", PayDate: "2026-01-11", Amount: "1", KnownAt: at(9)},
	}
	series, err := marketdata.Adjust("a", raw, actions, at(12))
	if err != nil {
		t.Fatal(err)
	}
	src := GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}}
	src.add("XYZ", series)

	early, err := src.AdjustedBars(context.Background(), "a", at(5))
	if err != nil || len(early.Applied) != 0 || len(early.Bars) != 1 {
		t.Fatalf("a read before any action is known lists none: %+v %v", early, err)
	}
	r, err := engine.Run(context.Background(), engine.Config{Strategy: holdAll{}, Source: src, Assets: []string{"a"}, Start: at(1), End: at(11).Add(time.Hour), InitialCash: "1000", Cost: engine.CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	// Ten shares at 100 become twenty at 50, then five at 200. The ex-date
	// drops the price to 199 while the $5 receivable offsets it.
	want := []string{"1000", "1000", "1000", "1000", "1000", "1000", "1005"}
	for i, d := range r.Days {
		if d.Equity != want[i] {
			t.Fatalf("day %s equity %s, want %s", d.Date, d.Equity, want[i])
		}
	}
}
