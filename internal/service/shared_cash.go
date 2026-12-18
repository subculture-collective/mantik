package service

import (
	"context"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
)

// The parent's assets and its scheduled deposits never become portfolio
// capital. Preserve its cash (including unsettled proceeds), near-term
// deposits and the child's entire cash balance before a new purchase.
// This check must never stand between an existing position and an exit.
func (s StockSupervisor) checkSharedEntry(ctx context.Context, child account.CappedState, order account.BookOrder, costMicros int64, beforePost bool) error {
	id := child.Config.SharedParent
	if id != s.Binding.SharedParent {
		return errStockEntry
	}
	if id == "" {
		return nil
	}
	parent, err := s.Store.CappedBook(ctx, id)
	if err != nil || parent.Config.ID != id || parent.Config.BrokerAccountID != s.Binding.BrokerAccountID ||
		parent.Config.Type != account.Cash || parent.Config.SharedParent != "" ||
		parent.Config.FundingMode != "" && parent.Config.FundingMode != account.SyntheticSchedule {
		return errStockEntry
	}
	positions := map[string]string{}
	floor, err := sharedCashFloor(parent, child, order, s.Now().UTC(), positions)
	if err != nil {
		return err
	}
	check := s.Trader.InspectSharedCash
	if beforePost {
		check = s.Trader.CheckSharedCash
	}
	if err = check(ctx, order.Symbol, floor, costMicros, positions); err != nil {
		return err
	}
	latest, err := s.Store.CappedBook(ctx, id)
	if err != nil || latest.Version != parent.Version {
		return errStockEntry
	}
	return nil
}

func sharedCashFloor(parent, child account.CappedState, order account.BookOrder, at time.Time, positions map[string]string) (int64, error) {
	var total big.Rat
	for _, book := range []account.CappedState{parent, child} {
		// SnapshotCapped needs marks to value inventory. Use retained fills for
		// replay only. No market value or gain contributes to available cash.
		marks := map[string]string{}
		for _, c := range book.Events {
			if c.Fill != nil {
				marks[c.Fill.Symbol] = c.Fill.Price
			}
			if book.Config.ID == parent.Config.ID && c.Order != nil && (c.Order.Symbol == order.Symbol || c.Order.ID == order.ID) {
				return 0, errStockEntry
			}
		}
		snap, err := account.SnapshotCapped(book, marks, at)
		if err != nil || snap.Halted || snap.Risk.Kill || snap.Risk.Paused || snap.Risk.ReduceOnly {
			return 0, errStockEntry
		}
		for _, pending := range snap.Pending {
			if book.Config.ID == parent.Config.ID || pending != order {
				return 0, errStockEntry
			}
		}
		for symbol, qty := range snap.Positions {
			n := stockDecimal(qty)
			if n == nil || n.Sign() < 0 {
				return 0, errStockEntry
			}
			if n.Sign() == 0 {
				continue
			}
			if symbol == order.Symbol || positions[symbol] != "" {
				return 0, errStockEntry
			}
			positions[symbol] = qty
		}
		cash := stockDecimal(snap.Cash)
		if cash == nil || cash.Sign() < 0 {
			return 0, errStockEntry
		}
		total.Add(&total, cash)
		due, err := book.Config.DueDeposits(at.Add(24 * time.Hour))
		if err != nil || snap.Deposits > len(due) {
			return 0, errStockEntry
		}
		for _, d := range due[snap.Deposits:] {
			total.Add(&total, stockDecimal(d.Amount))
		}
	}
	micros, ok := stockMicros(&total)
	if !ok || micros <= 0 {
		return 0, errStockEntry
	}
	return micros, nil
}
