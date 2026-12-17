// Package portfolio reconciles one paper budget against separate venue books.
// All amounts are integer millionths of a US dollar. No function reserves cash.
package portfolio

import (
	"errors"
	"math"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
)

// Venue identifies an independent settlement ledger.
type Venue string

const (
	Stocks Venue = "stocks"
	Kalshi Venue = "kalshi"
)

// Budget supplies all limits. Venue limits overlap within the shared budget.
type Budget struct {
	ID, Currency                        string
	AuthorizedMicros, ReserveMicros     int64
	StockLimitMicros, KalshiLimitMicros int64
	MaxAge                              time.Duration
}

// Commitment partitions one original reservation. A fill moves cost from
// Pending to Deployed. Released includes cancellations and closed cost.
type Commitment struct {
	ID                                                            string
	OriginalMicros, PendingMicros, DeployedMicros, ReleasedMicros int64
}

// Balance reports settled cash before pending reservations and other locks.
// NetCapital is funding adjusted for realized results, at cost.
type Balance struct {
	NetCapitalMicros, SettledMicros, UnsettledMicros int64
	AvailableMicros, LockedMicros                    int64
	BuyingPowerMicros, MarginMicros                  int64
}

// Statement is one atomic observation. Currency, account and AsOf apply to
// every commitment as well as the balance. An empty book needs an empty slice.
type Statement struct {
	Venue               Venue
	AccountID, Currency string
	AsOf                time.Time
	Balance             *Balance
	Commitments         []Commitment
}

// VenueCapital reports the maximum increase if the other venue takes nothing.
type VenueCapital struct {
	AccountID                     string
	AsOf                          time.Time
	Balance                       Balance
	DeployedMicros, PendingMicros int64
	DeficitMicros, CapacityMicros int64
}

// Snapshot keeps unused budget separate from spendable venue cash.
type Snapshot struct {
	Budget                           Budget
	At                               time.Time
	Stocks, Kalshi                   VenueCapital
	UncommittedMicros, DeficitMicros int64
}

// Fits checks the gross increases together. A reduction needs no capacity
// and cannot fund another entry before a new statement reflects the release.
func (s Snapshot) Fits(stockMicros, kalshiMicros int64) bool {
	return stockMicros >= 0 && kalshiMicros >= 0 &&
		stockMicros <= s.Stocks.CapacityMicros && kalshiMicros <= s.Kalshi.CapacityMicros &&
		stockMicros <= s.UncommittedMicros && kalshiMicros <= s.UncommittedMicros-stockMicros
}

// Reconcile validates both books at the caller's clock without modifying them.
// An overrun is reportable state. Invalid evidence returns no usable snapshot.
func Reconcile(b Budget, books []Statement, at time.Time) (Snapshot, error) {
	at = at.UTC()
	if !paperaccount.ID.MatchString(b.ID) || b.Currency != "USD" || b.AuthorizedMicros <= 0 ||
		b.ReserveMicros < 0 || b.ReserveMicros > b.AuthorizedMicros ||
		b.StockLimitMicros < 0 || b.KalshiLimitMicros < 0 || b.MaxAge <= 0 || !validTime(at) {
		return Snapshot{}, errors.New("invalid paper budget or clock")
	}
	if len(books) != 2 || books[0].AccountID == books[1].AccountID {
		return Snapshot{}, errors.New("two independent paper accounts required")
	}
	stock, kalshi := books[0], books[1]
	if stock.Venue == Kalshi {
		stock, kalshi = kalshi, stock
	}
	if stock.Venue != Stocks || kalshi.Venue != Kalshi {
		return Snapshot{}, errors.New("one stock and one Kalshi statement required")
	}

	seen := make(map[string]bool)
	stocks, err := reconcileVenue(b, stock, at, b.StockLimitMicros, seen)
	if err != nil {
		return Snapshot{}, err
	}
	contracts, err := reconcileVenue(b, kalshi, at, b.KalshiLimitMicros, seen)
	if err != nil {
		return Snapshot{}, err
	}
	used := stocks.DeployedMicros + stocks.PendingMicros
	other := contracts.DeployedMicros + contracts.PendingMicros
	if other > math.MaxInt64-used {
		return Snapshot{}, errors.New("combined paper exposure overflow")
	}
	remaining := b.AuthorizedMicros - b.ReserveMicros - (used + other)
	s := Snapshot{Budget: b, At: at, Stocks: stocks, Kalshi: contracts}
	s.DeficitMicros = max(0, -remaining)
	s.UncommittedMicros = max(0, remaining)
	s.Stocks.CapacityMicros = min(s.Stocks.CapacityMicros, s.UncommittedMicros)
	s.Kalshi.CapacityMicros = min(s.Kalshi.CapacityMicros, s.UncommittedMicros)
	return s, nil
}

func reconcileVenue(b Budget, book Statement, at time.Time, limit int64, seen map[string]bool) (VenueCapital, error) {
	asOf := book.AsOf.UTC()
	if !paperaccount.ID.MatchString(book.AccountID) || book.Currency != b.Currency ||
		!validTime(asOf) || asOf.After(at) || asOf.Before(at.Add(-b.MaxAge)) || book.Balance == nil || book.Commitments == nil {
		return VenueCapital{}, errors.New("missing, stale or invalid paper statement")
	}
	v := VenueCapital{AccountID: book.AccountID, AsOf: asOf, Balance: *book.Balance}
	for _, c := range book.Commitments {
		if !paperaccount.ID.MatchString(c.ID) || seen[c.ID] || c.OriginalMicros <= 0 ||
			!partitions(c.OriginalMicros, c.PendingMicros, c.DeployedMicros, c.ReleasedMicros) {
			return VenueCapital{}, errors.New("invalid or duplicate paper commitment")
		}
		seen[c.ID] = true
		if c.PendingMicros > math.MaxInt64-v.PendingMicros || c.DeployedMicros > math.MaxInt64-v.DeployedMicros {
			return VenueCapital{}, errors.New("paper exposure overflow")
		}
		v.PendingMicros += c.PendingMicros
		v.DeployedMicros += c.DeployedMicros
	}
	cash := v.Balance
	if cash.BuyingPowerMicros < 0 || cash.MarginMicros < 0 ||
		!partitions(cash.SettledMicros, cash.AvailableMicros, cash.LockedMicros, v.PendingMicros) ||
		!partitions(cash.NetCapitalMicros, cash.SettledMicros, cash.UnsettledMicros, v.DeployedMicros) {
		return VenueCapital{}, errors.New("unreconciled paper balance")
	}
	// Both components now fit within this book's net capital.
	used := v.DeployedMicros + v.PendingMicros
	v.DeficitMicros = max(0, used-limit)
	v.CapacityMicros = min(cash.AvailableMicros, max(0, limit-used))
	return v, nil
}

func validTime(t time.Time) bool {
	return !t.IsZero() && t.Year() >= 1 && t.Year() <= 9999
}

// Subtract only known nonnegative parts that fit, so a wrapped sum cannot pass.
func partitions(total int64, parts ...int64) bool {
	for _, part := range parts {
		if part < 0 || part > total {
			return false
		}
		total -= part
	}
	return total == 0
}
