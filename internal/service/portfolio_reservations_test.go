package service

import (
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type reservationTestStore interface {
	storage.ReservationStore
	storage.CappedBookStore
	storage.KalshiPaperBookStore
	PortfolioReader
}

func reservationFixture(t *testing.T, store reservationTestStore) (PortfolioBinding, time.Time) {
	t.Helper()
	return reservationFixtureWithCapital(t, store, 100_000_000, 1_000_000)
}

func reservationFixtureWithCapital(t *testing.T, store reservationTestStore, initial, sleeve int64) (PortfolioBinding, time.Time) {
	t.Helper()
	ctx := t.Context()
	binding := PortfolioBinding{
		Budget:        portfolio.Budget{ID: "portfolio-main", Currency: "USD", AuthorizedMicros: 100_000_000, StockLimitMicros: 100_000_000, KalshiLimitMicros: 100_000_000, MaxAge: time.Minute},
		PolicyVersion: "policy-v1", StockBookID: "stock-book", BrokerAccountID: "stock-account", KalshiBookID: "kalshi-book", KalshiSleeveID: "promoted",
	}
	k, err := store.CreateKalshiBook(ctx, storage.KalshiBook{ID: binding.KalshiBookID, InitialMicros: initial})
	if err != nil {
		t.Fatal(err)
	}
	at := k.CreatedAt.Add(time.Minute)
	book, err := kalshi.OpenPaperBook(ctx, store, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = book.OpenSleeve(binding.KalshiSleeveID, storage.KalshiSleevePromoted, sleeve, at); err != nil {
		t.Fatal(err)
	}
	if err = book.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	cfg := account.CappedConfig{ID: binding.StockBookID, BrokerAccountID: binding.BrokerAccountID, Type: account.Cash, FundingMode: account.BalanceFunded, OpeningCash: "100", DepositAmount: "0", OpenedAt: k.CreatedAt}
	if _, err = store.CreateCappedBook(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	return binding, at
}

func reservationCommand(read PortfolioReadback, id, opportunity, order string, amount int64, at time.Time) portfolio.ReservationCommand {
	return portfolio.ReservationCommand{ID: id, OpportunityID: opportunity, Kind: "reserve", ExpectedVersion: read.ReservationVersion,
		Terms: portfolio.Terms{Venue: portfolio.Stocks, OrderID: order, ApprovalSHA256: strings.Repeat("a", 64), SnapshotSHA256: read.SHA256, SnapshotAt: at, ExpiresAt: at.Add(time.Minute), AmountMicros: amount}}
}

func readReserved(t *testing.T, store storage.ReservationStore, binding PortfolioBinding, at time.Time) PortfolioReadback {
	t.Helper()
	r, err := ReadReservedPortfolio(t.Context(), store, binding, at)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func applyReservation(t *testing.T, store storage.ReservationStore, binding PortfolioBinding, command portfolio.ReservationCommand, at time.Time) portfolio.Record {
	t.Helper()
	r, err := ApplyPortfolioReservation(t.Context(), store, binding, command, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPortfolioReservationMemoryTerminalNativeOrder(t *testing.T) {
	store := storage.NewMemory()
	binding, at := reservationFixture(t, store)
	first := readReserved(t, store, binding, at)
	if first.ReservationVersion != 0 || !first.Capital.Fits(100_000_000, 0) {
		t.Fatal(first)
	}
	reserve := reservationCommand(first, "reserve-entry", "opportunity", "entry", 50_000_000, at)
	record := applyReservation(t, store, binding, reserve, at)
	if record.Command != reserve {
		t.Fatal(record)
	}
	if retry := applyReservation(t, store, binding, reserve, at.Add(time.Second)); retry != record {
		t.Fatal("exact retry changed receipt", retry, record)
	}
	afterReserve := readReserved(t, store, binding, at)
	if afterReserve.ReservationVersion != 1 || afterReserve.Capital.Stocks.PendingMicros != 50_000_000 || !afterReserve.Capital.Fits(50_000_000, 0) || afterReserve.Capital.Fits(50_000_001, 0) {
		t.Fatal("reservation did not hold gross amount", afterReserve.Capital)
	}

	dispatch := portfolio.ReservationCommand{ID: "dispatch-entry", OpportunityID: reserve.OpportunityID, Kind: "dispatch", ExpectedVersion: afterReserve.ReservationVersion}
	applyReservation(t, store, binding, dispatch, at.Add(time.Second))
	if _, err := ApplyPortfolioReservation(t.Context(), store, binding, portfolio.ReservationCommand{ID: "expire-dispatched", OpportunityID: reserve.OpportunityID, Kind: "expire", ExpectedVersion: 2}, func() time.Time { return reserve.Terms.ExpiresAt.Add(time.Second) }); err == nil {
		t.Fatal("dispatched reservation expired without a terminal native result")
	}
	held := readReserved(t, store, binding, reserve.Terms.ExpiresAt.Add(time.Second))
	if held.Capital.Stocks.PendingMicros != 50_000_000 {
		t.Fatal("ambiguous dispatch released capital", held.Capital)
	}

	state, err := store.CappedBook(t.Context(), binding.StockBookID)
	if err != nil {
		t.Fatal(err)
	}
	nativeAt := at.Add(2 * time.Second)
	order := account.BookOrder{ID: reserve.Terms.OrderID, Symbol: "SPY", Quantity: "5", Limit: "10", Fee: "0", Side: "buy", AllocationID: "allocation", SleeveID: "sleeve", StrategyID: "strategy", At: nativeAt}
	fill := account.BookFill{ID: "entry-fill", OrderID: order.ID, VenueOrderID: "venue-entry", Symbol: order.Symbol, Quantity: "2", Price: "10", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("b", 64), At: nativeAt}
	for _, c := range []account.BookCommand{
		{ID: "reserve-native", Kind: "reserve", At: nativeAt, Order: &order, Marks: map[string]string{"SPY": "10"}},
		{ID: "bind-native", Kind: "bind", At: nativeAt, OrderID: order.ID, VenueOrderID: fill.VenueOrderID},
		{ID: fill.ID, Kind: "fill", At: nativeAt, Fill: &fill, Marks: map[string]string{"SPY": "10"}},
		{ID: "release-native", Kind: "release", At: nativeAt.Add(time.Second), OrderID: order.ID, VenueOrderID: fill.VenueOrderID},
	} {
		state, err = store.ApplyCappedBook(t.Context(), binding.StockBookID, state.Version, c)
		if err != nil {
			t.Fatal(c.ID, err)
		}
		if c.Kind == "fill" {
			partial := readReserved(t, store, binding, nativeAt)
			if partial.Capital.Stocks.PendingMicros != 30_000_000 || partial.Capital.Stocks.DeployedMicros != 20_000_000 || partial.Capital.UncommittedMicros != 50_000_000 {
				t.Fatal("partial fill must retain the unfilled remainder exactly once", partial.Capital)
			}
		}
	}
	terminal := readReserved(t, store, binding, nativeAt.Add(time.Second))
	if terminal.ReservationVersion != 2 || terminal.Capital.Stocks.PendingMicros != 0 || terminal.Capital.Stocks.DeployedMicros != 20_000_000 {
		t.Fatal("native order did not replace claim", terminal.Capital)
	}
}

func TestPortfolioReservationMemoryCancelAndExpireBeforeDispatch(t *testing.T) {
	for _, kind := range []string{"cancel", "expire"} {
		t.Run(kind, func(t *testing.T) {
			store := storage.NewMemory()
			binding, at := reservationFixture(t, store)
			reserve := reservationCommand(readReserved(t, store, binding, at), "reserve-"+kind, "opportunity-"+kind, "entry-"+kind, 100_000_000, at)
			applyReservation(t, store, binding, reserve, at)
			terminalAt := at.Add(time.Second)
			if kind == "expire" {
				terminalAt = reserve.Terms.ExpiresAt
			}
			applyReservation(t, store, binding, portfolio.ReservationCommand{ID: kind + "-entry", OpportunityID: reserve.OpportunityID, Kind: kind, ExpectedVersion: 1}, terminalAt)
			read := readReserved(t, store, binding, terminalAt)
			if read.ReservationVersion != 2 || !read.Capital.Fits(100_000_000, 0) {
				t.Fatal("terminal release remained held", read.Capital)
			}
		})
	}
}

func TestPortfolioReservationRechecksBooks(t *testing.T) {
	store := storage.NewMemory()
	b, at := reservationFixture(t, store)
	ctx := t.Context()
	reserve := reservationCommand(readReserved(t, store, b, at), "reserve", "opportunity", "entry", 500_000, at)
	reserve.Terms.Venue = portfolio.Kalshi
	applyReservation(t, store, b, reserve, at)
	old := readReserved(t, store, b, at)
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	if err := book.Pause(at); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	dispatch := portfolio.ReservationCommand{ID: "dispatch", Kind: "dispatch", OpportunityID: reserve.OpportunityID, ExpectedVersion: 1}
	if _, err := ApplyPortfolioReservation(ctx, store, b, dispatch, func() time.Time { return at }); err == nil {
		t.Fatal("dispatched after native pause")
	}
	applyReservation(t, store, b, portfolio.ReservationCommand{ID: "cancel", Kind: "cancel", OpportunityID: reserve.OpportunityID, ExpectedVersion: 1}, at)
	// Even a stock claim with a current version needs a fresh paired snapshot.
	stock := reservationCommand(old, "stock", "stock", "stock", 500_000, at)
	stock.Terms.ApprovalSHA256 = strings.Repeat("c", 64)
	stock.ExpectedVersion = 2
	if _, err := ApplyPortfolioReservation(ctx, store, b, stock, func() time.Time { return at }); err == nil {
		t.Fatal("accepted stale paired snapshot")
	}
	stock.Terms.SnapshotSHA256 = readReserved(t, store, b, at).SHA256
	applyReservation(t, store, b, stock, at)
}

func reservationRace(t *testing.T, first reservationTestStore, second storage.ReservationStore) (PortfolioBinding, time.Time) {
	t.Helper()
	binding, at := reservationFixture(t, first)
	binding.Budget.AuthorizedMicros, binding.Budget.StockLimitMicros, binding.Budget.KalshiLimitMicros = 1_000_000, 1_000_000, 1_000_000
	read := readReserved(t, first, binding, at)
	commands := []portfolio.ReservationCommand{
		reservationCommand(read, "reserve-race-stock", "opportunity-stock", "entry-stock", 1_000_000, at),
		reservationCommand(read, "reserve-race-kalshi", "opportunity-kalshi", "entry-kalshi", 1_000_000, at),
	}
	commands[1].Terms.Venue = portfolio.Kalshi
	commands[1].Terms.ApprovalSHA256 = strings.Repeat("b", 64)
	stores := []storage.ReservationStore{first, second}
	start := make(chan struct{})
	type result struct {
		index int
		err   error
	}
	results := make(chan result, len(commands))
	var wait sync.WaitGroup
	for i := range commands {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			<-start
			_, err := ApplyPortfolioReservation(t.Context(), stores[i], binding, commands[i], func() time.Time { return at })
			results <- result{index: i, err: err}
		}(i)
	}
	close(start)
	wait.Wait()
	close(results)
	wins := 0
	winner := -1
	for result := range results {
		if result.err == nil {
			wins++
			winner = result.index
		}
	}
	if wins != 1 {
		t.Fatal("expected one last-dollar reservation winner", wins)
	}
	current := readReserved(t, second, binding, at)
	if current.ReservationVersion != 1 || current.Capital.Fits(1, 0) || current.Capital.Fits(0, 1) {
		t.Fatal("race oversubscribed capital", current.Capital)
	}
	if _, err := ApplyPortfolioReservation(t.Context(), first, binding, commands[winner], func() time.Time { return at }); err != nil {
		t.Fatal("winner retry was not idempotent", err)
	}
	if _, err := ApplyPortfolioReservation(t.Context(), first, binding, commands[1-winner], func() time.Time { return at }); err == nil {
		t.Fatal("losing reservation retried as a new claim")
	}
	other := binding
	other.Budget.ID, other.PolicyVersion = "portfolio-other", "policy-v2"
	if _, err := ReadReservedPortfolio(t.Context(), first, other, at); err == nil {
		t.Fatal("second portfolio read reused books already bound to the first")
	}
	return binding, at
}

func TestPortfolioReservationMemoryLastDollarRace(t *testing.T) {
	store := storage.NewMemory()
	reservationRace(t, store, store)
}

func TestPostgresContractsPortfolioReservationLastDollarRaceAndReopen(t *testing.T) {
	first := qualificationPostgres(t)
	connection := qualificationPostgresURL(t)
	second, err := storage.OpenPostgres(t.Context(), connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	binding, at := reservationRace(t, first, second)
	first.Close()
	second.Close()
	reopened, err := storage.OpenPostgres(t.Context(), connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	read := readReserved(t, reopened, binding, at)
	if read.ReservationVersion != 1 || read.Capital.Fits(1, 0) || read.Capital.Fits(0, 1) {
		t.Fatal("fresh pool did not replay serialized last-dollar claim", read)
	}
}
