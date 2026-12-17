package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// kalshiCapital converts one retained, promoted Kalshi paper sleeve to a
// read-only portfolio statement. It deliberately refuses a mixed book: its
// caller must bind one separately reviewed book to one portfolio policy.
func kalshiCapital(log storage.KalshiBookLog, sleeveID string, at time.Time) (portfolio.Statement, int64, error) {
	at = at.UTC()
	if at.IsZero() || log.Book.ID == "" || log.Book.InitialMicros <= 0 ||
		log.Book.CreatedAt.IsZero() || log.Book.CreatedAt.After(at) || len(log.Sleeves) != 1 {
		return portfolio.Statement{}, 0, errors.New("invalid Kalshi paper-book snapshot")
	}
	for _, command := range log.Commands {
		if command.At.IsZero() || command.At.After(at) {
			return portfolio.Statement{}, 0, errors.New("missing or future Kalshi command time")
		}
		if command.Kind != storage.KalshiBookOpen && command.Kind != storage.KalshiBookFill {
			var clock struct{ At time.Time }
			if err := json.Unmarshal(command.Payload, &clock); err != nil || clock.At.IsZero() || clock.At.After(at) {
				return portfolio.Statement{}, 0, errors.New("invalid Kalshi command payload clock")
			}
		}
	}
	if log.Sleeves[0].ID != sleeveID || log.Sleeves[0].Label != storage.KalshiSleevePromoted || log.Sleeves[0].CapitalMicros <= 0 {
		return portfolio.Statement{}, 0, errors.New("one promoted Kalshi sleeve is required")
	}

	book, err := kalshi.LoadPaperBook(log)
	if err != nil {
		return portfolio.Statement{}, 0, err
	}
	report := book.Report()
	if len(report.Sleeves) != 1 || report.Sleeves[0].ID != sleeveID ||
		report.Sleeves[0].Label != storage.KalshiSleevePromoted || report.Sleeves[0].Recipe != "" ||
		report.Sleeves[0].CapitalMicros != log.Sleeves[0].CapitalMicros || report.UnallocatedMicros < 0 {
		return portfolio.Statement{}, 0, errors.New("unbound Kalshi paper-book report")
	}
	sleeve := report.Sleeves[0].Report
	state, err := book.SleeveState(sleeveID)
	if err != nil {
		return portfolio.Statement{}, 0, err
	}
	deployed, positions, fees, err := kalshiOwnedCost(log.Book.ID, sleeve, state.Settled, at)
	if err != nil {
		return portfolio.Statement{}, 0, err
	}
	commitments, pending, err := kalshiCommitments(log.Book.ID, sleeve.MakerOrders, at)
	if err != nil || pending != sleeve.ReservedMicros {
		return portfolio.Statement{}, 0, errors.New("unreconciled Kalshi maker reserve")
	}
	if sleeve.CashMicros < pending || report.UnallocatedMicros > math.MaxInt64-sleeve.CashMicros {
		return portfolio.Statement{}, 0, errors.New("unreconciled Kalshi cash")
	}
	settled := sleeve.CashMicros + report.UnallocatedMicros
	available := sleeve.CashMicros - pending
	locked := report.UnallocatedMicros
	if report.Paused {
		locked += available
		available = 0
	}
	if settled > math.MaxInt64-deployed {
		return portfolio.Statement{}, 0, errors.New("overflow calculating Kalshi capital")
	}
	return portfolio.Statement{
		Venue: portfolio.Kalshi, AccountID: log.Book.ID, Currency: "USD", AsOf: at,
		Balance:     &portfolio.Balance{NetCapitalMicros: settled + deployed, SettledMicros: settled, AvailableMicros: available, LockedMicros: locked},
		Commitments: append(commitments, positions...),
	}, fees, nil
}

type kalshiHolding struct{ contracts, cost int64 }

