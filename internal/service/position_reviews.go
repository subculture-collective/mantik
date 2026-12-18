package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// ReconcilePaperPositions catches up missed fills and due deadlines at a
// supplied clock. An invalid book cannot hold up protection for another.
// It starts no scheduler and delivers no orders.
func ReconcilePaperPositions(ctx context.Context, store storage.PositionReviews, at time.Time) (map[string]pr.Record, error) {
	bindings, err := store.PositionBindings(ctx)
	if err != nil {
		return nil, err
	}
	changed := map[string]pr.Record{}
	var failures []error
	for _, b := range bindings {
		h, err := store.ReviewPosition(ctx, b, 0, nil)
		if err == nil {
			h, err = ReviewPaperPosition(ctx, store, b, len(h.Records), pr.Tick{At: at}, nil)
		}
		if errors.Is(err, pr.ErrIdle) {
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("review %s: %w", b.ID(), err))
			continue
		}
		changed[b.ID()] = h.Records[len(h.Records)-1]
	}
	return changed, errors.Join(failures...)
}

// ReviewPaperPosition binds before entry, then consumes only effects found in
// the fenced native journal. No model, allocator, broker or outcome dependency.
func ReviewPaperPosition(ctx context.Context, store storage.PositionReviews, b pr.Binding, version int, t pr.Tick, marks map[string]string) (pr.History, error) {
	return store.ReviewPosition(ctx, b, version, func(h pr.History, book storage.PositionBook) (pr.Record, error) {
		if b.Plan.Market.Venue == "stock" {
			effects, err := stockEffects(h, book.Stock, t.At)
			if err != nil {
				return pr.Record{}, err
			}
			r, err := h.Advance(t, effects)
			if err != nil || r.Request.ID == "" {
				return r, err
			}
			order := stockReduction(b, r.Request)
			prices := maps.Clone(marks)
			if prices == nil {
				prices = map[string]string{}
			}
			prices[order.Symbol] = order.Limit
			if !stockCovered(book.Stock, h, r.Request) || account.CheckReservedOrder(book.Stock, order, prices) != nil {
				return r.DeferReduction(), nil
			}
			return r, nil
		}
		k, err := kalshi.LoadPaperBook(book.Kalshi)
		if err != nil {
			return pr.Record{}, err
		}
		return reviewKalshiPosition(h, k, book.Kalshi, t)
	})
}

func reviewKalshiPosition(h pr.History, k *kalshi.PaperBook, log storage.KalshiBookLog, t pr.Tick) (pr.Record, error) {
	b := h.Binding
	effects, err := kalshiEffects(h, k, log, t.At)
	if err != nil {
		return pr.Record{}, err
	}
	r, err := h.Advance(t, effects)
	m := b.Plan.Market
	if err == nil && r.Request.ID != "" {
		// A funded taker releases its entire unfilled balance. Do not
		// immediately reprice that balance from the same pre-sale quote.
		if b.KalshiContracts > 0 {
			bid := t.Bid
			for i := len(h.Records) - 1; bid.ID == "" && i >= 0; i-- {
				bid = h.Records[i].Tick.Bid
			}
			for _, f := range effects {
				if f.Terminal && bid.ObservedAt.Before(f.AvailableAt) {
					return r.DeferReduction(), nil
				}
			}
		}
		_, _, _, exists := k.TakerExecution(b.Sleeve, r.Request.ID)
		if exists || !k.CoversSale(b.Sleeve, m.Instrument, m.Side, r.Position.PendingExit) {
			return r.DeferReduction(), nil
		}
	}
	return r, err
}

// The account already subtracts working sells. Include earlier requests
// awaiting reservation as well, without subtracting a live sell twice.
func stockCovered(s account.CappedState, h pr.History, x pr.Reduction) bool {
	reserved := map[string]bool{}
	for _, c := range s.Events {
		if c.Kind == "reserve" || c.Kind == "portfolio_reserve" {
			reserved[c.Order.ID] = true
		}
	}
	if reserved[x.ID] {
		return false
	}
	needed := x.Quantity
	for _, r := range h.Records {
		if r.Request.ID != x.ID && !reserved[r.Request.ID] {
			needed += r.Request.Quantity
		}
	}
	free, err := account.SleeveAvailable(s, h.Binding.Sleeve, h.Binding.Plan.Market.Instrument)
	return err == nil && free.Cmp(big.NewRat(needed, pr.StockUnitsPerShare)) >= 0
}

func stockReduction(b pr.Binding, x pr.Reduction) account.BookOrder {
	return account.BookOrder{
		ID: x.ID, AllocationID: b.Allocation, StrategyID: b.Decision.Proposal.Opportunity.StrategyID,
		SleeveID: b.Sleeve, Symbol: b.Plan.Market.Instrument, At: x.At, ReduceOnly: true, Side: "sell", Fee: "0",
		Quantity: big.NewRat(x.Quantity, pr.StockUnitsPerShare).FloatString(9),
		Limit:    big.NewRat(x.LimitMicros, 1_000_000).FloatString(2),
	}
}

