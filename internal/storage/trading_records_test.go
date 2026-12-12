package storage

import (
	"testing"
	"time"
)

func TestPostgresContractsTradingRecords(t *testing.T) {
	p := timerPostgres(t, "tradingrecords")
	empty, err := p.TradingRecords(t.Context())
	if err != nil || len(empty.Books)+len(empty.Gates)+len(empty.Windows) != 0 {
		t.Fatal(empty, err)
	}
	d, at := forwardFixture(t, p)
	forwardTrial(t, p, d, "listed")
	if _, err = p.DeclareForward(t.Context(), d, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	got, err := p.TradingRecords(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Books) != 1 || got.Books[0].ID != d.BookID || len(got.Windows) != 1 || got.Windows[0].Declaration.ID != d.ID || len(got.Trials) != 1 || got.Trials[0].Starts != 1 {
		t.Fatalf("%+v", got)
	}
	found := false
	for _, g := range got.Gates {
		if g.ID == d.GateID {
			found = g.Family == d.Family && g.StrategyID == d.StrategyID && g.Decision != nil && len(g.Spec) > 0 && g.DeclaredAt.Location() == time.UTC
		}
	}
	if !found {
		t.Fatalf("%+v", got.Gates)
	}
	// Each stored date counts once, corrections included, and the totals
	// cover every stock.
	bar := func(asset, symbol, date, price string, at time.Time) DailyBar {
		return DailyBar{AssetID: asset, Symbol: symbol, Date: date, Open: price, High: price, Low: price, Close: price, VWAP: price, Volume: 1, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at}
	}
	fetched := time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC)
	if _, err := p.RecordDailyBars(t.Context(), []DailyBar{bar("asset-spy", "SPY", "2026-12-10", "600", fetched), bar("asset-spy", "SPY", "2026-12-11", "601", fetched), bar("asset-qqq", "QQQ", "2026-12-09", "500", fetched)}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RecordDailyBars(t.Context(), []DailyBar{bar("asset-spy", "SPY", "2026-12-11", "602", fetched.Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	if got, err = p.TradingRecords(t.Context()); err != nil || got.DailyBarStocks != 2 || got.DailyBarLast != "2026-12-11" || len(got.DailyBars) != 2 ||
		got.DailyBars[1] != (DailyBarListing{Symbol: "SPY", Days: 2, First: "2026-12-10", Last: "2026-12-11"}) || got.DailyBars[0].Days != 1 {
		t.Fatalf("%+v %v", got.DailyBars, err)
	}
}
