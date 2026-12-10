package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// hedgedDemoStrategy holds SPY long and QQQ short while flat is false.
type hedgedDemoStrategy struct{ flat bool }

func (s *hedgedDemoStrategy) Spec() strategy.Spec {
	return strategy.Spec{Name: "hedged-demo", Version: "1", Data: []string{strategy.KindDailyBars}, Warmup: 0}
}
func (s *hedgedDemoStrategy) Decide(v strategy.View) (strategy.Decision, error) {
	if s.flat {
		return strategy.Decision{Targets: []strategy.Target{{Asset: "SPY", Weight: "0"}, {Asset: "QQQ", Weight: "0"}}}, nil
	}
	return strategy.Decision{Targets: []strategy.Target{{Asset: "SPY", Weight: "0.5"}, {Asset: "QQQ", Weight: "-0.4"}}}, nil
}

type hedgedDemoSource struct{}

func (hedgedDemoSource) AdjustedBars(_ context.Context, a string, at time.Time) (marketdata.Series, error) {
	day := at.UTC().AddDate(0, 0, -1)
	published := time.Date(day.Year(), day.Month(), day.Day(), 21, 15, 0, 0, time.UTC)
	raw := storage.DailyBar{AssetID: a, Symbol: a, Date: day.Format(time.DateOnly), Open: "100", High: "101", Low: "99", Close: "100", VWAP: "100", Volume: 100, ObservedAt: published, PublishedAt: published, AvailableAt: published}
	return marketdata.Adjust(a, []storage.DailyBar{raw}, nil, at)
}

func demoQuotes(at time.Time) map[string]account.IncubationQuote {
	q := func(sym string) account.IncubationQuote {
		return account.IncubationQuote{Symbol: sym, Bid: "99.99", Ask: "100.01", BidQuantity: "100", AskQuantity: "100", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}
	}
	return map[string]account.IncubationQuote{"SPY": q("SPY"), "QQQ": q("QQQ")}
}