func scaledDecimal(text string, scale int64) (int64, error) {
	n, ok := new(big.Rat).SetString(text)
	if !ok {
		return 0, pr.ErrHistory
	}
	n.Mul(n, big.NewRat(scale, 1))
	if !n.IsInt() || !n.Num().IsInt64() || n.Sign() <= 0 {
		return 0, pr.ErrHistory
	}
	return n.Num().Int64(), nil
}

func entryTerms(b pr.Binding, at time.Time, limit int64) bool {
	d := b.Decision
	return !at.Before(d.At) && tradeproposal.Evaluate(at, d.Proposal, d.Evidence, d.Quote).Status == tradeproposal.Eligible &&
		limit >= d.Proposal.MinPriceMicros && limit <= d.Proposal.MaxPriceMicros
}

func stockEffects(h pr.History, s account.CappedState, at time.Time) ([]pr.Effect, error) {
	b := h.Binding
	p := b.Decision.Proposal
	if s.Config.ID != b.Book || s.Config.OpenedAt.After(b.Decision.At) {
		return nil, pr.ErrHistory
	}
	entry := b.EntryID()
	funded := b.StockNanos
	if funded == 0 {
		funded = p.Quantity.Units*pr.StockUnitsPerShare + p.Quantity.Nanos
	}
	exits := map[string]account.BookOrder{}
	for _, r := range h.Records {
		if r.Request.ID != "" {
			exits[r.Request.ID] = stockReduction(b, r.Request)
		}
	}
	var effects []pr.Effect
	sources := map[string]bool{}
	var reserved bool
	for _, c := range s.Events {
		if c.At.After(at) {
			return nil, pr.ErrHistory
		}
		switch c.Kind {
		case "reserve", "portfolio_reserve":
			o := *c.Order
			if o.ID == entry {
				qty, err := scaledDecimal(o.Quantity, pr.StockUnitsPerShare)
				limit, le := scaledDecimal(o.Limit, 1_000_000)
				if len(h.Records) == 0 || err != nil || le != nil ||
					o.Side != "buy" || o.ReduceOnly || o.SleeveID != b.Sleeve ||
					o.StrategyID != p.Opportunity.StrategyID || o.AllocationID != b.Allocation ||
					o.Symbol != b.Plan.Market.Instrument || qty != funded ||
					!entryTerms(b, o.At, limit) {
					return nil, pr.ErrHistory
				}
				reserved = true
			} else if x, ok := exits[o.ID]; ok {
				// A retained request can be dispatched later, including after
				// restart. Only its native reservation clock may advance.
				if b.StockNanos > 0 && o.At.After(x.At) {
					x.At = o.At
				}
				if x != o {
					return nil, pr.ErrHistory
				}
			}
		case "fill":
			f := c.Fill
			if _, ok := exits[f.OrderID]; !ok && f.OrderID != entry {
				continue
			}
			qty, err := scaledDecimal(f.Quantity, pr.StockUnitsPerShare)
			if err != nil || !reserved || sources[f.SourceSHA256] {
				return nil, pr.ErrHistory
			}
			sources[f.SourceSHA256] = true
			belowFloor := false
			if f.OrderID == entry {
				price, err := scaledDecimal(f.Price, 1_000_000_000)
				belowFloor = price < p.MinPriceMicros*1000
				if err != nil || belowFloor && b.StockNanos == 0 || price > p.MaxPriceMicros*1000 {
					return nil, pr.ErrHistory
				}
			}
			effects = append(effects, pr.Effect{ID: f.ID, OrderID: f.OrderID, At: f.At, AvailableAt: c.At, Quantity: qty, Source: f.SourceSHA256, BelowFloor: belowFloor})
		case "release", "reject":
			if _, ok := exits[c.OrderID]; ok {
				effects = append(effects, pr.Effect{ID: c.ID, OrderID: c.OrderID, At: c.At, AvailableAt: c.At, Terminal: true, Source: c.Kind})
			}
		}
	}
	return effects, nil
}

