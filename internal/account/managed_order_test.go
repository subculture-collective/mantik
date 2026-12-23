package account

import (
	"strings"
	"testing"
	"time"
)

func TestManagedOrderUsesRetainedGrossLimitAfterCashIsDeployed(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 30, 0, 0, time.UTC)
	cfg := CappedConfig{ID: "main-stock", SharedParent: "parent-stock", BrokerAccountID: "paper", Type: Cash, FundingMode: BalanceFunded, OpeningCash: "700", DepositAmount: "0", OpenedAt: at}
	state, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	terms := ManagedOrderTerms{PortfolioID: "managed-portfolio-v3", PolicyVersion: "managed-policy-v3", StockLimitMicros: 700_000_000, StrategyLimitMicros: 200_000_000, PositionLimitMicros: 50_000_000}
	first := BookOrder{ID: "entry-one", AllocationID: "allocation-one", SleeveID: "managed-alpha", StrategyID: "alpha", Symbol: "AAA", Quantity: "0.5", Limit: "100", Fee: "0", Side: "buy", At: at}
	marks := map[string]string{"AAA": "100", "BBB": "100", "CCC": "100"}
	if err := CheckManagedOrder(state, first, marks, terms); err != nil {
		t.Fatal(err)
	}
	appendCommand := func(c BookCommand) {
		t.Helper()
		var e error
		state, e = ApplyCappedCommand(state, c)
		if e != nil {
			t.Fatal(e)
		}
	}
	appendCommand(BookCommand{ID: "observe-one", Kind: "risk_observe", At: at, Marks: marks})
	appendCommand(BookCommand{ID: "reserve-entry-one", Kind: "reserve", At: at, Order: &first, Marks: marks, Managed: &terms})
	appendCommand(BookCommand{ID: "bind-entry-one", Kind: "bind", At: at, OrderID: first.ID, VenueOrderID: "venue-one"})
	appendCommand(BookCommand{ID: "fill-one", Kind: "fill", At: at, Fill: &BookFill{ID: "fill-one", OrderID: first.ID, VenueOrderID: "venue-one", Symbol: "AAA", Quantity: "0.5", Price: "100", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at}})

	// The first fill reduced cash to $650. Its retained $700 stock ceiling
	// remains a gross exposure ceiling, so a second $50 position is valid.
	second := first
	second.ID, second.AllocationID, second.Symbol, second.StrategyID = "entry-two", "allocation-two", "BBB", "beta"
	if err := CheckManagedOrder(state, second, marks, terms); err != nil {
		t.Fatalf("managed stock capacity was tied to remaining cash: %v", err)
	}
	sameSymbol := second
	sameSymbol.ID, sameSymbol.AllocationID, sameSymbol.Symbol = "entry-same-symbol", "allocation-same-symbol", "AAA"
	if err := CheckManagedOrder(state, sameSymbol, marks, terms); err == nil || !strings.Contains(err.Error(), "risk_position_limit") {
		t.Fatalf("same symbol was split across strategies: %v", err)
	}

	// A fifth $50 alpha order exceeds its independent $200 strategy ceiling.
	for i := 0; i < 3; i++ {
		o := first
		o.ID = "entry-alpha-" + string(rune('a'+i))
		o.AllocationID = "allocation-alpha-" + string(rune('a'+i))
		o.Symbol = []string{"BBB", "CCC", "DDD"}[i]
		marks[o.Symbol] = "100"
		if err := CheckManagedOrder(state, o, marks, terms); err != nil {
			t.Fatalf("alpha %d: %v", i, err)
		}
		appendCommand(BookCommand{ID: "reserve-" + o.ID, Kind: "reserve", At: at, Order: &o, Marks: marks, Managed: &terms})
	}
	over := first
	over.ID, over.AllocationID, over.Symbol = "entry-alpha-over", "allocation-alpha-over", "EEE"
	marks[over.Symbol] = "100"
	if err := CheckManagedOrder(state, over, marks, terms); err == nil || !strings.Contains(err.Error(), "risk_strategy_limit") {
		t.Fatalf("strategy ceiling was not enforced: %v", err)
	}
}

func TestManagedOrderTermsCannotRelaxAnOrdinaryBook(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 30, 0, 0, time.UTC)
	cfg := CappedConfig{ID: "ordinary", BrokerAccountID: "paper", Type: Cash, FundingMode: BalanceFunded, OpeningCash: "700", DepositAmount: "0", OpenedAt: at}
	state, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	o := BookOrder{ID: "entry-one", AllocationID: "allocation", SleeveID: "main", StrategyID: "alpha", Symbol: "AAA", Quantity: "0.5", Limit: "100", Fee: "0", Side: "buy", At: at}
	terms := ManagedOrderTerms{PortfolioID: "managed", PolicyVersion: "policy", StockLimitMicros: 700_000_000, StrategyLimitMicros: 200_000_000, PositionLimitMicros: 50_000_000}
	if err := CheckManagedOrder(state, o, map[string]string{"AAA": "100"}, terms); err == nil {
		t.Fatal("ordinary book accepted managed terms")
	}
}

// The managed position limit is the order's own instrument limit. A holding
// in another stock that has risen above it must not refuse every new entry.
func TestManagedPositionLimitIsTheOrdersOwnStock(t *testing.T) {
	at := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	cfg := CappedConfig{ID: "main-stock", SharedParent: "parent-stock", BrokerAccountID: "paper", Type: Cash, FundingMode: BalanceFunded, OpeningCash: "700", DepositAmount: "0", OpenedAt: at}
	state, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	terms := ManagedOrderTerms{PortfolioID: "managed-portfolio-v3", PolicyVersion: "managed-policy-v3", StockLimitMicros: 700_000_000, StrategyLimitMicros: 200_000_000, PositionLimitMicros: 50_000_000}
	first := BookOrder{ID: "entry-one", AllocationID: "allocation-one", SleeveID: "managed-alpha", StrategyID: "alpha", Symbol: "AAA", Quantity: "0.5", Limit: "99.9", Fee: "0", Side: "buy", At: at}
	marks := map[string]string{"AAA": "99.9", "BBB": "100"}
	for _, c := range []BookCommand{
		{ID: "observe-one", Kind: "risk_observe", At: at, Marks: marks},
		{ID: "reserve-entry-one", Kind: "reserve", At: at, Order: &first, Marks: marks, Managed: &terms},
		{ID: "bind-entry-one", Kind: "bind", At: at, OrderID: first.ID, VenueOrderID: "venue-one"},
		{ID: "fill-one", Kind: "fill", At: at, Fill: &BookFill{ID: "fill-one", OrderID: first.ID, VenueOrderID: "venue-one", Symbol: "AAA", Quantity: "0.5", Price: "99.9", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at}},
	} {
		if state, err = ApplyCappedCommand(state, c); err != nil {
			t.Fatal(err)
		}
	}
	// The holding bought at $49.95 is now worth $50.50, over its own limit.
	marks["AAA"] = "101"
	second := first
	second.ID, second.AllocationID, second.Symbol, second.Limit = "entry-two", "allocation-two", "BBB", "100"
	if err := CheckManagedOrder(state, second, marks, terms); err != nil {
		t.Fatalf("a risen holding refused an entry in another stock: %v", err)
	}
	more := first
	more.ID, more.AllocationID, more.Quantity = "entry-more", "allocation-more", "0.01"
	if err := CheckManagedOrder(state, more, marks, terms); err == nil || !strings.Contains(err.Error(), "risk_position_limit") {
		t.Fatalf("added to a stock already over its limit: %v", err)
	}
}
