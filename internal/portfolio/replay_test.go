package portfolio_test

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// Each independent paper ledger starts with $1. Together they may use only
// 90 cents of the declared $1, even as the stock reservation fills.
func TestIndependentLedgerReplay(t *testing.T) {
	const cent = 10_000
	clock := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	b := portfolio.Budget{ID: "paper", Currency: "USD", AuthorizedMicros: 100 * cent, ReserveMicros: 10 * cent, StockLimitMicros: 100 * cent, KalshiLimitMicros: 100 * cent, MaxAge: time.Minute}
	account, err := paperaccount.Create("receiver-portfolio_fixture_01", paperaccount.Config{
		ID: "stock", Currency: "USD", OpeningCashCents: 100, CapitalLimitCents: 100}, clock)
	if err != nil {
		t.Fatal(err)
	}
	artifact := workerplan.Hash("synthetic")
	policy := allocation.Policy{ID: "fixture", AccountSHA256: account.SHA256, MaxSnapshotAgeSeconds: 60,
		Strategies: []allocation.Strategy{{ID: "test", ArtifactSHA256: artifact, LimitCents: 100}},
		Symbols:    []allocation.Symbol{{ID: "TEST", LimitCents: 100, Groups: []string{}}}, Groups: []allocation.Group{}}
	record, err := allocation.NewPolicyRecord(allocation.PolicyCommand{ReceiverID: account.ReceiverID, AccountID: account.Config.ID, Policy: policy}, account, clock)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := allocation.NewLedger(record)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := kalshi.NewNotionalBook(100 * cent)
	if err != nil {
		t.Fatal(err)
	}
	until := clock.Add(time.Minute)
	reserve := allocation.LedgerCommand{ID: "reserve", Comparison: &allocation.Comparison{
		Admissions: []allocation.Admission{{StrategyID: "test", ArtifactSHA256: artifact, EvidenceSHA256: workerplan.Hash("fixture"), ValidFrom: clock, ValidUntil: until}},
		Proposals:  []allocation.Proposal{{ID: "entry", DecisionSHA256: workerplan.Hash("entry"), StrategyID: "test", Symbol: "TEST", Origin: "research", NotionalCents: 60, ValidUntil: until}},
	}}
	fill := func(id string, amount int64) allocation.LedgerCommand {
		return allocation.LedgerCommand{ID: id, Effect: &allocation.Effect{ID: id, SHA256: workerplan.Hash(id), DecisionID: "entry", Kind: "fill", AmountCents: amount}}
	}
	for i, cmd := range []allocation.LedgerCommand{reserve, fill("partial", 20), fill("rest", 40)} {
		at := clock.Add(time.Duration(i) * time.Second)
		ledger, _, _, err = allocation.AppendLedger(t.Context(), ledger, cmd, func() time.Time { return at })
		if err != nil {
			t.Fatal(err)
		}
		p, err := allocation.ReplayLedger(t.Context(), ledger)
		if err != nil || len(p.Reservations) != 1 {
			t.Fatalf("stock replay: %+v, %v", p, err)
		}
		r := p.Reservations[0]
		cash := sim.Report().CashMicros
		books := []portfolio.Statement{
			{Venue: portfolio.Stocks, AccountID: account.Config.ID, Currency: account.Config.Currency, AsOf: p.Snapshot.AsOf,
				Balance: &portfolio.Balance{NetCapitalMicros: account.Config.OpeningCashCents * cent,
					SettledMicros: (p.Snapshot.AvailableCashCents + r.ReservedCents) * cent, AvailableMicros: p.Snapshot.AvailableCashCents * cent},
				Commitments: []portfolio.Commitment{{ID: r.Proposal.ID, OriginalMicros: r.Proposal.NotionalCents * cent,
					PendingMicros: r.ReservedCents * cent, DeployedMicros: r.FilledCents * cent}}},
			{Venue: portfolio.Kalshi, AccountID: "contracts", Currency: "USD", AsOf: at,
				Balance: &portfolio.Balance{NetCapitalMicros: cash, SettledMicros: cash, AvailableMicros: cash}, Commitments: []portfolio.Commitment{}},
		}
		s, err := portfolio.Reconcile(b, books, at)
		want := []int64{0, 20, 60}[i] * cent
		if err != nil || s.Stocks.DeployedMicros != want || s.Stocks.PendingMicros != 60*cent-want ||
			s.UncommittedMicros != 30*cent || !s.Fits(0, 30*cent) || !s.Fits(30*cent, 0) ||
			!s.Fits(10*cent, 20*cent) || s.Fits(30*cent, 30*cent) || s.Fits(1, 30*cent) {
			t.Fatalf("%s: %+v, %v", cmd.ID, s, err)
		}
	}
}