func kalshiEffects(h pr.History, k *kalshi.PaperBook, log storage.KalshiBookLog, at time.Time) ([]pr.Effect, error) {
	b := h.Binding
	m := b.Plan.Market
	var effects []pr.Effect
	// Takers execute once. Keep their original journal order, even if an
	// earlier request reached the simulator after a later one.
	exits := map[string]pr.Reduction{}
	for _, r := range h.Records {
		if r.Request.ID != "" {
			exits[r.Request.ID] = r.Request
		}
	}
	contracts := b.KalshiContracts
	if contracts == 0 {
		contracts = b.Decision.Proposal.Quantity.Units
	}
	var held int64
	opened, resting := false, false
	for _, c := range log.Commands {
		if c.Kind == storage.KalshiBookOpen && c.Sleeve == b.Sleeve && !c.At.After(b.Decision.At) {
			opened = true
		}
		if c.At.After(at) {
			return nil, pr.ErrHistory
		}
		if held > 0 && c.Kind == storage.KalshiBookSettlement && c.Sleeve == b.Sleeve {
			var result struct {
				MarketTicker string `json:"market_ticker"`
				At           time.Time
			}
			if err := json.Unmarshal(c.Payload, &result); err != nil || result.At.After(at) || !result.At.Truncate(time.Microsecond).Equal(c.At) {
				return nil, pr.ErrHistory
			}
			if result.MarketTicker == m.Instrument {
				effects = append(effects, pr.Effect{ID: b.EntryID() + "/settled", Source: c.Evidence[0], At: result.At, AvailableAt: result.At, Terminal: true, Settlement: true})
				held = 0
			}
		}
		if resting && c.Kind == storage.KalshiBookFill && c.Sleeve == b.Sleeve {
			var row struct {
				Fill *kalshi.MakerFill `json:"maker_fill"`
			}
			if err := json.Unmarshal(c.Payload, &row); err != nil {
				return nil, err
			}
			if f := row.Fill; f != nil && f.OrderID == b.EntryID() {
				if !b.Decision.Proposal.PostOnly || f.NettedContracts != 0 || len(f.Prints) == 0 {
					return nil, pr.ErrHistory
				}
				// A cycle may first observe an eligible print after expiry.
				held += f.Contracts
				print := f.Prints[len(f.Prints)-1]
				effects = append(effects, pr.Effect{ID: fmt.Sprintf("%s/print/%d", f.OrderID, c.Seq), OrderID: f.OrderID, Source: print.PageSHA256, Quantity: f.Contracts, At: print.CreatedAt, AvailableAt: f.At})
			}
			continue
		}
		if c.Kind != storage.KalshiBookOrder || c.Sleeve != b.Sleeve {
			continue
		}
		var payload struct {
			Order kalshi.SimOrder
			Maker *kalshi.MakerIntent
		}
		if err := json.Unmarshal(c.Payload, &payload); err != nil {
			return nil, err
		}
		id := payload.Order.ID
		x, exit := exits[id]
		if !exit && id != b.EntryID() {
			continue
		}
		if q := payload.Maker; q != nil {
			o, p := q.Order, b.Decision.Proposal
			limit, err := kalshi.DollarsMicros(o.Limit)
			if err != nil || exit || resting || len(h.Records) == 0 || q.PortfolioApproval == "" || q.BookSHA256 != b.Decision.Quote.ID ||
				q.PostOnly != p.PostOnly || o.MarketTicker != m.Instrument || o.Side != m.Side || o.Action != "buy" || o.Contracts != contracts ||
				!entryTerms(b, o.At, limit) || limit != p.MaxPriceMicros || !q.ExpiresAt.Equal(p.ExpiresAt) {
				return nil, pr.ErrHistory
			}
			resting = true
			continue
		}
		o, done, fills, ok := k.TakerExecution(b.Sleeve, id)
		if !ok || !exit && (b.Decision.Proposal.PostOnly || b.KalshiContracts != 0 && !resting) || !done.Truncate(time.Microsecond).Equal(c.At) {
			return nil, pr.ErrHistory
		}
		limit, err := kalshi.DollarsMicros(o.Limit)
		if err != nil || len(h.Records) == 0 || o.MarketTicker != m.Instrument || o.Side != m.Side || done.After(at) {
			return nil, pr.ErrHistory
		}
		if !exit {
			if o.Action != "buy" || o.Contracts != contracts || !entryTerms(b, o.At, limit) {
				return nil, pr.ErrHistory
			}
		} else {
			if o.Action != "sell" || o.Contracts != x.Quantity || !o.At.Equal(x.At) || limit != x.LimitMicros {
				return nil, pr.ErrHistory
			}
		}
		for j, f := range fills {
			if exit {
				held -= f.Contracts
			} else {
				held += f.Contracts
			}
			if f.Maker || !exit && f.PriceMicros < b.Decision.Proposal.MinPriceMicros {
				return nil, pr.ErrHistory
			}
			effects = append(effects, pr.Effect{ID: fmt.Sprintf("%s/%d", id, j), OrderID: id, Source: f.SourceSHA256, Quantity: f.Contracts, At: f.At, AvailableAt: done})
		}
		if exit {
			effects = append(effects, pr.Effect{ID: id + "/done", OrderID: id, Source: "taker", Terminal: true, At: done, AvailableAt: done})
		}
	}
	if !opened {
		return nil, pr.ErrHistory
	}
	return effects, nil
}
