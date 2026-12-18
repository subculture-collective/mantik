package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type fillAmounts struct{ gross, fee *big.Rat }

type outcomeSource struct {
	venue   string
	scale   int64
	effects func(pr.History) ([]pr.Effect, error)
	fills   map[string]fillAmounts
}

// Cut before replay. Later commands, including later releases and settlements,
// must not affect validation or pricing of an earlier observation.
func feedbackSource(at time.Time, p FeedbackPolicy, book storage.PositionBook) (outcomeSource, error) {
	s := outcomeSource{fills: map[string]fillAmounts{}}
	if p.Venue == portfolio.Stocks {
		b := book.Stock
		if b.Config.ID != p.Book || b.Config.Type != account.Cash {
			return s, pr.ErrHistory
		}
		for i, c := range b.Events {
			if c.At.After(at) {
				b = account.CappedPrefix(b, i)
				break
			}
		}
		if err := account.ValidateCappedState(b); err != nil {
			return s, err
		}
		s.venue, s.scale = "stock", pr.StockUnitsPerShare
		s.effects = func(h pr.History) ([]pr.Effect, error) { return stockEffects(h, b, at) }
		for _, c := range b.Events {
			if c.Kind != "fill" {
				continue
			}
			f := c.Fill
			gross := new(big.Rat).Mul(stockDecimal(f.Price), stockDecimal(f.Quantity))
			s.fills[f.ID] = fillAmounts{gross, stockDecimal(f.Fee)}
		}
		return s, nil
	}
	log := book.Kalshi
	if log.Book.ID != p.Book {
		return s, pr.ErrHistory
	}
	for i, c := range log.Commands {
		if c.At.After(at) {
			log.Commands, log.Version = log.Commands[:i], int64(i)
			break
		}
	}
	k, err := kalshi.LoadPaperBook(log)
	if err != nil {
		return s, err
	}
	s.venue, s.scale = "kalshi", 1
	s.effects = func(h pr.History) ([]pr.Effect, error) { return kalshiEffects(h, k, log, at) }
	// A missing fee decodes as zero on SimFill. Demand an explicit value,
	// even when the simulator charged nothing.
	index := map[string]int{}
	for _, c := range log.Commands {
		if c.Kind != storage.KalshiBookFill || c.Sleeve != p.Sleeve {
			continue
		}
		var v struct {
			Fill *struct {
				OrderID                string
				Contracts, PriceMicros int64
				FeeMicros              *int64
			}
		}
		if err := json.Unmarshal(c.Payload, &v); err != nil {
			return s, err
		}
		f := v.Fill
		if f == nil {
			continue
		} // maker
		id := fmt.Sprintf("%s/%d", f.OrderID, index[f.OrderID])
		index[f.OrderID]++
		if f.FeeMicros != nil {
			s.fills[id] = fillAmounts{big.NewRat(f.PriceMicros*f.Contracts, 1_000_000), big.NewRat(*f.FeeMicros, 1_000_000)}
		}
	}
	return s, nil
}

// Round down once per reported result, after exact fractional-share math.
// This cannot erase a sub-microdollar loss or round a gain up.
func netMicros(x *big.Rat) (int64, error) {
	n := new(big.Int).Mul(x.Num(), big.NewInt(1_000_000))
	n.Div(n, x.Denom())
	if !n.IsInt64() {
		return 0, errors.New("position result overflow")
	}
	return n.Int64(), nil
}

// Return the remaining average-cost basis separately for operator display.
// Keep it exact even when releasing a fraction of a share.
func (s outcomeSource) measure(h pr.History, at time.Time) (PositionOutcome, *big.Rat, error) {
	b := h.Binding
	entry := b.EntryID()
	var basis, realized, fees big.Rat
	var held int64
	var bid pr.Quote
	var out PositionOutcome
	for _, r := range h.Records {
		if r.Tick.Bid.ID != "" {
			bid = r.Tick.Bid
		}
		for _, f := range r.Effects {
			if f.Terminal {
				continue
			}
			a, ok := s.fills[f.ID]
			if !ok {
				return out, nil, errors.New("missing paper fill costs")
			}
			fees.Add(&fees, a.fee)
			if f.OrderID == entry {
				basis.Add(&basis, a.gross).Add(&basis, a.fee)
				held += f.Quantity
				continue
			}
			released := new(big.Rat).Mul(&basis, big.NewRat(f.Quantity, held))
			realized.Add(&realized, a.gross).Sub(&realized, a.fee).Sub(&realized, released)
			basis.Sub(&basis, released)
			held -= f.Quantity
		}
		out.ReviewedAt = r.Tick.At
		// A late fill of a working day order can follow an earlier flat
		// review. Close only after accounting for every reviewed entry.
		if held == 0 && r.Position.Entered > 0 && r.Position.Entered == h.Records[len(h.Records)-1].Position.Entered {
			out.ClosedAt = r.Position.LastFillAt
			break
		}
	}
	out.OpportunityID, out.AllocationID = b.ID(), b.Allocation
	pos := h.Records[len(h.Records)-1].Position
	out.FirstFillAt = pos.FirstFillAt
	end := out.ClosedAt
	if held > 0 {
		end = at
		if bid.ID != "" && !bid.ObservedAt.Before(pos.LastFillAt) && !bid.ObservedAt.Before(at.Add(-b.Plan.MaxQuoteAge)) {
			value := new(big.Rat).Mul(big.NewRat(held, s.scale), big.NewRat(bid.BidMicros, 1_000_000))
			mark, err := netMicros(value.Sub(value, &basis))
			if err != nil {
				return out, nil, err
			}
			out.MarkedMicros = &mark
		}
	}
	out.Exposure = end.Sub(pos.FirstFillAt)
	var ok bool
	out.FeesMicros, ok = stockMicros(&fees)
	if !ok {
		return out, nil, errors.New("inexact paper fill fees")
	}
	var err error
	out.RealizedMicros, err = netMicros(&realized)
	return out, &basis, err
}
