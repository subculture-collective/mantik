package portfolio

import (
	"math"
	"testing"
)

func managedRiskPolicy() RiskPolicy {
	return RiskPolicy{
		ReserveBPS: 2000, StockBPS: 7000, KalshiBPS: 3000,
		StockPositionBPS: 500, KalshiPositionBPS: 200,
		TradeRiskBPS: 100, DailyLossBPS: 300, DrawdownBPS: 1000,
	}
}

func TestEvaluateRiskSizing(t *testing.T) {
	p := managedRiskPolicy()
	in := RiskInput{EquityMicros: 99_000_001, DayOpeningMicros: 100_000_000, HighWaterMicros: 105_000_000, OpenRiskMicros: 500_000}
	want := RiskLimits{
		ReserveMicros: 19_800_001, StockMicros: 69_300_000, KalshiMicros: 29_700_000,
		StockPositionMicros: 4_950_000, KalshiPositionMicros: 1_980_000,
		TradeRiskMicros: 990_000, RemainingRiskMicros: 1_500_001,
		DailyLossMicros: 999_999, DrawdownMicros: 5_999_999,
	}
	got, err := EvaluateRisk(p, in)
	if err != nil || got != want {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
}

func TestEvaluateRiskHeadroom(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		in                               RiskInput
		loss, drawdown, remaining, trade int64
		reason                           string
	}{
		{"gain does not expand daily budget", RiskInput{11_000, 10_000, 11_000, 0}, 0, 0, 300, 110, ""},
		{"drawdown binds", RiskInput{9_950, 10_000, 11_000, 49}, 50, 1050, 1, 1, ""},
		{"open risk consumes drawdown", RiskInput{9_950, 10_000, 11_000, 50}, 50, 1050, 0, 0, "open_risk_limit"},
		{"open risk exceeds daily room", RiskInput{9_999, 10_000, 10_000, math.MaxInt64}, 1, 1, 0, 0, "open_risk_limit"},
		{"daily boundary", RiskInput{9_700, 10_000, 10_000, 0}, 300, 300, 0, 0, "daily_loss_limit"},
		{"daily breach", RiskInput{9_699, 10_000, 10_000, 0}, 301, 301, 0, 0, "daily_loss_limit"},
		{"drawdown boundary", RiskInput{9_900, 10_000, 11_000, 0}, 100, 1100, 0, 0, "drawdown_limit"},
		{"drawdown breach", RiskInput{9_899, 10_000, 11_000, 0}, 101, 1101, 0, 0, "drawdown_limit"},
		{"both breached", RiskInput{1, math.MaxInt64, math.MaxInt64, math.MaxInt64}, math.MaxInt64 - 1, math.MaxInt64 - 1, 0, 0, "daily_loss_limit"},
		{"sub-micro trade", RiskInput{99, 99, 99, 0}, 0, 0, 0, 0, "insufficient_capital"},
		{"first micro", RiskInput{100, 100, 100, 0}, 0, 0, 3, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluateRisk(managedRiskPolicy(), tc.in)
			if err != nil || got.Reason != tc.reason || got.DailyLossMicros != tc.loss || got.DrawdownMicros != tc.drawdown ||
				got.RemainingRiskMicros != tc.remaining || got.TradeRiskMicros != tc.trade {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestEvaluateRiskLargeAndSmallBalances(t *testing.T) {
	p := managedRiskPolicy()
	p.StockBPS, p.StockPositionBPS = 10_000, 10_000
	p.KalshiBPS, p.KalshiPositionBPS = 0, 0
	in := RiskInput{math.MaxInt64, math.MaxInt64, math.MaxInt64, 0}
	got, err := EvaluateRisk(p, in)
	if err != nil || got.Reason != "" || got.ReserveMicros != 1_844_674_407_370_955_162 ||
		got.StockMicros != math.MaxInt64-got.ReserveMicros || got.StockPositionMicros != got.StockMicros ||
		got.KalshiMicros != 0 || got.KalshiPositionMicros != 0 || got.TradeRiskMicros != math.MaxInt64/100 ||
		got.RemainingRiskMicros != 276_701_161_105_643_274 {
		t.Fatalf("large balance: %+v, %v", got, err)
	}
	got, err = EvaluateRisk(p, RiskInput{1, 1, 1, 0})
	if err != nil || got.Reason == "" || got.ReserveMicros != 1 || got.StockMicros != 0 ||
		got.TradeRiskMicros != 0 || got.RemainingRiskMicros != 0 {
		t.Fatalf("one micro: %+v, %v", got, err)
	}
}

func TestEvaluateRiskRejectsInvalidEvidence(t *testing.T) {
	for _, in := range []RiskInput{
		{0, 1, 1, 0}, {-1, 1, 1, 0}, {1, 0, 1, 0}, {1, 1, 0, 0},
		{2, 1, 1, 0}, {1, 2, 1, 0}, {1, 1, 1, -1},
	} {
		if got, err := EvaluateRisk(managedRiskPolicy(), in); err == nil || got != (RiskLimits{}) {
			t.Fatalf("input %+v produced %+v, %v", in, got, err)
		}
	}
}

func TestEvaluateRiskRejectsInvalidPolicy(t *testing.T) {
	for _, change := range []func(*RiskPolicy){
		func(p *RiskPolicy) { p.ReserveBPS = -1 },
		func(p *RiskPolicy) { p.StockBPS = math.MaxInt64 },
		func(p *RiskPolicy) { p.KalshiBPS = -1 },
		func(p *RiskPolicy) { p.StockPositionBPS = 10_001 },
		func(p *RiskPolicy) { p.KalshiPositionBPS = -1 },
		func(p *RiskPolicy) { p.TradeRiskBPS = 0 },
		func(p *RiskPolicy) { p.DailyLossBPS = 0 },
		func(p *RiskPolicy) { p.DrawdownBPS = 0 },
	} {
		p := managedRiskPolicy()
		change(&p)
		if got, err := EvaluateRisk(p, RiskInput{10_000, 10_000, 10_000, 0}); err == nil || got != (RiskLimits{}) {
			t.Fatalf("policy %+v produced %+v, %v", p, got, err)
		}
	}
}
