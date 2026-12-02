package account

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
)

func TestPreviewPortfolioBudgetsValuesMarginShort(t *testing.T) {
	at := time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC)
	s, err := NewCappedState(DefaultCappedConfig("budget-book", "paper", Margin, at))
	if err != nil {
		t.Fatal(err)
	}
	incumbent := allocation.Sleeve{ID: "incumbent", StrategyID: "strategy-" + strings.Repeat("a", 64), Stage: "incubation", Risk: "1", Minimum: "1"}
	req := allocation.RebalanceRequest{ID: "roster", At: at, Sleeves: []allocation.Sleeve{incumbent}, Targets: []allocation.SleeveTarget{{SleeveID: incumbent.ID, Decision: allocation.TargetDecision{HoldExposure: true}}}}
	order := BookOrder{ID: "short", SleeveID: incumbent.ID, StrategyID: incumbent.StrategyID, Symbol: "QQQ", Quantity: "0.1", Limit: "100", Fee: "0", Side: "sell", At: at}
	fill := BookFill{ID: "short-fill", OrderID: order.ID, VenueOrderID: "venue-short", Symbol: "QQQ", Quantity: "0.1", Price: "100", Fee: "0", Side: "sell", At: at, SourceSHA256: strings.Repeat("b", 64)}
	for _, command := range []BookCommand{
		{ID: req.ID, Kind: "rebalance", At: at, Rebalance: &req},
		{ID: "reserve-short", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"QQQ": "100"}},
		{ID: "bind-short", Kind: "bind", At: at, OrderID: order.ID, VenueOrderID: fill.VenueOrderID},
		{ID: fill.ID, Kind: "fill", At: at, Fill: &fill, Marks: map[string]string{"QQQ": "100"}},
	} {
		s, err = ApplyCappedCommand(s, command)
		if err != nil {
			t.Fatalf("%s: %v", command.Kind, err)
		}
	}
	prices := map[string]string{"QQQ": "100", "SPY": "100"}
	snap, err := SnapshotCapped(s, prices, at)
	if err != nil || snap.Positions["QQQ"] != "-0.100000000" || snap.Equity != "2000.000000000" {
		t.Fatal("valid margin short required", snap, err)
	}
	for i := range 3 {
		s, err = ApplyCappedCommand(s, BookCommand{ID: "mark-" + strings.Repeat("x", i+1), Kind: "risk_observe", At: at.Add(time.Duration(i+1) * 10 * time.Second), Marks: prices})
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "resume", Kind: "risk_control", At: at.Add(40 * time.Second), RiskControl: &risk.Control{Action: "resume"}})
	if err != nil {
		t.Fatal(err)
	}
	at = at.Add(70 * time.Second)
	retained, err := CurrentPortfolioMarks(s, at)
	if err != nil || retained["QQQ"] != "100" {
		t.Fatal("fresh checkpoint mark was lost behind a control", retained, err)
	}
	model := allocation.Sleeve{ID: "model", StrategyID: "strategy-" + strings.Repeat("c", 64), Stage: "forward_only", ModelDriven: true, Risk: "1", Minimum: "1"}
	preview := allocation.RebalanceRequest{ID: "preview", At: at, Sleeves: []allocation.Sleeve{incumbent, model}}
	budgets, err := PreviewPortfolioBudgets(s, preview, prices, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range budgets {
		if budget.SleeveID == model.ID {
			if budget.Status != "ready" || budget.Budget != "20.000000000" {
				t.Fatal("funded analyst denied by another owner's short", budget)
			}
			return
		}
	}
	t.Fatal("model budget missing", budgets)
}

// A budget whose 1% sandbox cap has more than nine decimals must not wait just
// because the distributor rounded the same cap up to nine decimals. Seen live
// on 2026-12-02: equity 2500.078216869 gave nominal 25.000782169 and an exact
// cap of 25.00078216869, so every model and probe sleeve reported
// committed_capacity.
func TestPreviewPortfolioBudgetsIgnoresNinthDecimalRounding(t *testing.T) {
	at := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	s, err := NewCappedState(DefaultCappedConfig("rounding-book", "paper", Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	probe := allocation.Sleeve{ID: "probe", StrategyID: "strategy-" + strings.Repeat("a", 64), Stage: "probe", Risk: "1", Minimum: "1"}
	req := allocation.RebalanceRequest{ID: "roster", At: at, Sleeves: []allocation.Sleeve{probe}, Targets: []allocation.SleeveTarget{{SleeveID: probe.ID, Decision: allocation.TargetDecision{HoldExposure: true}}}}
	buy := BookOrder{ID: "buy", SleeveID: probe.ID, StrategyID: probe.StrategyID, Symbol: "QQQ", Quantity: "0.1", Limit: "100", Fee: "0", Side: "buy", At: at}
	sell := BookOrder{ID: "sell", SleeveID: probe.ID, StrategyID: probe.StrategyID, Symbol: "QQQ", Quantity: "0.1", Limit: "100", Fee: "0", Side: "sell", At: at.Add(time.Second)}
	marks := map[string]string{"QQQ": "100"}
	for _, command := range []BookCommand{
		{ID: req.ID, Kind: "rebalance", At: at, Rebalance: &req},
		{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: marks},
		{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: "venue-buy"},
		{ID: "fill-buy", Kind: "fill", At: at, Fill: &BookFill{ID: "fill-buy", OrderID: buy.ID, VenueOrderID: "venue-buy", Symbol: "QQQ", Quantity: "0.1", Price: "100", Fee: "0", Side: "buy", At: at, SourceSHA256: strings.Repeat("b", 64)}, Marks: marks},
		{ID: "release-buy", Kind: "release", At: at, OrderID: buy.ID, VenueOrderID: "venue-buy"},
		{ID: "reserve-sell", Kind: "reserve", At: at.Add(time.Second), Order: &sell, Marks: marks},
		{ID: "bind-sell", Kind: "bind", At: at.Add(time.Second), OrderID: sell.ID, VenueOrderID: "venue-sell"},
		{ID: "fill-sell", Kind: "fill", At: at.Add(time.Second), Fill: &BookFill{ID: "fill-sell", OrderID: sell.ID, VenueOrderID: "venue-sell", Symbol: "QQQ", Quantity: "0.1", Price: "100.0000006", Fee: "0", Side: "sell", At: at.Add(time.Second), SourceSHA256: strings.Repeat("c", 64)}, Marks: marks},
		{ID: "release-sell", Kind: "release", At: at.Add(time.Second), OrderID: sell.ID, VenueOrderID: "venue-sell"},
	} {
		if s, err = ApplyCappedCommand(s, command); err != nil {
			t.Fatalf("%s: %v", command.ID, err)
		}
	}
	at = at.Add(2 * time.Second)
	prices := map[string]string{"QQQ": "100", "SPY": "100"}
	snap, err := SnapshotCapped(s, prices, at)
	if err != nil || snap.Equity != "2000.000000060" {
		t.Fatal("expected equity whose 1% rounds up at nine decimals", snap.Equity, err)
	}
	model := allocation.Sleeve{ID: "model", StrategyID: "strategy-" + strings.Repeat("d", 64), Stage: "forward_only", ModelDriven: true, Risk: "1", Minimum: "1"}
	budgets, err := PreviewPortfolioBudgets(s, allocation.RebalanceRequest{ID: "preview", At: at, Sleeves: []allocation.Sleeve{probe, model}}, prices, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range budgets {
		if b.Status != "ready" || b.Budget != "20.000000001" {
			t.Fatal("rounding made a funded sleeve wait", b)
		}
	}
}
