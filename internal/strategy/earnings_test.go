package strategy

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
)

// earningsSource serves a fixed set whatever the clock, so Build's own
// PIT checks are what the tests exercise.
type earningsSource struct {
	memorySource
	dates []marketdata.EarningDate
	reads int
}

func (s *earningsSource) EarningsDates(context.Context, string, time.Time) ([]marketdata.EarningDate, error) {
	s.reads++
	return s.dates, nil
}

func TestEarningsKindIsDeclarable(t *testing.T) {
	s := spec
	s.Data = []string{KindDailyBars, KindEarningsDates}
	if s.Validate() != nil {
		t.Fatal("earnings kind refused")
	}
}

func TestEarningsViewLoadsOnlyWhenDeclaredAndRefusesLookAhead(t *testing.T) {
	ctx := context.Background()
	at := day(7, 22)
	src := &earningsSource{memorySource: memorySource{store(t)}, dates: []marketdata.EarningDate{
		{AssetID: "asset-spy", Date: "2026-01-08", KnownAt: day(6, 21), SourceID: "synthetic"},
		{AssetID: "asset-spy", Date: "2026-04-08", KnownAt: day(7, 21), SourceID: "synthetic"},
	}}
	v, err := Build(ctx, spec, src, at, []string{"asset-spy"}, Book{})
	if err != nil || len(v.Earnings("asset-spy")) != 0 || src.reads != 0 {
		t.Fatal("undeclared earnings loaded", err)
	}
	s := spec
	s.Data = []string{KindDailyBars, KindEarningsDates}
	if v, err = Build(ctx, s, src, at, []string{"asset-spy"}, Book{}); err != nil {
		t.Fatal(err)
	}
	got := v.Earnings("asset-spy")
	if len(got) != 2 || got[0].Date != "2026-01-08" || got[1].Date != "2026-04-08" {
		t.Fatalf("earnings = %+v", got)
	}
	got[0].SourceID = "edited"
	if again := v.Earnings("asset-spy"); again[0].SourceID != "synthetic" {
		t.Fatal("mutable earnings")
	}

	// Build refuses a source without the capability, a date known after the
	// decision, a missing clock/source, and unordered dates.
	if _, err := Build(ctx, s, memorySource{store(t)}, at, []string{"asset-spy"}, Book{}); err == nil {
		t.Error("built without an earnings-capable source")
	}
	for name, dates := range map[string][]marketdata.EarningDate{
		"future":      {{AssetID: "asset-spy", Date: "2026-01-08", KnownAt: at.Add(time.Second), SourceID: "s"}},
		"no clock":    {{AssetID: "asset-spy", Date: "2026-01-08", SourceID: "s"}},
		"no source":   {{AssetID: "asset-spy", Date: "2026-01-08", KnownAt: day(7, 21)}},
		"order":       {{AssetID: "asset-spy", Date: "2026-04-08", KnownAt: day(6, 21), SourceID: "s"}, {AssetID: "asset-spy", Date: "2026-01-08", KnownAt: day(7, 21), SourceID: "s"}},
		"wrong asset": {{AssetID: "asset-qqq", Date: "2026-01-08", KnownAt: day(7, 21), SourceID: "s"}},
	} {
		bad := &earningsSource{memorySource: memorySource{store(t)}, dates: dates}
		if _, err := Build(ctx, s, bad, at, []string{"asset-spy"}, Book{}); err == nil {
			t.Errorf("%s: look-ahead or malformed earnings built", name)
		} else if name == "future" && !errors.Is(err, ErrFutureData) {
			t.Errorf("future: err = %v, want ErrFutureData", err)
		}
	}
}
