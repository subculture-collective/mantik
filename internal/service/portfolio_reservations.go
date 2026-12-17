package service

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// The store has already locked both journals. Never re-enter it from the
// writer callback. Reuse the native snapshot's identity and role checks.
type lockedBooks struct{ storage.PortfolioBooks }

func (b lockedBooks) CappedBook(context.Context, string) (account.CappedState, error) {
	return b.Stock, nil
}
func (b lockedBooks) KalshiBookLog(context.Context, string) (storage.KalshiBookLog, error) {
	return b.Kalshi, nil
}
func (b lockedBooks) ForwardTrials(context.Context) ([]forwardtrial.Trial, error) {
	return b.StockTrials, nil
}
func (b lockedBooks) KalshiForwardTrials(context.Context) ([]forwardtrial.KalshiTrial, error) {
	return b.KalshiTrials, nil
}

// The immutable native order takes over the whole obligation, including its
// unfilled remainder. A timeout or an absent order is never proof of release.
type orderKey struct {
	venue portfolio.Venue
	id    string
}

// Index once after the native journals have passed the full snapshot replay.
// A resting Kalshi intent and its taker execution can name the same order.
func nativeOrders(books storage.PortfolioBooks) (map[orderKey]time.Time, error) {
	orders := map[orderKey]time.Time{}
	for _, c := range books.Stock.Events {
		if c.Kind != "reserve" && c.Kind != "portfolio_reserve" {
			continue
		}
		o := c.Order
		if o.Side == "buy" && !o.ReduceOnly {
			orders[orderKey{portfolio.Stocks, o.ID}] = o.At
		}
	}
	for _, c := range books.Kalshi.Commands {
		if c.Kind != storage.KalshiBookOrder {
			continue
		}
		var entry struct{ Order kalshi.SimOrder }
		if err := json.Unmarshal(c.Payload, &entry); err != nil {
			return nil, err
		}
		o := entry.Order
		if o.Action == "buy" {
			orders[orderKey{portfolio.Kalshi, o.ID}] = o.At
		}
	}
	return orders, nil
}

func reservedSnapshot(ctx context.Context, books storage.PortfolioBooks, b PortfolioBinding, j portfolio.Reservations, at time.Time) (PortfolioReadback, error) {
	if at.Before(j.Last) {
		return PortfolioReadback{}, portfolio.ErrReservation
	}
	r, err := ReadPortfolioSnapshot(ctx, lockedBooks{books}, b, at)
	if err != nil {
		return PortfolioReadback{}, err
	}
	orders, err := nativeOrders(books)
	if err != nil {
		return PortfolioReadback{}, err
	}
	r.ReservationVersion = j.Version
	for _, id := range slices.Sorted(maps.Keys(j.ByOpportunity)) {
		v := j.ByOpportunity[id]
		if v.Status == "cancelled" || v.Status == "expired" {
			continue
		}
		if native, exists := orders[orderKey{v.Venue, v.OrderID}]; exists {
			if v.DispatchedAt.IsZero() || native.Before(v.DispatchedAt) || !native.Before(v.ExpiresAt) {
				return PortfolioReadback{}, portfolio.ErrReservation
			}
			continue
		}
		st := &r.Stocks.Statement
		if v.Venue == portfolio.Kalshi {
			st = &r.Kalshi.Statement
		}
		if st.Balance.AvailableMicros < v.AmountMicros {
			return PortfolioReadback{}, portfolio.ErrReservation
		}
		st.Balance.AvailableMicros -= v.AmountMicros
		st.Commitments = append(st.Commitments, portfolio.Commitment{ID: "claim-" + v.ApprovalSHA256, OriginalMicros: v.AmountMicros, PendingMicros: v.AmountMicros})
	}
	capital, err := portfolio.Reconcile(b.Budget, []portfolio.Statement{r.Stocks.Statement, r.Kalshi.Statement}, at)
	if err != nil {
		return PortfolioReadback{}, err
	}
	r.Capital = &capital
	r.SHA256 = ""
	r.SHA256, err = strategygate.Hash(r)
	if err != nil {
		return PortfolioReadback{}, err
	}
	return r, nil
}

