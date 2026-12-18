package service

import (
	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"reflect"
	"testing"
	"time"
)

func managedFixture() *ManagedPolicy {
	return &ManagedPolicy{Capital: portfolio.CapitalPolicy{Mode: portfolio.CapitalSimulated, StartingMicros: 1_000_000_000}, Framework: account.CashSettlement,
		Risk: portfolio.RiskPolicy{ReserveBPS: 2000, StockBPS: 7000, KalshiBPS: 1000, StockPositionBPS: 500, KalshiPositionBPS: 100, TradeRiskBPS: 50, DailyLossBPS: 200, DrawdownBPS: 1000}}
}

func TestManagedBooksAndBroker(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	books := storage.PositionBook{Stock: stockBook(t, at), Kalshi: kalshiCapitalLog(t, at, false)}
	p := managedFixture()
	b := portfolio.Budget{Currency: "USD", MaxAge: time.Minute, StockLimitMicros: 75_000_000, KalshiLimitMicros: 25_000_000}
	s := PortfolioSchedule{Managed: p, Binding: PortfolioBinding{BrokerAccountID: "stock-account", Budget: b, KalshiSleeveID: "promoted"}, Policy: portfolio.Policy{Budget: b, Strategies: map[string]int64{"s": 5_000_000}, RemainingRiskMicros: 10_000_000}, Sizing: &PortfolioSizing{EquityBPS: 100, CashBPS: 10000, StrategyBPS: 10000, InstrumentBPS: 10000, StockGroup: "stock", StockStrategies: []string{"s"}}}
	a := alpaca.PaperAccountStatus{AccountID: "stock-account", Status: "ACTIVE", ReadAt: at, Equity: "100000", Cash: "99990", BuyingPower: "199980", Multiplier: "2", NonMarginableBuyingPower: "99990"}
	policy, m, err := managedLimits(s, a, books, BrokerControls{}, at, at, 1)
	if err != nil || m.view.BrokerEquity != "$100000.00" || m.view.ManagedEquity != "$1000.00" || policy.Entry.TradeMicros != 5_000_000 || policy.Groups["stock"] != 75_000_000 || policy.Entry.StockReason != "" {
		t.Fatal(err, m.view, policy.Entry)
	}
	w := &PortfolioRuntime{schedule: s, managed: &m, status: PortfolioStatus{Review: "healthy", Protection: "healthy", Entry: "idle"}}
	r := PortfolioReadback{Capital: &portfolio.Snapshot{UncommittedMicros: 100_000_000, Stocks: portfolio.VenueCapital{PendingMicros: 1_000_000, DeployedMicros: 11_000_000}}, Stocks: PortfolioSource{Version: books.Stock.Version}, Kalshi: PortfolioSource{Version: books.Kalshi.Version}}
	if v := w.managedOverview(r, at, 10_000_000); v.RemainingRisk != "$8.00" || v.Pending != "$1.00" {
		t.Fatal(v)
	}
	if v := w.managedOverview(r, at.Add(2*time.Minute), 10_000_000); v.ManagedEquity != "" || v.Reason == "" {
		t.Fatal("stale", v)
	}
	if v := w.managedOverview(r, at, 2_000_000); v.TradeRisk != "$2.00" || v.RemainingRisk != "$2.00" {
		t.Fatal(v)
	}
	if v := w.managedOverview(r, at, 0); v.RemainingRisk != "$0.00" || v.Reason != "The session spending limit has been reached." {
		t.Fatal(v)
	}
	if v := w.managedOverview(r, at, -1); v.RemainingRisk != "" || v.TradeRisk != "" {
		t.Fatal(v)
	}
	r.Stocks.Version++
	if v := w.managedOverview(r, at, 10_000_000); v.BrokerCash != "" {
		t.Fatal("changed books", v)
	}
	p.RequireBrokerSettlement = true
	if _, err := w.controls(s, at); err == nil {
		t.Fatal("missing evidence")
	}
	c := BrokerControls{AccountID: a.AccountID, ObservedAt: at, Settlement: &account.SettlementEvidence{BrokerAccountID: a.AccountID, ObservedAt: at, Source: "test", SettledMicros: 3_000_000}}
	w.SetBrokerControls(func() (BrokerControls, error) { return c, nil })
	if _, err = w.controls(s, at); err != nil {
		t.Fatal(err)
	}
	if _, err = w.controls(s, at.Add(time.Minute+time.Nanosecond)); err == nil {
		t.Fatal("stale controls")
	}
	policy, _, err = managedLimits(s, a, books, c, at, at, 1)
	if err != nil || policy.Entry.SettledMicros != 3_000_000 {
		t.Fatal(err, policy.Entry)
	}
	p.Capital = portfolio.CapitalPolicy{Mode: portfolio.CapitalCapped, CapMicros: 500_000_000, MaxAge: time.Minute}
	c.HighWaterMicros, c.DayOpeningMicros = 100_000_000_000, 100_000_000_000
	policy, m, err = managedLimits(s, a, books, c, at, at, 1)
	if err != nil || m.view.ManagedEquity != "$500.00" || policy.Entry.TradeMicros != 2_500_000 {
		t.Fatal(err, m.view)
	}
	p.Capital = portfolio.CapitalPolicy{Mode: portfolio.CapitalBroker, MaxAge: time.Minute}
	a.Equity = "98000"
	policy, m, err = managedLimits(s, a, books, c, at, at, 1)
	if err != nil || m.view.ManagedEquity != "$98000.00" || policy.Entry.Reason != "daily_loss_limit" || policy.Entry.RiskMicros != 0 {
		t.Fatal(err, m.view, policy.Entry)
	}
}

func TestManagedNewYorkLossReplay(t *testing.T) {
	at := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	results := []portfolio.AttributableResult{{ClosedAt: at.Add(-13 * time.Hour), NetMicros: 50}, {ClosedAt: at.Add(-time.Hour), NetMicros: -75}}
	got := simulatedRisk(1000, results, at)
	if !reflect.DeepEqual(got, portfolio.RiskInput{DayOpeningMicros: 1050, HighWaterMicros: 1050, EquityMicros: 975}) {
		t.Fatal(got)
	}
}
