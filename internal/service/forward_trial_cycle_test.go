package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// trialCycleFixture is one forward-trial sleeve on a balance-funded trial book
// with $100,000 of opening cash, trading LEE. The cycle carries a balance
// reading of equity, or none when equity is empty.
func trialCycleFixture(t *testing.T, equity string) (IncubationRunner, IncubationRequest, *incubationTestBroker) {
	t.Helper()
	ctx := context.Background()
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	s := &incubationTestStrategy{name: "trial-fixture", decide: func(strategy.View) (strategy.Decision, error) {
		return strategy.Decision{Targets: []strategy.Target{{Asset: "LEE", Weight: "1"}}}, nil
	}}
	sid, err := s.Spec().ID()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(s.Spec())
	cost, _ := json.Marshal(engine.DefaultCost)
	g := strategygate.Declaration{SettlementCalendar: "us-equity-t1-v1", Account: "cash", BaseCost: cost, StressCost: cost, Unlevered: true, Assets: []string{"LEE"},
		ID: "ftg-fixture", Family: "forward-trial-fixture", StrategyID: sid, Spec: raw, Policy: strategygate.PolicyForwardTrial, Benchmark: "spy", Minimum: "0", DataSHA256: strings.Repeat("a", 64)}
	declared, err := m.DeclareStrategyGate(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := admit.GateDecision(g, nil, declared.DeclaredAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.RecordStrategyGate(ctx, decision); err != nil {
		t.Fatal(err)
	}
	decided := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	execution := decided.Add(time.Second)
	cfg := account.DefaultCappedConfig("trial-book", "paper-fixture", account.Cash, decided.Add(-time.Second))
	cfg.FundingMode, cfg.OpeningCash, cfg.DepositAmount, cfg.EveryWeeks = account.BalanceFunded, "100000", "0", 0
	if _, err = m.CreateCappedBook(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	b := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	r := IncubationRunner{Store: m, Broker: b, BookID: "trial-book", now: func() time.Time { return execution }}
	req := IncubationRequest{ID: "trial-cycle", InputSHA256: strings.Repeat("c", 64), DecidedAt: decided, ExecuteAt: execution,
		Strategies: []IncubatingStrategy{{SleeveID: "trial-fixture", GateID: g.ID, Risk: "1", Strategy: s, Source: incubationTestSource{}, Assets: []string{"LEE"}}},
		Quotes:     map[string]account.IncubationQuote{"LEE": {Symbol: "LEE", Bid: "9.99", Ask: "10.01", BidQuantity: "10000", AskQuantity: "10000", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: execution, ReceivedAt: execution}},
		Limits:     map[string]string{"LEE": "10.10"}, Fees: map[string]string{"LEE": "1"}}
	if equity != "" {
		reading, err := allocation.NewAccountBalance("paper-fixture", equity, strings.Repeat("f", 64), execution.Add(-10*time.Second), execution.Add(-5*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		req.Balance = &reading
	}
	req.Calendar = incubationTestCalendar(decided)
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, execution.Add(-time.Second), IncubationSafetyPolicy{Symbols: []string{"LEE"}, MaximumHolding: 90 * 24 * time.Hour, Fees: map[string]string{"LEE": "1"}})
	return r, req, b
}

func TestForwardTrialSleeveGetsAtMostOnePercentOfTheBalance(t *testing.T) {
	for _, tc := range []struct{ equity, cap string }{
		// The reading and the ledger agree: one trial alone gets 1%, not the
		// pool's 5%.
		{"100000", "1000"},
		// Sizing takes the lower of the reading and the ledger's equity.
		{"40000", "400"},
		{"250000", "1000"},
	} {
		t.Run(tc.equity, func(t *testing.T) {
			r, req, b := trialCycleFixture(t, tc.equity)
			out, err := r.Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			budget, _ := new(big.Rat).SetString(out.Distribution.Sleeves[0].Budget)
			limit, _ := new(big.Rat).SetString(tc.cap)
			if b.posts != 1 || budget.Sign() <= 0 || budget.Cmp(limit) > 0 {
				t.Fatal(out.Distribution.Sleeves, b.posts)
			}
			state, err := r.Store.CappedBook(context.Background(), r.BookID)
			if err != nil {
				t.Fatal(err)
			}
			records, err := account.SleeveRecords(state)
			a := records["trial-fixture"].Attribution
			if err != nil || a == nil || len(a.Orders) != 1 || a.Orders[0].Target == nil || a.Orders[0].Order.StrategyID == "" || a.Gap != "no_fills" {
				t.Fatalf("attribution %+v: %v", a, err)
			}
			roster, err := account.PortfolioRoster(state)
			if err != nil || roster["trial-fixture"].Stage != "forward_only" || !roster["trial-fixture"].ModelDriven {
				t.Fatal(roster, err)
			}
		})
	}
}

func TestForwardTrialBookNeedsABalanceReadingToBuy(t *testing.T) {
	r, req, b := trialCycleFixture(t, "")
	if _, err := r.Run(context.Background(), req); !errors.Is(err, account.ErrBalanceRequired) || b.posts != 0 {
		t.Fatal("an account-balance book bought without a reading", err, b.posts)
	}
}

func TestForwardTrialBalanceReplayRefusesAChangedReading(t *testing.T) {
	r, req, _ := trialCycleFixture(t, "100000")
	ctx := context.Background()
	if _, err := r.Run(ctx, req); err != nil {
		t.Fatal(err)
	}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = account.SnapshotCapped(state, map[string]string{"LEE": "10"}, req.ExecuteAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*allocation.AccountBalance)
	}{
		// The envelope says one thing and the recorded statement another.
		{"envelope", func(b *allocation.AccountBalance) { b.Equity = "50000" }},
		// A consistent rewrite sizes differently, so the recorded orders no
		// longer follow from it.
		{"rewritten", func(b *allocation.AccountBalance) {
			*b, _ = allocation.NewAccountBalance(b.AccountID, "50000", b.ResponseSHA256, b.ObservedAt, b.ReceivedAt)
		}},
		{"removed", func(b *allocation.AccountBalance) { *b = allocation.AccountBalance{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := cloneTrialState(t, state)
			found := false
			for i, e := range changed.Events {
				if e.Rebalance != nil && e.Rebalance.Balance != nil {
					if tc.name == "removed" {
						changed.Events[i].Rebalance.Balance = nil
					} else {
						tc.change(changed.Events[i].Rebalance.Balance)
					}
					found = true
				}
				if e.Incubation != nil && e.Incubation.Rebalance.Balance != nil {
					if tc.name == "removed" {
						changed.Events[i].Incubation.Rebalance.Balance = nil
					} else {
						tc.change(changed.Events[i].Incubation.Rebalance.Balance)
					}
					found = true
				}
			}
			if !found {
				t.Fatal("no recorded reading")
			}
			if _, err := account.SnapshotCapped(changed, map[string]string{"LEE": "10"}, req.ExecuteAt.Add(time.Second)); err == nil {
				t.Fatal("replay accepted a changed balance reading")
			}
		})
	}
}

func cloneTrialState(t *testing.T, s account.CappedState) account.CappedState {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var out account.CappedState
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestForwardTrialStaleBalanceCannotBuy(t *testing.T) {
	r, req, b := trialCycleFixture(t, "100000")
	at := req.ExecuteAt.Add(-allocation.BalanceMaxAge - time.Second)
	reading, err := allocation.NewAccountBalance(b.PaperAccountID(), "100000", req.Balance.ResponseSHA256, at, at)
	if err != nil {
		t.Fatal(err)
	}
	req.Balance = &reading
	if _, err = r.Run(context.Background(), req); !errors.Is(err, allocation.ErrBalance) || b.posts != 0 {
		t.Fatal(err, b.posts)
	}
}