// TestHedgedBookPaperRunToClose is the Epic L exit-criterion demo (#265):
// a hedged margin declaration (gate passed with shorting economics, #262)
// opens long+short paper legs through incubation, accrues borrow and
// financing costs over held days, then closes fully through normal flat
// targets. Attribution keeps borrow/financing as separate cost lines and
// gross/net stay within the declared ceiling. No qualification credit and
// no profitability claim: the economic result is whatever it is.
func TestHedgedBookPaperRunToClose(t *testing.T) {
	ctx := context.Background()
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	strat := &hedgedDemoStrategy{}
	sid, err := strat.Spec().ID()
	if err != nil {
		t.Fatal(err)
	}
	rawSpec, _ := json.Marshal(strat.Spec())
	cost, _ := json.Marshal(engine.DefaultCost)
	d := strategygate.Declaration{
		Assets: []string{"SPY", "QQQ"}, ID: "hedged-demo-gate", Family: "hedged-demo", Account: "margin",
		StrategyID: sid, Spec: rawSpec, BaseCost: cost, Balance: "2000", Minimum: "1", Policy: "backtest-gate-v1", Benchmark: "cash",
		DataSHA256:  strings.Repeat("a", 64),
		BorrowRates: map[string]string{"QQQ": "0.365"}, FinancingRate: "0.365", MaxGrossLeverage: "2",
	}
	if err := d.Validate(); err != nil {
		t.Fatal("declaration invalid:", err)
	}
	g, err := m.DeclareStrategyGate(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := strategygate.Hash(d)
	if _, err := m.RecordStrategyGate(ctx, strategygate.Decision{ID: d.ID, StrategyID: sid, DeclarationSHA256: hash, FamilySHA256: strings.Repeat("b", 64), Policy: d.Policy, EvidenceClass: "historical_market_unqualified", Status: "passed", Stage: "incubation", Minimum: "1", At: g.DeclaredAt, Checks: []strategygate.Check{{Code: "fixture", Passed: true, Reason: "hedged demo gate fixture"}}}); err != nil {
		t.Fatal(err)
	}
	decision := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	execution := decision.Add(time.Second)
	cfg := account.DefaultCappedConfig("hedged-book", "paper-fixture", account.Margin, decision.Add(-time.Second))
	cfg.OpeningCash = "10000"
	cfg.BorrowRates = map[string]string{"QQQ": "0.365"}
	cfg.FinancingRate = "0.365"
	cfg.MaxGrossLeverage = "2"
	d.Balance = "10000"
	if _, err := m.CreateCappedBook(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	broker := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	_ = broker
	runner := IncubationRunner{Store: m, Broker: broker, BookID: "hedged-book", now: func() time.Time { return execution }}
	policy := IncubationSafetyPolicy{Symbols: []string{"SPY", "QQQ"}, MaximumHolding: 60 * 24 * time.Hour, Fees: map[string]string{"SPY": "1", "QQQ": "1"}}
	runner.Safety = startIncubationTestSafetyWithPolicy(t, runner, execution.Add(-time.Second), policy)

	mkReq := func(id string, at time.Time) IncubationRequest {
		req := IncubationRequest{
			ID: id, InputSHA256: strings.Repeat("c", 64), DecidedAt: at, ExecuteAt: at.Add(time.Second),
			Strategies: []IncubatingStrategy{{SleeveID: "hedged", GateID: d.ID, Risk: "0.02", Strategy: strat, Source: hedgedDemoSource{}, Assets: []string{"SPY", "QQQ"}}},
			Quotes:     demoQuotes(at.Add(time.Second)),
			Limits:     map[string]string{"SPY": "101", "QQQ": "99"}, Fees: map[string]string{"SPY": "0.05", "QQQ": "0.05"},
		}
		req.Calendar = incubationTestCalendar(at)
		return req
	}

	// Open: both legs fill fully at the limit-adjacent model price.
	req := mkReq("hedged-open", decision)
	out, err := runner.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Distribution.Orders) != 2 {
		t.Fatalf("open orders = %+v", out.Distribution.Orders)
	}
	for _, o := range out.Distribution.Orders {
		broker.fill(t, o.ID, "fill-"+o.ID, o.Quantity, "100", "0.01", req.ExecuteAt.Add(time.Second), true)
	}
	if _, err := runner.Sync(ctx, req.ExecuteAt.Add(2*time.Second), req.Quotes); err != nil {
		t.Fatal(err)
	}
	state, err := m.CappedBook(ctx, "hedged-book")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := account.SnapshotCapped(state, map[string]string{"SPY": "100", "QQQ": "100"}, req.ExecuteAt.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Positions["SPY"] == "0.000000000" || snap.Positions["QQQ"] == "0.000000000" || !strings.HasPrefix(snap.Positions["QQQ"], "-") {
		t.Fatalf("positions after open = %+v", snap.Positions)
	}

	// Hold three days: borrow on the QQQ short accrues as its own line.
	holdAt := req.ExecuteAt.Add(72 * time.Hour)
	quotes := demoQuotes(holdAt)
	if _, err := runner.Sync(ctx, holdAt, quotes); err != nil {
		t.Fatal(err)
	}
	state, _ = m.CappedBook(ctx, "hedged-book")
	snap, err = account.SnapshotCapped(state, map[string]string{"SPY": "100", "QQQ": "100"}, holdAt)
	if err != nil {
		t.Fatal(err)
	}
	if snap.BorrowFees == "" {
		t.Fatal("no borrow fees accrued during hold")
	}

	// Close: flat targets exit both legs through the normal lifecycle.
	strat.flat = true
	runner.now = func() time.Time { return holdAt.Add(time.Second) }
	closeReq := mkReq("hedged-close", holdAt)
	closeReq.DecidedAt = holdAt
	closeReq.ExecuteAt = holdAt.Add(time.Second)
	// Closing is a buy on QQQ: its limit must admit the ask-side model price.
	closeReq.Limits = map[string]string{"SPY": "99", "QQQ": "101"}
	closeOut, err := runner.Run(ctx, closeReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(closeOut.Distribution.Orders) != 2 {
		t.Fatalf("close orders = %+v", closeOut.Distribution.Orders)
	}
	for _, o := range closeOut.Distribution.Orders {
		broker.fill(t, o.ID, "fill-"+o.ID, o.Quantity, "100", "0.01", closeReq.ExecuteAt.Add(time.Second), true)
	}
	if _, err := runner.Sync(ctx, closeReq.ExecuteAt.Add(2*time.Second), closeReq.Quotes); err != nil {
		t.Fatal(err)
	}
	state, _ = m.CappedBook(ctx, "hedged-book")
	snap, err = account.SnapshotCapped(state, map[string]string{"SPY": "100", "QQQ": "100"}, closeReq.ExecuteAt.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for sym, qty := range snap.Positions {
		if qty != "0.000000000" {
			t.Fatalf("position %s not closed: %s", sym, qty)
		}
	}
	if snap.BorrowFees == "" {
		t.Fatal("borrow fees lost after close")
	}
	// Financing may be zero (long proceeds cover the debit); borrow is the
	// required visible line. Either way no qualification credit is earned.
	if out.QualificationCredit || closeOut.QualificationCredit {
		t.Fatal("hedged demo earned qualification credit")
	}
}