func kalshiOwnedCost(bookID string, report kalshi.NotionalReport, settled []string, at time.Time) (int64, []portfolio.Commitment, int64, error) {
	holdings := map[string]kalshiHolding{}
	makers := report.MakerFills
	fees := int64(0)
	for _, fill := range report.Fills {
		if fill.At.IsZero() || fill.At.After(at) || fill.Contracts < 1 || fill.PriceMicros <= 0 || fill.PriceMicros >= 1_000_000 || fill.FeeMicros < 0 || fill.Contracts > math.MaxInt64/fill.PriceMicros {
			return 0, nil, 0, errors.New("invalid Kalshi fill")
		}
		cost := fill.Contracts*fill.PriceMicros + fill.FeeMicros
		if cost < fill.FeeMicros || fees > math.MaxInt64-fill.FeeMicros {
			return 0, nil, 0, errors.New("overflow calculating Kalshi fill cost")
		}
		fees += fill.FeeMicros
		key := fill.MarketTicker + "/" + fill.Side
		if fill.Action == "sell" {
			if err := kalshiRemove(holdings, key, fill.Contracts); err != nil {
				return 0, nil, 0, err
			}
			continue
		}
		if err := kalshiAdd(holdings, key, fill.Contracts, cost); err != nil {
			return 0, nil, 0, err
		}
		// Native replay appends one MakerFill for each maker buy, in order.
		if fill.Maker {
			if len(makers) == 0 || makers[0].OrderID != fill.OrderID {
				return 0, nil, 0, errors.New("missing Kalshi maker fill")
			}
			n := makers[0].NettedContracts
			makers = makers[1:]
			for _, side := range []string{"/yes", "/no"} {
				if err := kalshiRemove(holdings, fill.MarketTicker+side, n); err != nil {
					return 0, nil, 0, err
				}
			}
		}
	}
	for _, ticker := range settled {
		delete(holdings, ticker+"/yes")
		delete(holdings, ticker+"/no")
	}
	deployed := int64(0)
	commitments := []portfolio.Commitment{}
	for _, key := range slices.Sorted(maps.Keys(report.Positions)) {
		quantity := report.Positions[key]
		if quantity == 0 {
			if held, ok := holdings[key]; ok && held.contracts != 0 {
				return 0, nil, 0, errors.New("inexact Kalshi closed position")
			}
			delete(holdings, key)
			continue
		}
		held, ok := holdings[key]
		if !ok || quantity != held.contracts || held.cost < 0 || deployed > math.MaxInt64-held.cost {
			return 0, nil, 0, errors.New("inexact Kalshi owned cost")
		}
		deployed += held.cost
		commitments = append(commitments, portfolio.Commitment{ID: kalshiCommitmentID(bookID, "position", key), OriginalMicros: held.cost, DeployedMicros: held.cost})
		delete(holdings, key)
	}
	if len(makers) != 0 || len(holdings) != 0 || fees != report.FeesMicros {
		return 0, nil, 0, errors.New("unreconciled Kalshi position or fee")
	}
	return deployed, commitments, fees, nil
}

func kalshiAdd(held map[string]kalshiHolding, key string, contracts, cost int64) error {
	v := held[key]
	if contracts < 1 || cost < 0 || v.contracts > math.MaxInt64-contracts || v.cost > math.MaxInt64-cost {
		return errors.New("overflow calculating Kalshi position cost")
	}
	v.contracts, v.cost = v.contracts+contracts, v.cost+cost
	held[key] = v
	return nil
}

func kalshiRemove(held map[string]kalshiHolding, key string, contracts int64) error {
	if contracts == 0 {
		return nil
	}
	v, ok := held[key]
	if !ok || contracts < 0 || contracts > v.contracts {
		return errors.New("unsupported Kalshi closing fill")
	}
	if contracts == v.contracts {
		delete(held, key)
		return nil
	}
	if v.cost > math.MaxInt64/contracts || v.cost*contracts%v.contracts != 0 {
		return errors.New("inexact Kalshi average basis")
	}
	v.cost -= v.cost * contracts / v.contracts
	v.contracts -= contracts
	held[key] = v
	return nil
}

func kalshiCommitments(bookID string, orders []kalshi.MakerIntent, at time.Time) ([]portfolio.Commitment, int64, error) {
	commitments := make([]portfolio.Commitment, 0, len(orders))
	pending := int64(0)
	for _, order := range orders {
		if !order.Active {
			continue
		}
		if order.Order.ID == "" || order.Order.At.After(at) || order.ReservedMicros <= 0 || pending > math.MaxInt64-order.ReservedMicros {
			return nil, 0, errors.New("invalid active Kalshi maker reserve")
		}
		commitments = append(commitments, portfolio.Commitment{ID: kalshiCommitmentID(bookID, "order", order.Order.ID), OriginalMicros: order.ReservedMicros, PendingMicros: order.ReservedMicros})
		pending += order.ReservedMicros
	}
	return commitments, pending, nil
}

func kalshiCommitmentID(bookID, kind, id string) string {
	sum := sha256.Sum256([]byte(bookID + "\x00" + kind + "\x00" + id))
	return "kalshi-" + hex.EncodeToString(sum[:])
}