// ReadReservedPortfolio supplies the versioned allocation input. It includes
// claims that have not yet reached the native journals.
func ReadReservedPortfolio(ctx context.Context, store storage.ReservationStore, b PortfolioBinding, at time.Time) (PortfolioReadback, error) {
	var result PortfolioReadback
	if store == nil {
		return result, portfolio.ErrReservation
	}
	hash, err := strategygate.Hash(b)
	if err != nil {
		return result, err
	}
	_, err = store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, func(rows []portfolio.Record, books storage.PortfolioBooks) (portfolio.Record, error) {
		j, err := portfolio.ReplayReservations(b.Budget.ID, b.PolicyVersion, hash, rows)
		if err != nil {
			return portfolio.Record{}, err
		}
		result, err = reservedSnapshot(ctx, books, b, j, at.UTC())
		return portfolio.Record{}, err
	})
	if err != nil {
		return PortfolioReadback{}, err
	}
	return result, nil
}

// ApplyPortfolioReservation serializes a finalized approval or lifecycle event.
// The caller supplies a trusted clock and immutable approval reference. This
// function neither selects a strategy nor submits an order.
func ApplyPortfolioReservation(ctx context.Context, store storage.ReservationStore, b PortfolioBinding, c portfolio.ReservationCommand, clock func() time.Time) (portfolio.Record, error) {
	var result portfolio.Record
	if store == nil || clock == nil {
		return result, portfolio.ErrReservation
	}
	hash, err := strategygate.Hash(b)
	if err != nil {
		return result, err
	}
	c.Terms.ExpiresAt = c.Terms.ExpiresAt.UTC()
	c.Terms.SnapshotAt = c.Terms.SnapshotAt.UTC()
	_, err = store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, func(rows []portfolio.Record, books storage.PortfolioBooks) (portfolio.Record, error) {
		var none portfolio.Record
		j, err := portfolio.ReplayReservations(b.Budget.ID, b.PolicyVersion, hash, rows)
		if err != nil {
			return none, err
		}
		if old, ok := j.Retry(c.ID); ok {
			if old.Command != c {
				return none, portfolio.ErrReservation
			}
			result = old
			return none, nil
		}
		at := clock().UTC()
		result = portfolio.Record{PortfolioID: b.Budget.ID, PolicyVersion: b.PolicyVersion, BindingSHA256: hash, At: at, Command: c}
		if c.Kind == "reserve" {
			t := c.Terms
			if t.SnapshotAt.After(at) || at.Sub(t.SnapshotAt) > b.Budget.MaxAge {
				return none, portfolio.ErrReservation
			}
			snap, err := reservedSnapshot(ctx, books, b, j, t.SnapshotAt)
			if err != nil {
				return none, err
			}
			if snap.SHA256 != t.SnapshotSHA256 {
				return none, portfolio.ErrReservation
			}
		}
		if err := j.Advance(result); err != nil {
			return none, err
		}
		if c.Kind == "reserve" || c.Kind == "dispatch" {
			// Re-evaluate marks, ownership and the current cash ceiling after
			// taking both locks. A pending dispatch must not already exist.
			r, err := reservedSnapshot(ctx, books, b, j, at)
			if err != nil {
				return none, err
			}
			v := j.ByOpportunity[c.OpportunityID]
			if c.Kind == "dispatch" {
				orders, e := nativeOrders(books)
				if _, exists := orders[orderKey{v.Venue, v.OrderID}]; e != nil || exists {
					return none, portfolio.ErrReservation
				}
			}
			cap := r.Capital.Stocks
			if v.Venue == portfolio.Kalshi {
				cap = r.Capital.Kalshi
			}
			if r.Capital.DeficitMicros > 0 || cap.DeficitMicros > 0 {
				return none, portfolio.ErrReservation
			}
		}
		return result, nil
	})
	if err != nil {
		return portfolio.Record{}, err
	}
	return result, nil
}
