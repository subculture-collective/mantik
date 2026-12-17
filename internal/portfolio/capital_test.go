package portfolio

import (
	"math"
	"slices"
	"testing"
	"time"
)

const cent = 10_000

var clock = time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)

func fixture() (Budget, []Statement) {
	b := Budget{ID: "paper", Currency: "USD", AuthorizedMicros: 100 * cent, ReserveMicros: 10 * cent,
		StockLimitMicros: 100 * cent, KalshiLimitMicros: 100 * cent, MaxAge: time.Minute}
	return b, []Statement{
		{Venue: Stocks, AccountID: "stock", Currency: "USD", AsOf: clock.Add(-b.MaxAge),
			Balance: &Balance{NetCapitalMicros: 100 * cent, SettledMicros: 80 * cent, AvailableMicros: 60 * cent,
				BuyingPowerMicros: 400 * cent, MarginMicros: 200 * cent},
			Commitments: []Commitment{
				{ID: "one", OriginalMicros: 30 * cent, DeployedMicros: 20 * cent, PendingMicros: 10 * cent},
				{ID: "two", OriginalMicros: 15 * cent, PendingMicros: 10 * cent, ReleasedMicros: 5 * cent},
			}},
		{Venue: Kalshi, AccountID: "contracts", Currency: "USD", AsOf: clock,
			Balance:     &Balance{NetCapitalMicros: 100 * cent, SettledMicros: 70 * cent, AvailableMicros: 70 * cent},
			Commitments: []Commitment{{ID: "three", OriginalMicros: 30 * cent, DeployedMicros: 30 * cent}}},
	}
}

func reconcile(t *testing.T, b Budget, books []Statement) Snapshot {
	t.Helper()
	s, err := Reconcile(b, books, clock)
	if err != nil {
		t.Fatal(err)
	}
	if s.Budget != b || s.At != clock ||
		s.UncommittedMicros-s.DeficitMicros != b.AuthorizedMicros-b.ReserveMicros-
			s.Stocks.DeployedMicros-s.Stocks.PendingMicros-s.Kalshi.DeployedMicros-s.Kalshi.PendingMicros {
		t.Fatalf("budget not conserved: %+v", s)
	}
	return s
}

