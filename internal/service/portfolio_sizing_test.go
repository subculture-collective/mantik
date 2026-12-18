package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
)

func TestSizedPortfolioPolicy(t *testing.T) {
	at := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	p := portfolio.Policy{
		ID: "policy", ComparisonBasis: "net-edge-v1", RemainingRiskMicros: 1_000_000_000,
		Budget:     portfolio.Budget{ID: "budget", Currency: "USD", AuthorizedMicros: 1_000_000_000, StockLimitMicros: 500_000_000, KalshiLimitMicros: 400_000_000, MaxAge: time.Minute},
		Strategies: map[string]int64{"stock-v1": 400_000_000, "kalshi-v1": 300_000_000}, Groups: map[string]int64{"shared": 500_000_000},
		Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{
			{Venue: portfolio.Stocks, Symbol: "SPY"}:    {LimitMicros: 450_000_000, Groups: []string{"shared"}, EntryAllowed: true, Fractionable: true},
			{Venue: portfolio.Kalshi, Symbol: "KXTEST"}: {LimitMicros: 300_000_000, Groups: []string{"shared"}, EntryAllowed: true},
		},
	}
	effective := "80.00"
	a := alpaca.PaperAccountStatus{AccountID: "account", Status: "ACTIVE", Equity: "1000.00", Cash: "80.00", BuyingPower: "4000.00", NonMarginableBuyingPower: "80.00", EffectiveBuyingPower: &effective, Multiplier: "4", ReadAt: at}
	s := PortfolioSizing{EquityBPS: 2_000, CashBPS: 5_000, StrategyBPS: 5_000, InstrumentBPS: 2_500, StockGroup: "stock-cap", StockStrategies: []string{"stock-v1"}}
	got, err := SizedPortfolioPolicy(p, a, at, s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Budget.StockLimitMicros != p.Budget.StockLimitMicros || got.Groups["stock-cap"] != 40_000_000 || got.Strategies["stock-v1"] != 20_000_000 || got.Instruments[portfolio.Instrument{Venue: portfolio.Stocks, Symbol: "SPY"}].LimitMicros != 10_000_000 {
		t.Fatal(got)
	}
	if got.Budget.KalshiLimitMicros != p.Budget.KalshiLimitMicros || got.Strategies["kalshi-v1"] != p.Strategies["kalshi-v1"] || got.Groups["shared"] != p.Groups["shared"] || got.Instruments[portfolio.Instrument{Venue: portfolio.Kalshi, Symbol: "KXTEST"}].LimitMicros != p.Instruments[portfolio.Instrument{Venue: portfolio.Kalshi, Symbol: "KXTEST"}].LimitMicros {
		t.Fatal("stock account changed Kalshi limits", got)
	}
	if p.Budget.StockLimitMicros != 500_000_000 || p.Strategies["stock-v1"] != 400_000_000 || p.Instruments[portfolio.Instrument{Venue: portfolio.Stocks, Symbol: "SPY"}].LimitMicros != 450_000_000 {
		t.Fatal("changed owner policy", p)
	}
}

func TestSizedPortfolioPolicyRefusesUnsafeReadings(t *testing.T) {
	at := time.Now().UTC()
	p := portfolio.Policy{Budget: portfolio.Budget{MaxAge: time.Minute}}
	valid := PortfolioSizing{EquityBPS: 1, CashBPS: 1, StrategyBPS: 1, InstrumentBPS: 1, StockGroup: "stock"}
	for _, account := range []alpaca.PaperAccountStatus{{}, {AccountID: "account", Status: "ACTIVE", Equity: "100", Cash: "100", ReadAt: at.Add(time.Second)}, {AccountID: "account", Status: "ACTIVE", Equity: "100.0000001", Cash: "100", ReadAt: at}, {AccountID: "account", Status: "ACTIVE", Equity: "100", Cash: "-1", ReadAt: at}, {AccountID: "account", Status: "ACTIVE", Equity: "100", Cash: "100", Blocked: true, ReadAt: at}} {
		if _, err := SizedPortfolioPolicy(p, account, at, valid); err == nil {
			t.Fatal(account)
		}
	}
	if _, err := SizedPortfolioPolicy(p, alpaca.PaperAccountStatus{AccountID: "a", Status: "ACTIVE", Equity: "100", Cash: "100", ReadAt: at}, at, PortfolioSizing{EquityBPS: 1, CashBPS: 1, StrategyBPS: 1, InstrumentBPS: 1, StockGroup: "stock", StockStrategies: []string{"b", "a"}}); err == nil {
		t.Fatal("accepted unsorted strategy declaration")
	}
}
