package account

import (
	"strings"
	"testing"
	"time"
)

func settlementBook(t *testing.T) CappedState {
	t.Helper()
	at := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	s, err := NewCappedState(CappedConfig{ID: "settlement", BrokerAccountID: "paper", Type: Cash, FundingMode: BalanceFunded, OpeningCash: "100", DepositAmount: "0", OpenedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	buy := BookOrder{ID: "buy", Symbol: "SPY", Quantity: "5", Limit: "10", Fee: "0", Side: "buy", At: at}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: map[string]string{"SPY": "10"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: "buy", VenueOrderID: "v-buy"})
	if err != nil {
		t.Fatal(err)
	}
	fill := BookFill{ID: "fill-buy", OrderID: "buy", VenueOrderID: "v-buy", Symbol: "SPY", Quantity: "5", Price: "10", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at.Add(time.Second)}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "fill-buy", Kind: "fill", At: fill.At, Fill: &fill, Marks: map[string]string{"SPY": "10"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "release-buy", Kind: "release", At: at.Add(2 * time.Second), OrderID: "buy", VenueOrderID: "v-buy", Marks: map[string]string{"SPY": "10"}})
	if err != nil {
		t.Fatal(err)
	}
	sell := BookOrder{ID: "sell", Symbol: "SPY", Quantity: "2", Limit: "12", Fee: "1", Side: "sell", ReduceOnly: true, At: at.Add(3 * time.Second)}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "reserve-sell", Kind: "reserve", At: sell.At, Order: &sell, Marks: map[string]string{"SPY": "12"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "bind-sell", Kind: "bind", At: sell.At, OrderID: "sell", VenueOrderID: "v-sell"})
	if err != nil {
		t.Fatal(err)
	}
	sellFill := BookFill{ID: "fill-sell", OrderID: "sell", VenueOrderID: "v-sell", Symbol: "SPY", Quantity: "2", Price: "12", Fee: "1", Side: "sell", SourceSHA256: strings.Repeat("b", 64), At: at.Add(4 * time.Second)}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "fill-sell", Kind: "fill", At: sellFill.At, Fill: &sellFill, Marks: map[string]string{"SPY": "12"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err = ApplyCappedCommand(s, BookCommand{ID: "release-sell", Kind: "release", At: sellFill.At.Add(time.Nanosecond), OrderID: "sell", VenueOrderID: "v-sell", Marks: map[string]string{"SPY": "12"}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestReconcileSettlementsUsesStrictT1Cash(t *testing.T) {
	s := settlementBook(t)
	at := s.Events[len(s.Events)-1].At.Add(time.Second)
	g, err := ReconcileSettlements(s, at, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.AvailableMicros != 50_000_000 || g.UnsettledMicros != 23_000_000 || g.PendingMicros != 0 || g.NextSettlement != SettlementDate(time.Date(2026, 12, 18, 15, 0, 4, 0, time.UTC)) || g.Source != "book_replay" {
		t.Fatalf("%+v", g)
	}
	if _, err := ReconcileSettlements(s, at, &SettlementEvidence{BrokerAccountID: "paper", SettledMicros: 99_000_000, Source: "broker", ObservedAt: at}); err != nil {
		t.Fatal(err)
	}
	limited, err := ReconcileSettlements(s, at, &SettlementEvidence{BrokerAccountID: "paper", SettledMicros: 40_000_000, Source: "broker", ObservedAt: at})
	if err != nil || limited.AvailableMicros != 40_000_000 || limited.Source != "broker" {
		t.Fatalf("%+v %v", limited, err)
	}
}

func TestReconcileSettlementsKeepsPendingSeparate(t *testing.T) {
	s := settlementBook(t)
	at := s.Events[len(s.Events)-1].At.Add(time.Second)
	order := BookOrder{ID: "pending", Symbol: "QQQ", Quantity: "1.5", Limit: "10", Fee: "0.0000001", Side: "buy", At: at}
	var err error
	s, err = ApplyCappedCommand(s, BookCommand{ID: "reserve-pending", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"SPY": "12", "QQQ": "10"}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := ReconcileSettlements(s, at, nil)
	if err != nil || g.AvailableMicros != 50_000_000 || g.PendingMicros != 15_000_001 {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestReconcileSettlementsRejectsUnboundOrStaleEvidence(t *testing.T) {
	s := settlementBook(t)
	at := s.Events[len(s.Events)-1].At.Add(time.Second)
	for _, e := range []*SettlementEvidence{{BrokerAccountID: "wrong", SettledMicros: 1, Source: "broker", ObservedAt: at}, {BrokerAccountID: "paper", SettledMicros: 1, ObservedAt: at}, {BrokerAccountID: "paper", SettledMicros: 1, Source: "broker", ObservedAt: at.Add(-time.Minute - time.Nanosecond)}} {
		if _, err := ReconcileSettlements(s, at, e); err == nil {
			t.Fatal("accepted", e)
		}
	}
}
