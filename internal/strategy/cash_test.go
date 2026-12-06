package strategy

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
)

// All rates below are synthetic.

// cashSource serves a fixed series whatever the clock, so Build's own checks
// are what the tests exercise.
type cashSource struct {
	memorySource
	cash  marketdata.CashRates
	reads int
}

func (s *cashSource) CashRates(context.Context, time.Time) (marketdata.CashRates, error) {
	s.reads++
	return s.cash, nil
}

func TestCashRateKindIsDeclarable(t *testing.T) {
	s := spec
	s.Data = []string{KindDailyBars, KindCashRates}
	if s.Validate() != nil {
		t.Fatal("cash-rate kind refused")
	}
}

func TestCashViewLoadsOnlyWhenDeclaredAndCopiesRates(t *testing.T) {
	ctx := context.Background()
	at := day(7, 22)
	src := &cashSource{memorySource: memorySource{store(t)}, cash: marketdata.CashRates{Series: "SYNTH", Rule: "synthetic-rule", Rates: []marketdata.CashRate{
		{Date: "2026-01-05", Percent: "4.1", KnownAt: day(6, 21)},
		{Date: "2026-01-06", Percent: "4.2", KnownAt: day(7, 21)},
	}}}
	v, err := Build(ctx, spec, src, at, []string{"asset-spy"}, Book{})
	if _, ok := v.CashRates(); err != nil || ok || src.reads != 0 {
		t.Fatal("undeclared cash rates loaded", err)
	}
	s := spec
	s.Data = []string{KindDailyBars, KindCashRates}
	if v, err = Build(ctx, s, src, at, []string{"asset-spy"}, Book{}); err != nil {
		t.Fatal(err)
	}
	c, ok := v.CashRates()
	if !ok || c.Series != "SYNTH" || c.Rule != "synthetic-rule" || len(c.Rates) != 2 {
		t.Fatal(c, ok)
	}
	c.Rates[0].Percent = "edited"
	src.cash.Rates[1].Percent = "edited"
	if again, _ := v.CashRates(); again.Rates[0].Percent != "4.1" || again.Rates[1].Percent != "4.2" {
		t.Fatal("mutable cash rates")
	}

	// Build refuses a source that cannot serve rates, a rate whose clock is
	// after the decision or missing, rates out of date order and a series
	// without a name or rule.
	if _, err := Build(ctx, s, memorySource{store(t)}, at, []string{"asset-spy"}, Book{}); err == nil {
		t.Error("built without a cash-rate-capable source")
	}
	for name, c := range map[string]marketdata.CashRates{
		"future":   {Series: "SYNTH", Rule: "r", Rates: []marketdata.CashRate{{Date: "2026-01-06", Percent: "4.2", KnownAt: at.Add(time.Second)}}},
		"no clock": {Series: "SYNTH", Rule: "r", Rates: []marketdata.CashRate{{Date: "2026-01-06", Percent: "4.2"}}},
		"order":    {Series: "SYNTH", Rule: "r", Rates: []marketdata.CashRate{{Date: "2026-01-06", Percent: "4.2", KnownAt: day(7, 21)}, {Date: "2026-01-05", Percent: "4.1", KnownAt: day(6, 21)}}},
		"no rule":  {Series: "SYNTH", Rates: []marketdata.CashRate{}},
	} {
		_, err := Build(ctx, s, &cashSource{memorySource: memorySource{store(t)}, cash: c}, at, []string{"asset-spy"}, Book{})
		if err == nil || (name == "future" || name == "no clock") != errors.Is(err, ErrFutureData) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