func TestReconcileDeterministicAndDetached(t *testing.T) {
	b, books := fixture()
	s := reconcile(t, b, books)
	if s.Stocks.DeployedMicros != 20*cent || s.Stocks.PendingMicros != 20*cent || s.Kalshi.DeployedMicros != 30*cent ||
		s.Kalshi.PendingMicros != 0 || s.Stocks.Balance != *books[0].Balance || s.Kalshi.Balance != *books[1].Balance ||
		s.Stocks.AccountID != "stock" || s.Kalshi.AccountID != "contracts" || s.Stocks.AsOf != books[0].AsOf ||
		s.UncommittedMicros != 20*cent || s.Stocks.CapacityMicros != 20*cent || s.Kalshi.CapacityMicros != 20*cent {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
	slices.Reverse(books[0].Commitments)
	slices.Reverse(books)
	if got := reconcile(t, b, books); got != s || books[0].Venue != Kalshi || books[1].Commitments[0].ID != "two" {
		t.Fatalf("reordering changed result or mutated input: %+v", got)
	}
	books[1].Balance.AvailableMicros = 0
	if s.Stocks.Balance.AvailableMicros != 60*cent {
		t.Fatal("retained caller's balance")
	}
}

func TestCapacityBoundaries(t *testing.T) {
	b, books := fixture()
	b.AuthorizedMicros = 81 * cent
	s := reconcile(t, b, books)
	if !s.Fits(cent, 0) || !s.Fits(1, cent-1) || s.Fits(cent, 1) || s.Fits(-1, cent) || s.Fits(0, -1) {
		t.Fatal("one cent must fit exactly once, without netting reductions")
	}
	b.AuthorizedMicros -= cent
	s = reconcile(t, b, books)
	if s.DeficitMicros != 0 || s.Fits(1, 0) || s.Fits(0, 1) || !s.Fits(0, 0) {
		t.Fatal(s)
	}
	b.AuthorizedMicros -= cent
	s = reconcile(t, b, books)
	if s.DeficitMicros != cent || s.UncommittedMicros != 0 || s.Stocks.CapacityMicros != 0 ||
		s.Kalshi.CapacityMicros != 0 || !s.Fits(0, 0) {
		t.Fatal(s)
	}
	// A smaller open position can clear the deficit even before proceeds settle.
	c := &books[1].Commitments[0]
	c.DeployedMicros -= 2 * cent
	c.ReleasedMicros += 2 * cent
	books[1].Balance.UnsettledMicros = 2 * cent
	if got := reconcile(t, b, books); got.DeficitMicros != 0 || !got.Fits(0, cent) {
		t.Fatal(got)
	}
}

func TestVenueCashAndLimit(t *testing.T) {
	b, books := fixture()
	cash := books[0].Balance
	cash.AvailableMicros, cash.LockedMicros = 0, 60*cent
	b.KalshiLimitMicros = 31 * cent
	s := reconcile(t, b, books)
	if s.Fits(1, 0) || s.Fits(0, cent+1) || !s.Fits(0, cent) || s.UncommittedMicros != 20*cent {
		t.Fatal(s)
	}
	cash.SettledMicros -= 60 * cent
	cash.LockedMicros, cash.UnsettledMicros = 0, 60*cent
	b.KalshiLimitMicros -= 2 * cent
	s = reconcile(t, b, books)
	if s.Kalshi.DeficitMicros != cent || s.Fits(0, 1) || s.Fits(1, 0) || !s.Fits(0, 0) {
		t.Fatal(s)
	}
}

func TestRejectInvalidEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Budget, []Statement)
	}{
		{"missing budget", func(b *Budget, _ []Statement) { b.ID = "" }},
		{"bad currency", func(b *Budget, _ []Statement) { b.Currency = "EUR" }},
		{"missing freshness", func(b *Budget, _ []Statement) { b.MaxAge = 0 }},
		{"invalid reserve", func(b *Budget, _ []Statement) { b.ReserveMicros = b.AuthorizedMicros + 1 }},
		{"negative limit", func(b *Budget, _ []Statement) { b.StockLimitMicros = -1 }},
		{"duplicate venue", func(_ *Budget, v []Statement) { v[1].Venue = Stocks }},
		{"unknown venue", func(_ *Budget, v []Statement) { v[0].Venue = "other" }},
		{"duplicate account", func(_ *Budget, v []Statement) { v[1].AccountID = v[0].AccountID }},
		{"missing account", func(_ *Budget, v []Statement) { v[1].AccountID = "" }},
		{"mixed currency", func(_ *Budget, v []Statement) { v[0].Currency = "EUR" }},
		{"future", func(_ *Budget, v []Statement) { v[1].AsOf = clock.Add(1) }},
		{"stale", func(_ *Budget, v []Statement) { v[0].AsOf = v[0].AsOf.Add(-1) }},
		{"missing time", func(_ *Budget, v []Statement) { v[0].AsOf = time.Time{} }},
		{"missing balance", func(_ *Budget, v []Statement) { v[0].Balance = nil }},
		{"missing commitments", func(_ *Budget, v []Statement) { v[0].Commitments = nil }},
		{"missing identity", func(_ *Budget, v []Statement) { v[0].Commitments[0].ID = "" }},
		{"duplicate", func(_ *Budget, v []Statement) { v[0].Commitments[0].ID = "two" }},
		{"cross book duplicate", func(_ *Budget, v []Statement) { v[0].Commitments[0].ID = "three" }},
		{"missing pending", func(_ *Budget, v []Statement) { v[0].Commitments = v[0].Commitments[:1] }},
		{"missing position", func(_ *Budget, v []Statement) { v[1].Commitments = []Commitment{} }},
		{"overstated cash", func(_ *Budget, v []Statement) { v[1].Balance.AvailableMicros++ }},
		{"borrowed", func(_ *Budget, v []Statement) { v[1].Balance.LockedMicros = -1; v[1].Balance.AvailableMicros++ }},
		{"negative margin", func(_ *Budget, v []Statement) { v[0].Balance.MarginMicros = -1 }},
		{"double charged fill", func(_ *Budget, v []Statement) { v[0].Commitments[0].PendingMicros += 20 * cent }},
		{"overflow reservation", func(_ *Budget, v []Statement) {
			v[0].Commitments[0] = Commitment{"overflow", 1, math.MaxInt64, math.MaxInt64, 3}
		}},
		{"overflow exposure", func(_ *Budget, v []Statement) {
			v[0].Commitments[1] = Commitment{"overflow", math.MaxInt64, math.MaxInt64, 0, 0}
		}},
		{"overflow combined", func(_ *Budget, v []Statement) {
			v[1].Balance = &Balance{NetCapitalMicros: math.MaxInt64}
			v[1].Commitments = []Commitment{{ID: "full", OriginalMicros: math.MaxInt64, DeployedMicros: math.MaxInt64}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, books := fixture()
			tc.change(&b, books)
			if s, err := Reconcile(b, books, clock); err == nil || s != (Snapshot{}) {
				t.Fatalf("accepted or returned partial result: %+v, %v", s, err)
			}
		})
	}
	b, books := fixture()
	if _, err := Reconcile(b, books[:1], clock); err == nil {
		t.Fatal("accepted missing venue")
	}
	if _, err := Reconcile(b, books, time.Time{}); err == nil {
		t.Fatal("accepted absent clock")
	}
}

func TestCashOnlyBooksCannotWrapCombinedIncrease(t *testing.T) {
	b, books := fixture()
	b.AuthorizedMicros, b.ReserveMicros = math.MaxInt64, 0
	b.StockLimitMicros, b.KalshiLimitMicros = math.MaxInt64, math.MaxInt64
	for i := range books {
		books[i].Balance = &Balance{NetCapitalMicros: math.MaxInt64, SettledMicros: math.MaxInt64, AvailableMicros: math.MaxInt64}
		books[i].Commitments = []Commitment{}
	}
	s := reconcile(t, b, books)
	if !s.Fits(math.MaxInt64-1, 1) || s.Fits(math.MaxInt64, 1) || s.Fits(math.MaxInt64, math.MaxInt64) {
		t.Fatal("combined increase wrapped or lost precision")
	}
	b.ReserveMicros = b.AuthorizedMicros
	if s = reconcile(t, b, books); s.Fits(1, 0) || s.Fits(0, 1) || !s.Fits(0, 0) {
		t.Fatal("fully protected budget allowed an increase")
	}
}
