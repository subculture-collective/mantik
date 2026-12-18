package service

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const testStockMicros = int64(1_000_000)

func stockBook(t *testing.T, at time.Time) account.CappedState {
	t.Helper()
	cfg := account.DefaultCappedConfig("stock-book", "stock-account", account.Cash, at.Add(-time.Minute))
	cfg.FundingMode, cfg.OpeningCash, cfg.DepositAmount, cfg.EveryWeeks = account.BalanceFunded, "100", "0", 0
	s, err := account.NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func applyStock(t *testing.T, s account.CappedState, commands ...account.BookCommand) account.CappedState {
	t.Helper()
	var err error
	for _, c := range commands {
		s, err = account.ApplyCappedCommand(s, c)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
	}
	return s
}

func stockOrder(id, side, quantity, limit, fee string, at time.Time) account.BookOrder {
	return account.BookOrder{ID: id, Symbol: "SPY", Quantity: quantity, Limit: limit, Fee: fee,
		Side: side, AllocationID: "allocation", SleeveID: "sleeve", StrategyID: "strategy", At: at}
}

func stockFill(id, order, venue, side, quantity, price, fee string, at time.Time) account.BookFill {
	return account.BookFill{ID: id, OrderID: order, VenueOrderID: venue, Symbol: "SPY", Quantity: quantity,
		Price: price, Fee: fee, Side: side, At: at, SourceSHA256: strings.Repeat("a", 64)}
}

func TestStockCapitalTracksFractionalFillPendingRemainderAndRelease(t *testing.T) {
	at := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	s := stockBook(t, at)
	buy := stockOrder("buy", "buy", "1.5", "10", "0.03", at)
	fill := stockFill("buy-fill", buy.ID, "venue-buy", "buy", "0.5", "9", "0.01", at.Add(time.Second))
	s = applyStock(t, s,
		account.BookCommand{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: map[string]string{"SPY": "10"}},
		account.BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: fill.VenueOrderID},
		account.BookCommand{ID: fill.ID, Kind: "fill", At: at.Add(2 * time.Second), Fill: &fill, Marks: map[string]string{"SPY": "9"}},
	)

	statement, paidFees, err := stockCapital(s, at.Add(2*time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := portfolio.Statement{Venue: portfolio.Stocks, AccountID: "stock-account", Currency: "USD", AsOf: at.Add(2 * time.Second),
		Balance:     &portfolio.Balance{NetCapitalMicros: 100 * testStockMicros, SettledMicros: 95_490_000, AvailableMicros: 85_470_000},
		Commitments: []portfolio.Commitment{{ID: "stock-" + buy.ID, OriginalMicros: 15_030_000, DeployedMicros: 4_510_000, PendingMicros: 10_020_000, ReleasedMicros: 500_000}}}
	if !reflect.DeepEqual(statement, want) || paidFees != 10_000 {
		t.Fatalf("statement = %+v, paid fees = %d; want %+v, %d", statement, paidFees, want, int64(10_000))
	}

	s = applyStock(t, s, account.BookCommand{ID: "release-buy", Kind: "release", At: at.Add(3 * time.Second), OrderID: buy.ID, VenueOrderID: fill.VenueOrderID})
	statement, paidFees, err = stockCapital(s, at.Add(3*time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got := statement.Commitments; len(got) != 1 || got[0].PendingMicros != 0 || got[0].DeployedMicros != 4_510_000 || got[0].ReleasedMicros != 10_520_000 || paidFees != 10_000 {
		t.Fatalf("released partial fill = %+v, fees = %d", statement, paidFees)
	}
}

func TestStockCapitalSettlesSalesAndRejectsStaleOrInexactSource(t *testing.T) {
	at := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	s := stockBook(t, at)
	buy := stockOrder("buy", "buy", "1", "10", "0", at)
	buyFill := stockFill("buy-fill", buy.ID, "venue-buy", "buy", "1", "10", "0", at)
	sellAt := at.Add(time.Second)
	sell := stockOrder("sell", "sell", "0.5", "11", "0.02", sellAt)
	sellFill := stockFill("sell-fill", sell.ID, "venue-sell", "sell", "0.5", "11", "0.01", sellAt)
	s = applyStock(t, s,
		account.BookCommand{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: map[string]string{"SPY": "10"}},
		account.BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: buyFill.VenueOrderID},
		account.BookCommand{ID: buyFill.ID, Kind: "fill", At: at, Fill: &buyFill, Marks: map[string]string{"SPY": "10"}},
		account.BookCommand{ID: "release-buy", Kind: "release", At: sellAt, OrderID: buy.ID, VenueOrderID: buyFill.VenueOrderID},
		account.BookCommand{ID: "reserve-sell", Kind: "reserve", At: sellAt, Order: &sell, Marks: map[string]string{"SPY": "11"}},
		account.BookCommand{ID: "bind-sell", Kind: "bind", At: sellAt, OrderID: sell.ID, VenueOrderID: sellFill.VenueOrderID},
		account.BookCommand{ID: sellFill.ID, Kind: "fill", At: sellAt, Fill: &sellFill, Marks: map[string]string{"SPY": "11"}},
		account.BookCommand{ID: "release-sell", Kind: "release", At: sellAt.Add(time.Second), OrderID: sell.ID, VenueOrderID: sellFill.VenueOrderID},
	)

	rows, err := managedResults(storage.PositionBook{Stock: s, Kalshi: kalshiCapitalLog(t, at, false)}, "promoted", sellAt.Add(2*time.Second))
	if err != nil || len(rows) != 1 || rows[0].NetMicros != 490_000 {
		t.Fatal("managed partial sale", rows, err)
	}
	before, fees, err := stockCapital(s, sellAt.Add(2*time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if before.Balance.UnsettledMicros != 5_490_000 || before.Balance.SettledMicros != 90_000_000 || before.Commitments[0].DeployedMicros != 5*testStockMicros || fees != 10_000 {
		t.Fatalf("unsettled partial sale = %+v, fees = %d", before, fees)
	}

	if _, _, err = stockCapital(s, sellAt.Add(2*time.Second), time.Second); err == nil {
		t.Fatal("stale source accepted")
	}
	settledAt := account.SettlementDate(sellAt).Add(6 * time.Hour)
	s = applyStock(t, s, account.BookCommand{ID: "mark-settled", Kind: "risk_observe", At: settledAt, Marks: map[string]string{"SPY": "11"}})
	after, _, err := stockCapital(s, settledAt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if after.Balance.UnsettledMicros != 0 || after.Balance.SettledMicros != 95_490_000 {
		t.Fatalf("settled partial sale = %+v", after.Balance)
	}
	inexact := stockBook(t, at)
	odd := stockOrder("odd", "buy", "0.000000001", "0.0000001", "0", at)
	inexact = applyStock(t, inexact, account.BookCommand{ID: "reserve-odd", Kind: "reserve", At: at, Order: &odd, Marks: map[string]string{"SPY": "0.0000001"}})
	if _, _, err = stockCapital(inexact, at, time.Minute); err == nil {
		t.Fatal("sub-micro money accepted")
	}
}

func TestStockCapitalExcludesOtherFundingAndLocksHaltedCash(t *testing.T) {
	at := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	cfg := account.DefaultCappedConfig("fixture", "paper", account.Cash, at)
	s, err := account.NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = stockCapital(s, at, time.Minute); err == nil {
		t.Fatal("scheduled book accepted")
	}
	s = applyStock(t, stockBook(t, at), account.BookCommand{ID: "stop", Kind: "halt", At: at})
	st, _, err := stockCapital(s, at, time.Minute)
	if err != nil || st.Balance.AvailableMicros != 0 || st.Balance.LockedMicros != 100_000_000 {
		t.Fatal("halt", st, err)
	}
}

func TestStockCapitalSubMicroFillRemainders(t *testing.T) {
	at := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	buy := stockOrder("buy", "buy", "1", "10", "0", at)
	first := stockFill("first", buy.ID, "venue-buy", "buy", "0.333333333", "10", "0", at)
	marks := map[string]string{"SPY": "10"}
	s := applyStock(t, stockBook(t, at),
		account.BookCommand{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: marks},
		account.BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: first.VenueOrderID},
		account.BookCommand{ID: first.ID, Kind: "fill", At: at, Fill: &first, Marks: marks})
	check := func(available, pending, deployed, released int64) {
		t.Helper()
		st, fees, err := stockCapital(s, at, time.Minute)
		if err != nil || fees != 0 || len(st.Commitments) != 1 {
			t.Fatal(err, fees, st.Commitments)
		}
		c := st.Commitments[0]
		if c.OriginalMicros != 10_000_000 || c.PendingMicros != pending || c.DeployedMicros != deployed || c.ReleasedMicros != released || st.Balance.AvailableMicros != available || st.Balance.SettledMicros != available+pending {
			t.Fatalf("claim=%+v balance=%+v", c, st.Balance)
		}
	}
	check(89_999_999, 6_666_667, 3_333_333, 0)
	last := stockFill("last", buy.ID, first.VenueOrderID, "buy", "0.666666667", "9.999", "0", at)
	s = applyStock(t, s, account.BookCommand{ID: last.ID, Kind: "fill", At: at, Fill: &last, Marks: marks})
	check(90_000_666, 0, 9_999_334, 666)
}

func TestStockMicrosBounds(t *testing.T) {
	for _, amount := range []string{"-0.000000001", "9223372036854.775808"} {
		if _, ok := stockMicrosFloor(stockDecimal(amount)); ok {
			t.Fatal(amount)
		}
		if _, ok := stockMicrosCeil(stockDecimal(amount)); ok {
			t.Fatal(amount)
		}
	}
	v := stockDecimal("9223372036854.775807001")
	if _, ok := stockMicrosCeil(v); ok {
		t.Fatal("ceiling overflow")
	}
	if n, ok := stockMicrosFloor(v); !ok || n != 1<<63-1 {
		t.Fatal(n, ok)
	}
}
