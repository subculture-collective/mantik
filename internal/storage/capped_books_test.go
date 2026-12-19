package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/migrations"
)

func cappedContracts(t *testing.T, s CappedBookStore) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	cfg := account.CappedConfig{ID: "book", BrokerAccountID: "paper-account", Type: account.Cash, OpenedAt: at, OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2}
	state, e := s.CreateCappedBook(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.CreateCappedBook(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	clockCfg := account.DefaultCappedConfig("clock-book", "clock-account", account.Cash, time.Now())
	clockState, err := s.CreateCappedBook(ctx, clockCfg)
	if err != nil {
		t.Fatal("ordinary Go clock failed creation round trip", err)
	}
	clockCfg.OpenedAt = clockCfg.OpenedAt.In(time.FixedZone("same-instant", -6*60*60))
	if again, err := s.CreateCappedBook(ctx, clockCfg); err != nil || !again.Config.OpenedAt.Equal(clockState.Config.OpenedAt) {
		t.Fatal("same opening instant conflicted after timezone/monotonic normalization", again, err)
	}
	bad := cfg
	bad.OpeningCash = "100000"
	if _, e = s.CreateCappedBook(ctx, bad); !errors.Is(e, account.ErrBookConflict) {
		t.Fatal("configuration changed", e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"first", "second"} {
		wg.Go(func() {
			o := account.BookOrder{ID: id, Symbol: "SPY", Quantity: "15", Limit: "100", Side: "buy", Fee: "0", At: at}
			_, e := s.ApplyCappedBook(ctx, cfg.ID, state.Version, account.BookCommand{ID: "reserve-" + id, Kind: "reserve", At: at, Order: &o, Marks: map[string]string{"SPY": "100"}})
			errs <- e
		})
	}
	wg.Wait()
	close(errs)
	n := 0
	for e := range errs {
		if e == nil {
			n++
		}
	}
	if n != 1 {
		t.Fatal("concurrent cap not serialized", n)
	}
	current, e := s.CappedBook(ctx, cfg.ID)
	if e != nil || current.Version != 1 {
		t.Fatal(current, e)
	}
	cmd := current.Events[0]
	again, e := s.ApplyCappedBook(ctx, cfg.ID, 0, cmd)
	if e != nil || again.Version != 1 {
		t.Fatal("retry counted twice", again, e)
	}
	cmd.Order.Limit = "1"
	if _, e = s.ApplyCappedBook(ctx, cfg.ID, 1, cmd); !errors.Is(e, account.ErrBookConflict) {
		t.Fatal("intent changed", e)
	}
	current, e = s.CappedBook(ctx, cfg.ID)
	if e != nil || current.Events[0].Order.Limit != "100" {
		t.Fatal("read modified retained state", current, e)
	}
	marginCfg := account.DefaultCappedConfig("margin-book", "margin-account", account.Margin, at)
	marginState, err := s.CreateCappedBook(ctx, marginCfg)
	if err != nil {
		t.Fatal(err)
	}
	order := account.BookOrder{ID: "a", Symbol: "SPY", Quantity: "40", Limit: "100", Side: "buy", Fee: "0", At: at}
	marginState, err = s.ApplyCappedBook(ctx, marginCfg.ID, marginState.Version, account.BookCommand{ID: "reserve-a", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"SPY": "100"}})
	if err != nil {
		t.Fatal(err)
	}
	order.ID = "b"
	order.Side = "sell"
	if _, err = s.ApplyCappedBook(ctx, marginCfg.ID, marginState.Version, account.BookCommand{ID: "reserve-b", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"SPY": "100"}}); err == nil {
		t.Fatal("independent pending sell netted away a pending buy")
	}
	order.ID = "c"
	order.Side = "buy"
	if _, err = s.ApplyCappedBook(ctx, marginCfg.ID, marginState.Version, account.BookCommand{ID: "reserve-c", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"SPY": "100"}}); err == nil {
		t.Fatal("independent pending buys exceeded capped margin capacity")
	}
	retained, err := s.CappedBook(ctx, marginCfg.ID)
	if err != nil || retained.Version != 1 {
		t.Fatal("refused pending orders changed retained state", retained, err)
	}

}
func TestMemoryCappedBook(t *testing.T) { cappedContracts(t, NewMemory()) }

