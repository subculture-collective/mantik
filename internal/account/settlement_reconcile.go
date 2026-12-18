package account

import (
	"errors"
	"math/big"
	"time"
)

// SettlementEvidence is a point-in-time broker reading. It never adds funds
// to a book. Its only permitted effect is to reduce the locally replayed cash
// that may be used for a new entry.
type SettlementEvidence struct {
	BrokerAccountID string
	SettledMicros   int64
	ObservedAt      time.Time
	Source          string
	MaxAge          time.Duration
}

// SettlementSummary separates cash that can pay for a new cash-account entry
// from sale proceeds still awaiting T+1 settlement and pending entry claims.
// Amounts are USD microdollars and are always rounded down in the account's
// favour.
type SettlementSummary struct {
	AvailableMicros int64
	UnsettledMicros int64
	PendingMicros   int64
	NextSettlement  time.Time
	Source          string
}

func settlementMicros(v *big.Rat) (int64, bool) {
	if v == nil || v.Sign() < 0 {
		return 0, false
	}
	v = new(big.Rat).Mul(v, big.NewRat(1_000_000, 1))
	q := new(big.Int).Quo(v.Num(), v.Denom())
	return q.Int64(), q.IsInt64()
}

func settlementMicrosCeil(v *big.Rat) (int64, bool) {
	if v == nil || v.Sign() < 0 {
		return 0, false
	}
	v = new(big.Rat).Mul(v, big.NewRat(1_000_000, 1))
	q, rem := new(big.Int).QuoRem(v.Num(), v.Denom(), new(big.Int))
	if rem.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Int64(), q.IsInt64()
}

func settlementEvidence(s CappedState, at time.Time, e *SettlementEvidence) (int64, string, error) {
	if e == nil {
		return 0, "book_replay", nil
	}
	maxAge := e.MaxAge
	if maxAge == 0 {
		maxAge = time.Minute
	}
	if e.BrokerAccountID == "" || e.BrokerAccountID != s.Config.BrokerAccountID || e.Source == "" ||
		e.SettledMicros < 0 || maxAge <= 0 || e.ObservedAt.IsZero() || e.ObservedAt.After(at) || at.Sub(e.ObservedAt) > maxAge {
		return 0, "", errors.New("invalid settlement evidence")
	}
	return e.SettledMicros, e.Source, nil
}

// ReconcileSettlements deterministically replays a cash book at at. It needs
// current marks for every retained position because SnapshotCappedExact also
// validates the complete book. The replay itself remains the source of truth.
// A broker observation may lower available cash, never release a local hold or
// make unsettled proceeds spendable early.
func ReconcileSettlements(s CappedState, at time.Time, evidence *SettlementEvidence) (SettlementSummary, error) {
	if s.Config.Type != "" && s.Config.Type != Cash || at.IsZero() {
		return SettlementSummary{}, errors.New("cash book and clock required")
	}
	marks := map[string]string{}
	for _, c := range s.Events {
		for symbol, price := range c.Marks {
			marks[symbol] = price
		}
	}
	// A pending order's bounded limit is a valid conservative mark for a
	// detached accounting replay when no later retained mark exists.
	for _, c := range s.Events {
		if c.Order != nil && marks[c.Order.Symbol] == "" {
			marks[c.Order.Symbol] = c.Order.Limit
		}
	}
	snap, cash, settled, err := SnapshotCappedExact(s, marks, at.UTC())
	if err != nil || snap.Halted {
		if err == nil {
			err = errors.New("halted book")
		}
		return SettlementSummary{}, err
	}
	cashMicros, ok := settlementMicros(cash)
	if !ok {
		return SettlementSummary{}, errors.New("invalid book cash")
	}
	settledMicros, ok := settlementMicros(settled)
	if !ok {
		return SettlementSummary{}, errors.New("invalid settled cash")
	}
	pending := new(big.Rat)
	filledQuantity, paidFee := map[string]*big.Rat{}, map[string]*big.Rat{}
	for _, c := range s.Events {
		if c.Fill == nil {
			continue
		}
		q, qe := bookRat(c.Fill.Quantity)
		f, fe := bookRat(c.Fill.Fee)
		if qe != nil || fe != nil {
			return SettlementSummary{}, errors.New("invalid fill reconciliation")
		}
		if filledQuantity[c.Fill.OrderID] == nil {
			filledQuantity[c.Fill.OrderID], paidFee[c.Fill.OrderID] = new(big.Rat), new(big.Rat)
		}
		filledQuantity[c.Fill.OrderID].Add(filledQuantity[c.Fill.OrderID], q)
		paidFee[c.Fill.OrderID].Add(paidFee[c.Fill.OrderID], f)
	}
	for _, order := range snap.Pending {
		if order.Side != "buy" {
			continue
		}
		quantity, qe := bookRat(order.Quantity)
		price, pe := bookRat(order.Limit)
		fee, fe := bookRat(order.Fee)
		if qe != nil || pe != nil || fe != nil {
			return SettlementSummary{}, errors.New("invalid pending order")
		}
		remaining := new(big.Rat).Set(quantity)
		if filledQuantity[order.ID] != nil {
			remaining.Sub(remaining, filledQuantity[order.ID])
		}
		if remaining.Sign() <= 0 {
			return SettlementSummary{}, errors.New("invalid pending remaining quantity")
		}
		remainingFee := new(big.Rat).Set(fee)
		if paidFee[order.ID] != nil {
			remainingFee.Sub(remainingFee, paidFee[order.ID])
		}
		if remainingFee.Sign() < 0 {
			return SettlementSummary{}, errors.New("invalid pending fee")
		}
		pending.Add(pending, new(big.Rat).Add(new(big.Rat).Mul(remaining, price), remainingFee))
	}
	pendingMicros, ok := settlementMicrosCeil(pending)
	if !ok {
		return SettlementSummary{}, errors.New("invalid pending cash")
	}
	available := settledMicros
	brokerSettled, source, err := settlementEvidence(s, at.UTC(), evidence)
	if err != nil {
		return SettlementSummary{}, err
	}
	if evidence != nil && brokerSettled < available {
		available = brokerSettled
	}
	var next time.Time
	for _, c := range s.Events {
		if c.Fill == nil || c.Fill.Side != "sell" || c.Fill.At.IsZero() {
			continue
		}
		candidate := SettlementDate(c.Fill.At)
		if candidate.After(at.UTC()) && (next.IsZero() || candidate.Before(next)) {
			next = candidate
		}
	}
	return SettlementSummary{AvailableMicros: available, UnsettledMicros: cashMicros - settledMicros, PendingMicros: pendingMicros, NextSettlement: next, Source: source}, nil
}
