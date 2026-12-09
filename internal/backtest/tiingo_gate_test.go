package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// All rows here are synthetic. Tiingo's terms forbid sharing its data.

func tiingoRows(asset, symbol string, at time.Time, dates ...string) []storage.TiingoDaily {
	out := []storage.TiingoDaily{}
	for _, d := range dates {
		out = append(out, storage.TiingoDaily{AssetID: asset, Symbol: symbol, Date: d, Open: "10", High: "10", Low: "10", Close: "10", Volume: 1, DivCash: "0", SplitFactor: "1", SingleSource: d < storage.TiingoSecondSourceFrom, Revision: 1, ReceivedAt: at})
	}
	return out
}

func TestTiingoGateActionsUseRowsAndTheAlpacaPayLag(t *testing.T) {
	calendar := []string{"2009-03-23", "2009-03-24", "2009-03-25"}
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	rows := tiingoRows("a", "XYZ", at, calendar...)
	rows[1].DivCash = "0.5"
	rows[2].SplitFactor = "3.000003"
	symbols := map[string][]string{"a": {"XYZ"}}
	none := ""
	// Alpaca records that list both dates give lags of 2, 3 and 5: median 3.
	lagPages := []alpacarecord.CorporateActionSnapshot{page("2020-01-01", "2020-12-31", "", &none, at,
		cash("p1", "2020-03-02", "2020-03-04"), cash("p2", "2020-06-01", "2020-06-04"), cash("p3", "2020-09-01", "2020-09-09"))}
	actions, c, err := TiingoGateActions(calendar, map[string][]storage.TiingoDaily{"a": rows}, symbols, lagPages, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	a := c.Assets[0]
	if !c.Complete || c.Rule != marketdata.TiingoEODDaily2015NY || c.Source != ActionSourceTiingo || a.Dividends != 1 || a.Splits != 1 || a.RuleClocks != 2 || a.Pages != 0 {
		t.Fatalf("coverage %+v", c)
	}
	if a.PayLag == nil || *a.PayLag != (strategygate.PayLag{Rule: PayDateRuleMedianLag, Sessions: 3, Records: 3}) {
		t.Fatalf("pay lag %+v", a.PayLag)
	}
	// 2009-03-24 plus three sessions is 2009-03-27.
	if len(a.Assumed) != 1 || a.Assumed[0].PayDate != "2009-03-27" || a.Assumed[0].ExDate != "2009-03-24" {
		t.Fatalf("assumed %+v", a.Assumed)
	}
	got := actions["a"]
	if len(got) != 2 || got[0].Kind != "cash_dividend" || got[0].Amount != "0.5" || got[0].PayDate != "2009-03-27" ||
		!got[0].KnownAt.Equal(time.Date(2009, 3, 24, 13, 30, 0, 0, time.UTC)) || got[1].Kind != "split" || got[1].From != "1" || got[1].To != "3.000003" {
		t.Fatalf("actions %+v", got)
	}
	// Without Alpaca records that list both dates the dividend is refused.
	_, c, _ = TiingoGateActions(calendar, map[string][]storage.TiingoDaily{"a": rows}, symbols, nil, at.Add(time.Hour))
	if c.Complete || len(c.Assets[0].Refused) != 1 || c.Assets[0].Refused[0].Reason != "dividend_without_pay_lag_records" {
		t.Fatalf("no lag %+v", c)
	}
	// A session without a Tiingo row is uncovered.
	_, c, _ = TiingoGateActions(calendar, map[string][]storage.TiingoDaily{"a": rows[:2]}, symbols, lagPages, at.Add(time.Hour))
	if c.Complete || strings.Join(c.Assets[0].Uncovered, ",") != "2009-03-25" {
		t.Fatalf("uncovered %+v", c)
	}
	// Rows must have been read at the gate clock.
	if _, _, err = TiingoGateActions(calendar, map[string][]storage.TiingoDaily{"a": rows}, symbols, lagPages, at.Add(-time.Hour)); err == nil {
		t.Fatal("rows received after the read clock were used")
	}
}

// A gate without the Tiingo rule keeps the data digest and declaration bytes
// it had before #160. Both were computed by the code on main before #160; the
// declaration hash moved only with the engine version (v7 #256, v8 #257).
func TestAlpacaGateDigestIsUnchanged(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{pooledA: tiingoRows(pooledA, "AAA", time.Now())}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p.Declaration)
	sum := sha256.Sum256(raw)
	if p.Evidence.DataSHA256 != "c3a2baa63a5f0074fbe036776c4c3ff2445bdf8284633920006c2d2fe0289df3" || hex.EncodeToString(sum[:]) != "32adea7a6a5192b8d17e127e8cab0c3e47ecf30aca4f9c0a55c8b8c11b38f01d" {
		t.Fatalf("digest %s declaration %x", p.Evidence.DataSHA256, sum)
	}
	if p.Evidence.BarSource != BarSourceAlpaca || p.Evidence.ActionSource != ActionSourceAlpaca || p.Evidence.SingleSource != nil {
		t.Fatalf("evidence %+v", p.Evidence)
	}
}