func sharedBookContracts(t *testing.T, s CappedBookStore) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	parent := account.DefaultCappedConfig("shared-parent", "shared-paper", account.Cash, at)
	if _, err := s.CreateCappedBook(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child := account.CappedConfig{ID: "main-portfolio", SharedParent: parent.ID, BrokerAccountID: parent.BrokerAccountID, Type: account.Cash, OpenedAt: at, OpeningCash: "75", DepositAmount: "0", FundingMode: account.BalanceFunded}
	state, err := s.CreateCappedBook(ctx, child)
	if err != nil || state.Config.SharedParent != parent.ID {
		t.Fatal(state, err)
	}
	if _, err = s.CreateCappedBook(ctx, child); err != nil {
		t.Fatal(err)
	}
	allocation, err := account.SharedAllocation(child, 1_000_000_000, at)
	if err != nil {
		t.Fatal(err)
	}
	state, err = s.ApplyCappedBook(ctx, child.ID, 0, allocation)
	if err != nil || state.Version != 1 {
		t.Fatal("initial allocation", err)
	}
	state, err = s.CappedBook(ctx, child.ID)
	funds, e := account.ReconcileSettlements(state, at, nil)
	if err != nil || e != nil || funds.AvailableMicros != 1_000_000_000 || state.Config.OpeningCash != "75" {
		t.Fatal("allocated child", err, e, funds)
	}
	second := child
	second.ID = "second-main-portfolio"
	if _, err = s.CreateCappedBook(ctx, second); !errors.Is(err, account.ErrBookConflict) {
		t.Fatal("second shared slice", err)
	}
	bad := child
	bad.SharedParent = "missing"
	bad.ID = "bad-parent"
	if _, err = s.CreateCappedBook(ctx, bad); !errors.Is(err, account.ErrBookConflict) {
		t.Fatal("missing parent", err)
	}
	if _, err = s.ApplyCappedBook(ctx, child.ID, state.Version, account.BookCommand{ID: "rebalance", Kind: "rebalance", At: at}); err == nil {
		t.Fatal("shared book accepted generic rebalance")
	}
	parentState, err := s.CappedBook(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	childOrder := account.BookOrder{ID: "entry-concurrent", AllocationID: "allocation-concurrent", SleeveID: "main", StrategyID: "strategy-main", Symbol: "DIA", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at}
	parentOrder := account.BookOrder{ID: "parent-concurrent", Symbol: "DIA", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at}
	var wait sync.WaitGroup
	errs := make(chan error, 2)
	wait.Go(func() {
		_, e := s.ApplyCappedBook(ctx, child.ID, state.Version, account.BookCommand{ID: "reserve-entry-concurrent", Kind: "reserve", At: at, Order: &childOrder, Marks: map[string]string{"DIA": "100"}})
		errs <- e
	})
	wait.Go(func() {
		_, e := s.ApplyCappedBook(ctx, parent.ID, parentState.Version, account.BookCommand{ID: "reserve-parent-concurrent", Kind: "reserve", At: at, Order: &parentOrder, Marks: map[string]string{"DIA": "100"}})
		errs <- e
	})
	wait.Wait()
	close(errs)
	succeeded := 0
	for e := range errs {
		if e == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatal("shared concurrent buys", succeeded)
	}
	state, err = s.CappedBook(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	order := account.BookOrder{ID: "entry-main", AllocationID: "allocation-main", SleeveID: "main", StrategyID: "strategy-main", Symbol: "QQQ", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at}
	state, err = s.ApplyCappedBook(ctx, child.ID, state.Version, account.BookCommand{ID: "reserve-entry-main", Kind: "reserve", At: at, Order: &order, Marks: map[string]string{"QQQ": "100", "DIA": "100"}})
	if err != nil || state.Version < 1 {
		t.Fatal(state, err)
	}
	parentState, err = s.CappedBook(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	parentOrder = account.BookOrder{ID: "parent-qqq", Symbol: "QQQ", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at}
	if _, err = s.ApplyCappedBook(ctx, parent.ID, parentState.Version, account.BookCommand{ID: "reserve-parent-qqq", Kind: "reserve", At: at, Order: &parentOrder, Marks: map[string]string{"QQQ": "100", "DIA": "100"}}); err == nil {
		t.Fatal("parent reserved child symbol")
	}
	parentOrder.ID, parentOrder.Symbol = order.ID, "IWM"
	if _, err = s.ApplyCappedBook(ctx, parent.ID, parentState.Version, account.BookCommand{ID: "reserve-parent-client", Kind: "reserve", At: at, Order: &parentOrder, Marks: map[string]string{"IWM": "100", "DIA": "100"}}); err == nil {
		t.Fatal("parent reused child client order")
	}
	if _, err = s.ApplyCappedBook(ctx, child.ID, state.Version, account.BookCommand{ID: "observe-entry-main", Kind: "risk_observe", At: at.Add(time.Second), Marks: map[string]string{"QQQ": "100", "DIA": "100"}}); err != nil {
		t.Fatal(err)
	}
}

func TestMemorySharedCappedBook(t *testing.T) { sharedBookContracts(t, NewMemory()) }
func TestPostgresContractsCappedBook(t *testing.T) {
	p := timerPostgres(t, "capped_book")
	cappedContracts(t, p)
	ctx := context.Background()
	if _, e := p.pool.Exec(ctx, migrations.CappedBooks); e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"mantik_capped_books", "mantik_capped_book_events"} {
		for _, sql := range []string{"DELETE FROM " + table, "TRUNCATE " + table + " CASCADE"} {
			if _, e := p.pool.Exec(ctx, sql); e == nil {
				t.Fatal("mutable history", sql)
			}
		}
	}
	reopened, e := OpenPostgres(ctx, p.pool.Config().ConnString())
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	state, e := reopened.CappedBook(ctx, "book")
	if e != nil || state.Version != 1 {
		t.Fatal("restart lost book", state, e)
	}
}

func TestPostgresContractsSharedCappedBook(t *testing.T) {
	p := timerPostgres(t, "shared_capped_book")
	sharedBookContracts(t, p)
	ctx := context.Background()
	reader, err := OpenReadOnlyPostgres(ctx, p.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	state, err := reader.CappedBook(ctx, "main-portfolio")
	if err != nil || state.Version < 1 {
		t.Fatal("missing allocated book", err)
	}
	funded := account.CappedPrefix(state, 1)
	funds, err := account.ReconcileSettlements(funded, funded.Config.OpenedAt, nil)
	if err != nil || funds.AvailableMicros != 1_000_000_000 || funded.Config.OpeningCash != "75" {
		t.Fatal("reopened funding", err, funds)
	}
	if _, err := reader.pool.Exec(ctx, "CREATE TABLE forbidden_write (id int)"); err == nil {
		t.Fatal("report connection accepted a write")
	}
}
