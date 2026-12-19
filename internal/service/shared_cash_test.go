package service

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The regular stock fixture creates the child through this store and the
// supervisor explicitly opts in to its immutable parent.
type sharedFixtureStore struct{ *storage.Memory }

func (m sharedFixtureStore) CreateCappedBook(ctx context.Context, c account.CappedConfig) (account.CappedState, error) {
	parent := account.DefaultCappedConfig("scheduled", c.BrokerAccountID, account.Cash, c.OpenedAt)
	if _, err := m.Memory.CreateCappedBook(ctx, parent); err != nil {
		return account.CappedState{}, err
	}
	c.SharedParent = parent.ID
	return m.Memory.CreateCappedBook(ctx, c)
}

func TestSharedStockRoute(t *testing.T) {
	for _, test := range []struct {
		name   string
		failAt int32
	}{
		{"both checks pass", 0}, {"insufficient before reservation", 1}, {"cash changes before POST", 2}, {"broker reduces effective buying power", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := sharedFixtureStore{storage.NewMemory()}
			var checks atomic.Int32
			f := stockFixtureWithBroker(t, store, func(f *stockFixture, w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v2/account":
					cash := "10000"
					if checks.Load()+1 == test.failAt {
						cash = "100"
					}
					power := "20000"
					if test.failAt == 3 && checks.Load() == 1 {
						power = "0"
					}
					_, _ = fmt.Fprintf(w, `{"id":%q,"status":"ACTIVE","currency":"USD","multiplier":"2","buying_power":"20000","effective_buying_power":%q,"non_marginable_buying_power":"10000","account_blocked":false,"trading_blocked":false,"trade_suspended_by_user":false,"cash":%q}`, f.Binding.BrokerAccountID, power, cash)
				case "/v2/positions":
					_, _ = w.Write([]byte("[]"))
				case "/v2/orders":
					if r.URL.Query().Get("status") != "open" {
						return false
					}
					checks.Add(1)
					_, _ = w.Write([]byte("[]"))
				default:
					return false
				}
				return true
			})
			ctx := t.Context()
			original, err := store.CappedBook(ctx, "scheduled")
			if err != nil {
				t.Fatal(err)
			}
			unbound := f.Binding
			unbound.SharedParent = ""
			if _, err := ReadReservedPortfolio(ctx, store, unbound, f.now); err == nil {
				t.Fatal("unapproved sharing")
			}
			_, err = f.Route(ctx)
			if test.failAt == 0 {
				if err != nil || f.posts.Load() != 1 || checks.Load() != 2 {
					t.Fatalf("route: %v, posts=%d checks=%d", err, f.posts.Load(), checks.Load())
				}
			} else if err == nil || f.posts.Load() != 0 || checks.Load() != min(test.failAt-1, 1) {
				t.Fatalf("refusal: %v posts=%d checks=%d", err, f.posts.Load(), checks.Load())
			}
			after, err := store.CappedBook(ctx, "scheduled")
			if err != nil || after.Version != original.Version {
				t.Fatal("changed parent", err)
			}
			if test.failAt == 1 && readReserved(t, store, f.Binding, f.now).ReservationVersion != 0 {
				t.Fatal("claim retained before cash check")
			}
		})
	}
}

func TestSharedCashFloor(t *testing.T) {
	at := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	parent, err := account.NewCappedState(account.DefaultCappedConfig("parent", "broker", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	child, err := account.NewCappedState(account.CappedConfig{ID: "main", BrokerAccountID: "broker", SharedParent: "parent", Type: account.Cash, FundingMode: account.BalanceFunded, OpeningCash: "75", DepositAmount: "0", OpenedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	order := account.BookOrder{ID: "entry-new", Symbol: "TEST"}
	floor, err := sharedCashFloor(parent, child, order, at, map[string]string{})
	if err != nil || floor != 2_575_000_000 {
		t.Fatalf("expected 2000+500 due tomorrow+75, got %d: %v", floor, err)
	}
	allocation, err := account.SharedAllocation(child.Config, 700_000_000, at)
	if err != nil {
		t.Fatal(err)
	}
	child = applyStock(t, child, allocation)
	floor, err = sharedCashFloor(parent, child, order, at, map[string]string{})
	if err != nil || floor != 3_200_000_000 {
		t.Fatalf("shared allocation omitted from floor %d %v", floor, err)
	}
	parent.Events = append(parent.Events, account.BookCommand{Kind: "reserve", Order: &order})
	if _, err := sharedCashFloor(parent, child, order, at, map[string]string{}); err == nil {
		t.Fatal("parent symbol allowed")
	}
}

// The native book displays nine decimals. At these prices the exact cash
// lies on either side of a microdollar even though both displays match.
func TestSharedCashFractionalFills(t *testing.T) {
	at := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		qty  string
		want int64
	}{
		{"0.999999999", 199_900_001}, {"1.000000001", 199_900_000}, {"1.000000000", 199_900_000},
	} {
		parent := stockBook(t, at)
		buy := stockOrder("buy", "buy", tc.qty, "0.1", "0", at)
		fill := stockFill("fill-buy", buy.ID, "venue-buy", "buy", buy.Quantity, buy.Limit, "0", at)
		parent = applyStock(t, parent,
			account.BookCommand{ID: "reserve-buy", Kind: "reserve", At: at, Order: &buy, Marks: map[string]string{"SPY": "0.1"}},
			account.BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: fill.VenueOrderID},
			account.BookCommand{ID: fill.ID, Kind: "fill", At: at, Fill: &fill, Marks: map[string]string{"SPY": buy.Limit}},
		)
		cfg := parent.Config
		cfg.ID = "child"
		child, err := account.NewCappedState(cfg)
		if err != nil {
			t.Fatal(err)
		}
		positions := map[string]string{}
		got, err := sharedCashFloor(parent, child, account.BookOrder{ID: "entry-new", Symbol: "TEST"}, at, positions)
		if err != nil || got != tc.want || positions["SPY"] != buy.Quantity {
			t.Fatalf("quantity %s: floor=%d err=%v positions=%v", tc.qty, got, err, positions)
		}
	}
}
