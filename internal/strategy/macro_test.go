package strategy

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// macroSource serves one synthetic vintage as the one known at any clock.
type macroSource struct {
	memorySource
	vintage marketdata.RTDSMVintage
	reads   int
}

func (s *macroSource) MacroVintage(context.Context, string, time.Time) (marketdata.RTDSMVintage, error) {
	s.reads++
	return s.vintage, nil
}

func TestRTDSMKindsAreDeclarableAndOnlyForAcceptedSeries(t *testing.T) {
	for series := range storage.RTDSMSeries {
		kind, ok := KindRTDSM(series)
		s := spec
		s.Data = []string{KindDailyBars, kind}
		if !ok || s.Validate() != nil {
			t.Error(series, kind)
		}
	}
	if _, ok := KindRTDSM("DTB3"); ok {
		t.Error("kind for an unaccepted series")
	}
}

func TestMacroViewLoadsOnlyDeclaredSeriesAndCopiesObservations(t *testing.T) {
	ctx := context.Background()
	at := day(7, 22) // vintage 2025-12 is known from 2026-01-02
	clock, _ := marketdata.RTDSMVintageClock("2025-12")
	src := &macroSource{memorySource: memorySource{store(t)}, vintage: marketdata.RTDSMVintage{Series: "IPT", Rule: marketdata.RTDSMMonthlyVintage, Vintage: "2025-12", KnownAt: clock, ResponseSHA256: "synthetic", Observations: []marketdata.RTDSMObservation{{Month: "2025-10", Value: "101"}, {Month: "2025-11", Value: "102"}}}}
	v, err := Build(ctx, spec, src, at, []string{"asset-spy"}, Book{})
	if _, ok := v.MacroVintage("IPT"); err != nil || ok || src.reads != 0 {
		t.Fatal("undeclared vintage loaded", err)
	}
	s := spec
	kind, _ := KindRTDSM("IPT")
	s.Data = []string{KindDailyBars, kind}
	if v, err = Build(ctx, s, src, at, []string{"asset-spy"}, Book{}); err != nil {
		t.Fatal(err)
	}
	m, ok := v.MacroVintage("IPT")
	if !ok || len(m.Observations) != 2 {
		t.Fatal(m, ok)
	}
	m.Observations[0].Value = "edited"
	if again, _ := v.MacroVintage("IPT"); again.Observations[0].Value != "101" {
		t.Fatal("mutable vintage")
	}
	// Built before the vintage's clock, the same source is refused.
	if _, err := Build(ctx, s, src, clock.Add(-time.Second), []string{"asset-spy"}, Book{}); err == nil {
		t.Fatal("vintage served before its clock")
	}
}
