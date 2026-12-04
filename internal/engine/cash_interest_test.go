package engine

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

// flat never invests.
type flat struct{}

func (flat) Spec() strategy.Spec { return allIn{}.Spec() }
func (flat) Decide(strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{}}, nil
}

// syntheticRate is 3.6% a year, so one calendar day accrues exactly 0.0001.
func syntheticRate(percent string) *marketdata.CashRates {
	known := time.Date(2026, 1, 2, 22, 0, 0, 0, time.UTC)
	return &marketdata.CashRates{Series: "DTB3", Rule: marketdata.FREDDTB3SecondWeekday, Rates: []marketdata.CashRate{{Date: "2025-12-31", Percent: percent, KnownAt: known}}}
}

func TestIdleCashEarnsTheKnownRate(t *testing.T) {
	cfg := config(newSource(t, prices), flat{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"})
	cfg.CashRates = syntheticRate("3.6")
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != Version || r.CashRate != "DTB3/"+marketdata.FREDDTB3SecondWeekday || r.Days[0].Interest != "" {
		t.Fatal(r.Version, r.CashRate, r.Days[0])
	}
	for _, d := range r.Days[1:] {
		got, _ := new(big.Rat).SetString(d.Return)
		if got.Cmp(big.NewRat(1, 10000)) != 0 || d.Interest == "" {
			t.Fatal("a flat book must earn exactly the cash rate", d)
		}
	}
	// The same rate drives the gate's cash reference, so a flat book has no excess.
	dates := []string{}
	returns := []string{}
	for _, d := range r.Days {
		dates, returns = append(dates, d.Date), append(returns, d.Return)
	}
	excess, err := cfg.CashRates.ExcessReturns(dates, returns, DecisionClock)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range excess {
		if e.Sign() != 0 {
			t.Fatal("flat book shows excess", dates[i], e)
		}
	}
}

func TestZeroRateMatchesARunWithoutRates(t *testing.T) {
	cfg := config(newSource(t, prices), once{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"})
	plain, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CashRates = syntheticRate("0")
	zero, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CashRates = syntheticRate("3.6")
	paid, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range plain.Days {
		if plain.Days[i].Interest != "" || zero.Days[i].Equity != plain.Days[i].Equity || zero.Days[i].Return != plain.Days[i].Return {
			t.Fatal("a zero rate changed the book", plain.Days[i], zero.Days[i])
		}
	}
	// Half the book is invested from 6 January, so later interest is on the
	// remaining settled cash only and the last equity is higher than without it.
	rat := func(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }
	last := len(paid.Days) - 1
	if paid.Days[1].Interest != "0.1" || paid.Days[2].Interest == "" || rat(paid.Days[2].Interest).Cmp(rat(paid.Days[1].Interest)) >= 0 || rat(paid.Days[last].Equity).Cmp(rat(plain.Days[last].Equity)) <= 0 {
		t.Fatal(paid.Days[1].Interest, paid.Days[2].Interest, paid.Days[last].Equity, plain.Days[last].Equity)
	}
}

func TestARunRefusesWhenNoRateIsKnown(t *testing.T) {
	cfg := config(newSource(t, prices), flat{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"})
	cfg.CashRates = syntheticRate("3.6")
	cfg.CashRates.Rates[0].KnownAt = time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)
	if _, err := Run(context.Background(), cfg); !errors.Is(err, marketdata.ErrCashRate) {
		t.Fatal("run used a rate before it was known", err)
	}
}
