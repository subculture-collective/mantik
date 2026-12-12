package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
)

type marketScanBackend interface {
	MarketScanStore
	dailyBarBackend
	DailyBarSpans(context.Context, []string) (map[string]DailyBarSpan, error)
}

func TestMemoryMarketScans(t *testing.T) { marketScanContracts(t, NewMemory()) }

func TestPostgresContractsMarketScans(t *testing.T) {
	p := timerPostgres(t, "marketscans")
	marketScanContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_market_scans SET observed_at=now()"); err == nil {
		t.Fatal("a stored scan was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_market_scans"); err == nil {
		t.Fatal("a stored scan was deleted")
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO mantik_market_scans VALUES('2026-12-14',now(),'{"session_date":"2026-12-15"}')`); err == nil {
		t.Fatal("a scan was stored under another session")
	}
}

func testScan(date string, at time.Time, rose float64) marketscan.Scan {
	ratio := 5.0
	row := marketscan.Row{AssetID: "asset-a", Symbol: "AAA", Open: "11", Close: "11.4", PreviousClose: "10", MovePercent: rose, GapPercent: 10, Volume: 5000, VolumeRatio: &ratio, NewHigh: true, Reason: "It rose 14.0%."}
	return marketscan.Scan{Version: marketscan.Version, SessionDate: date, ObservedAt: at, ReferenceObservedAt: at.Add(-time.Minute), Config: marketscan.DefaultConfig(),
		Counts: marketscan.Counts{Listed: 3, Priced: 2, Liquid: 1, Ranked: 1, NewHighs: 1, Requests: 7}, Picks: []marketscan.Row{row}, Movers: []marketscan.Row{row}, Volume: []marketscan.Row{row},
		Gaps: []marketscan.Row{row}, NewHighs: []marketscan.Row{row}, NewLows: []marketscan.Row{}}
}

func marketScanContracts(t *testing.T, s marketScanBackend) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.LatestMarketScan(ctx); !errors.Is(err, ErrMarketScanNotFound) {
		t.Fatal(err)
	}
	if list, err := s.MarketScans(ctx, 10); err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	at := time.Date(2026, 12, 10, 21, 31, 2, 123456789, time.UTC)
	first := testScan("2026-12-10", at, 14)
	stored, created, err := s.RecordMarketScan(ctx, first)
	if err != nil || !created || !stored.ObservedAt.Equal(at.Truncate(time.Microsecond)) {
		t.Fatal(stored.ObservedAt, created, err)
	}
	// One scan per session: a second scan of the session changes nothing.
	again, created, err := s.RecordMarketScan(ctx, testScan("2026-12-10", at.Add(time.Hour), 3))
	if err != nil || created || again.Picks[0].MovePercent != 14 || !again.ObservedAt.Equal(stored.ObservedAt) {
		t.Fatal(again, created, err)
	}
	if _, _, err := s.RecordMarketScan(ctx, testScan("2026-12-11", at.Add(24*time.Hour), 2)); err != nil {
		t.Fatal(err)
	}
	latest, err := s.LatestMarketScan(ctx)
	if err != nil || latest.SessionDate != "2026-12-11" {
		t.Fatal(latest.SessionDate, err)
	}
	read, err := s.MarketScan(ctx, "2026-12-10")
	want, _ := json.Marshal(stored)
	got, _ := json.Marshal(read)
	if err != nil || string(got) != string(want) || *read.Volume[0].VolumeRatio != 5 {
		t.Fatalf("%s\n%s\n%v", got, want, err)
	}
	if _, err := s.MarketScan(ctx, "2026-12-09"); !errors.Is(err, ErrMarketScanNotFound) {
		t.Fatal(err)
	}
	list, err := s.MarketScans(ctx, 10)
	if err != nil || len(list) != 2 || list[0].SessionDate != "2026-12-11" || list[1].Counts.Requests != 7 || !list[1].ObservedAt.Equal(stored.ObservedAt) {
		t.Fatal(list, err)
	}
	if list, err = s.MarketScans(ctx, 1); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	bad := testScan("2026-12-12", at, 1)
	bad.Picks[0].Symbol = "aaa"
	for name, err := range map[string]error{
		"date":    func() error { _, err := s.MarketScan(ctx, "2026-12-1"); return err }(),
		"limit":   func() error { _, err := s.MarketScans(ctx, 0); return err }(),
		"invalid": func() error { _, _, err := s.RecordMarketScan(ctx, bad); return err }(),
	} {
		if !errors.Is(err, marketscan.ErrInvalid) {
			t.Error(name, err)
		}
	}

	// Spans come from the stored bars, whatever their revisions.
	bar := func(asset, date, price string, at time.Time) DailyBar {
		return DailyBar{AssetID: asset, Symbol: "AAA", Date: date, Open: price, High: price, Low: price, Close: price, VWAP: price, Volume: 1, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at}
	}
	if _, err := s.RecordDailyBars(ctx, []DailyBar{bar("asset-a", "2026-12-08", "10", at), bar("asset-a", "2026-12-10", "11", at), bar("asset-b", "2026-12-09", "5", at)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordDailyBars(ctx, []DailyBar{bar("asset-a", "2026-12-10", "12", at.Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	spans, err := s.DailyBarSpans(ctx, []string{"asset-a", "asset-b", "asset-none"})
	if err != nil || len(spans) != 2 || spans["asset-a"] != (DailyBarSpan{"2026-12-08", "2026-12-10"}) || spans["asset-b"] != (DailyBarSpan{"2026-12-09", "2026-12-09"}) {
		t.Fatal(spans, err)
	}
	if _, err := s.DailyBarSpans(ctx, []string{""}); !errors.Is(err, ErrInvalidDailyBar) {
		t.Fatal(err)
	}
}