func TestPooledGateOnTiingoRows(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	tiingo := map[string][]storage.TiingoDaily{}
	for asset, bars := range retained {
		for _, b := range bars {
			tiingo[asset] = append(tiingo[asset], storage.TiingoDaily{AssetID: asset, Symbol: b.Symbol, Date: b.Date, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume, DivCash: "0", SplitFactor: "1", Revision: 1, ReceivedAt: b.AvailableAt})
		}
	}
	g.PublicationRule = marketdata.TiingoEODDaily2015NY
	ctx := context.Background()
	// The Alpaca bars are not read: an empty map still prepares.
	p, err := PrepareWalkForwardGate(ctx, g, nil, pages, rates, tiingo, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := p.Evidence
	if e.BarSource != BarSourceTiingo || e.ActionSource != ActionSourceTiingo || e.PayDateRule != PayDateRuleMedianLag || e.SingleSource == nil || e.SingleSource.Bars != 0 ||
		e.Measurement.Actions.Source != ActionSourceTiingo || !e.Measurement.Actions.Complete || e.DataSHA256 == "c3a2baa63a5f0074fbe036776c4c3ff2445bdf8284633920006c2d2fe0289df3" {
		t.Fatalf("evidence %+v", e)
	}
	if p.Declaration.PublicationRule != marketdata.TiingoEODDaily2015NY || !p.Declaration.Coverage {
		t.Fatalf("declaration %+v", p.Declaration)
	}
	// Missing Tiingo rows refuse the gate.
	tiingo[pooledA] = tiingo[pooledA][1:]
	if _, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, tiingo, nil); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatal("gate prepared with a missing Tiingo row", err)
	}
}

func TestTiingoGateLabelsSingleSourceBars(t *testing.T) {
	g, _, pages, rates := pooledFixture(t, 300, .003)
	// Shift the synthetic calendar so it straddles 2011-01-03.
	start := time.Date(2010, 6, 1, 0, 0, 0, 0, time.UTC)
	calendar := []string{}
	for d := start; len(calendar) < len(g.Calendar); d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			calendar = append(calendar, d.Format(time.DateOnly))
		}
	}
	g.Calendar, g.PublicationRule = calendar, marketdata.TiingoEODDaily2015NY
	receipt := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	tiingo := map[string][]storage.TiingoDaily{pooledA: tiingoRows(pooledA, "AAA", receipt, calendar...), pooledB: tiingoRows(pooledB, "BBB", receipt, calendar...)}
	// Rates and pages cover the new window too.
	rates = rates[:0]
	for d := start.AddDate(0, 0, -40); d.Format(time.DateOnly) <= calendar[len(calendar)-1]; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			rates = append(rates, storage.CashRate{Series: "DTB3", Date: d.Format(time.DateOnly), Percent: "0.1", Revision: 1, ReceivedAt: receipt})
		}
	}
	p, err := PrepareWalkForwardGate(context.Background(), g, nil, pages, rates, tiingo, nil)
	if err != nil {
		t.Fatal(err)
	}
	single := p.Evidence.SingleSource
	before := 0
	for _, d := range calendar {
		if d < storage.TiingoSecondSourceFrom {
			before++
		}
	}
	if single == nil || single.Bars != 2*before || single.From != calendar[0] || single.To != "2010-12-31" || single.Before != "2011-01-03" {
		t.Fatalf("single source %+v", single)
	}
}
