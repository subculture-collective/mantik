package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func TestStockStressBuffers(t *testing.T) {
	const price = int64(100000000)
	bars := []modelBar{{close: price}, {open: price, high: price, low: price, close: price}, {open: price, high: price, low: price, close: price}}
	if stockStressBPS(bars) != 100 {
		t.Fatal("flat market must keep floor")
	}
	bars[1].high += 6_000_001
	if stockStressBPS(bars) != 301 {
		t.Fatal("range must round up")
	}
	bars[2].open -= 7_000_000
	bars[2].low = bars[2].open
	if stockStressBPS(bars) != 700 {
		t.Fatal("lost gap")
	}
	i := PortfolioInput{Screen: &ScreenEvidence{OrderCeilingMicros: 50_000_000, Model: PortfolioStockModel{StressBPS: 700, Config: PortfolioModelConfig{SpreadBPS: 5, FeeBPS: 2}}}, Quote: tp.Quote{BidMicros: 99_900_000, AskMicros: price}}
	i.Signal.Proposal.Plan.InvalidateAtMicros = 96_000_000
	if n := i.stockRisk(); n != 11_220_000 {
		t.Fatal("expected stop + gap + two spreads + exit fee", n)
	}
	i.Screen.Model.StressBPS = 10000
	if i.stockRisk() != price {
		t.Fatal("stress over full cost")
	}
	i.Screen.Model.StressBPS = 0
	if i.stockRisk() != 0 {
		t.Fatal("missing stress treated as valid")
	}
}
func TestRetainedStockRiskAcrossPartialExit(t *testing.T) {
	b := pr.Binding{StockNanos: 2000000000, StockRiskMicros: 3_000_000, StockFeeMicros: 1000, Allocation: "first"}
	b.Decision.Proposal.Opportunity.StrategyID = "strategy"
	b.Plan.Market.Instrument = "XYZ"
	at := time.Now().UTC()
	var events []account.BookCommand
	add := func(id, allocation, side, qty, filled string) {
		order := &account.BookOrder{ID: id, Symbol: "XYZ", Side: side, Quantity: qty, AllocationID: allocation, StrategyID: "strategy"}
		at = at.Add(time.Second)
		events = append(events, account.BookCommand{Kind: "reserve", Order: order}, account.BookCommand{Kind: "fill", Fill: &account.BookFill{At: at, OrderID: id, Symbol: "XYZ", Quantity: filled, Price: "20", Fee: "0", Side: side}})
	}
	add(b.EntryID(), "first", "buy", "2", "1")
	add("other", "second", "buy", "1", "1")
	add("reduce", "first", "sell", "0.5", "0.5")
	claims, _, err := stockClaims(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		c       *stockClaim
		pending bool
		want    int64
	}{
		{nil, false, 6_001_000}, {claims[0], true, 4_501_000}, {claims[0], false, 1_501_000}, {claims[1], false, 0},
	} {
		if got := retainedStockRisk(b, tc.c, tc.pending); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	if claims[1].open.RatString() != "1" {
		t.Fatal("sold another position's risk")
	}
}

func TestStockRiskRequiresProtectedStandingCashScreen(t *testing.T) {
	p := managedFixture()
	p.StockRisk, p.LossLimitsOnly = true, true
	s := PortfolioSchedule{Screen: &PortfolioScreen{}, Sizing: &PortfolioSizing{}, AutoDispatch: true, Protect: true, Reevaluate: true, Binding: PortfolioBinding{SharedParent: "paper"}}
	if !p.valid(s) {
		t.Fatal("approved screen rejected")
	}
	for _, change := range []func(*PortfolioSchedule, *ManagedPolicy){
		func(s *PortfolioSchedule, _ *ManagedPolicy) { s.Protect = false },
		func(s *PortfolioSchedule, _ *ManagedPolicy) { s.Reevaluate = false },
		func(s *PortfolioSchedule, _ *ManagedPolicy) { s.Binding.SharedParent = "" },
		func(s *PortfolioSchedule, _ *ManagedPolicy) { s.AutoDispatch = false },
		func(s *PortfolioSchedule, _ *ManagedPolicy) { s.Screen = nil },
		func(_ *PortfolioSchedule, p *ManagedPolicy) { p.Framework = account.UnleveragedMargin },
		func(_ *PortfolioSchedule, p *ManagedPolicy) { p.LossLimitsOnly = false },
		func(_ *PortfolioSchedule, p *ManagedPolicy) { p.Risk.TradeRiskBPS++ },
		func(_ *PortfolioSchedule, p *ManagedPolicy) { p.Risk.ReserveBPS-- },
		func(_ *PortfolioSchedule, p *ManagedPolicy) { p.Risk.StockPositionBPS++ },
	} {
		cfg, policy := s, *p
		change(&cfg, &policy)
		if policy.valid(cfg) {
			t.Fatal("accepted unprotected screen", cfg, policy)
		}
	}
}
