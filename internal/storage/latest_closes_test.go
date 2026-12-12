package storage

import (
	"context"
	"reflect"
	"testing"
	"time"
)

type latestCloseBackend interface {
	dailyBarBackend
	LatestCloseStore
}

func TestMemoryLatestDailyCloses(t *testing.T) { latestCloseContracts(t, NewMemory()) }

func TestPostgresContractsLatestDailyCloses(t *testing.T) {
	latestCloseContracts(t, timerPostgres(t, "latestcloses"))
}

func latestCloseContracts(t *testing.T, s latestCloseBackend) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC)
	if got, err := s.LatestDailyCloses(ctx, at); err != nil || got == nil || len(got) != 0 {
		t.Fatal("an empty store listed closes", got, err)
	}
	bar := func(asset, symbol, date, closePrice string, available time.Time) DailyBar {
		return DailyBar{AssetID: asset, Symbol: symbol, Date: date, Open: "1", High: "100", Low: "1", Close: closePrice, VWAP: "2", Volume: 1000, TradeCount: 10, PublishedAt: available, ObservedAt: available, AvailableAt: available}
	}
	early := at.Add(-time.Hour)
	if _, err := s.RecordDailyBars(ctx, []DailyBar{
		bar("asset-b", "BBB", "2026-12-10", "20", early), bar("asset-b", "BBB", "2026-12-11", "21.50", early),
		bar("asset-a", "AAA", "2026-12-11", "5", early),               // no earlier bar
		bar("asset-old", "OLD", "2026-11-27", "3", early),             // 14 days before the newest session
		bar("asset-new", "NEW", "2026-12-12", "9", at.Add(time.Hour)), // not yet available
	}); err != nil {
		t.Fatal(err)
	}
	// A correction available after the reader's time is not read.
	if _, err := s.RecordDailyBars(ctx, []DailyBar{bar("asset-b", "BBB", "2026-12-11", "22", at.Add(time.Minute))}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestDailyCloses(ctx, at)
	want := []LatestClose{
		{AssetID: "asset-a", Symbol: "AAA", Date: "2026-12-11", Close: "5", Volume: 1000},
		{AssetID: "asset-b", Symbol: "BBB", Date: "2026-12-11", Close: "21.5", Volume: 1000, PreviousDate: "2026-12-10", PreviousClose: "20"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("closes at %s: %+v %v", at, got, err)
	}
	// Later, the correction and the new session are read, and the window
	// moves with the newest session.
	got, err = s.LatestDailyCloses(ctx, at.Add(2*time.Hour))
	if err != nil || len(got) != 3 || got[1].Close != "22" || got[2].Symbol != "NEW" || got[2].PreviousDate != "" {
		t.Fatalf("closes later: %+v %v", got, err)
	}
}
