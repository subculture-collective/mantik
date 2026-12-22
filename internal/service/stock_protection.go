package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
)

var errStockProtection = errors.New("stock protection needs a current covered request")

// Protect cancels a due entry and delivers at most one retained reduction.
// The trusted bid reader is independent of the entry evaluator. A nil reader
// still allows cancellation and reconciliation. Repeat for further requests.
func (s StockSupervisor) Protect(ctx context.Context, b pr.Binding, marks map[string]string, bid func(context.Context) (pr.Quote, error)) (alpaca.PaperOrder, error) {
	var none alpaca.PaperOrder
	h, state, err := s.stockOwner(ctx, b)
	if err != nil {
		return none, err
	}
	if b.StockNanos <= 0 {
		return none, errStockProtection
	}

	// Cancel even if fill activities or valuation marks are unavailable.
	// A lost DELETE response must never prevent the subsequent order lookup.
	var cancelErr error
	for attempted := false; ; {
		if !attempted && entryDue(h, state, s.Now()) {
			attempted = true
			id, venue := b.EntryID(), ""
			for _, c := range state.Events {
				if c.Kind == "bind" && c.OrderID == id {
					venue = c.VenueOrderID
				}
			}
			cancelErr = s.Trader.CancelEntry(ctx, id, venue)
			if s.pass != nil {
				// The cancel changed the venue; read it again.
				s.pass.done = false
			}
		}
		h, state, err = s.syncStock(ctx, h, marks)
		if err != nil {
			return none, errors.Join(cancelErr, err)
		}
		// Sync itself can discover a late fill or a holding deadline.
		if attempted || !entryDue(h, state, s.Now()) {
			break
		}
	}
	x := nextStockExit(h, state)
	if x.ID == "" {
		return none, cancelErr
	}
	if bid == nil || !stockCovered(state, h, x) {
		return none, errors.Join(cancelErr, errStockProtection)
	}
	o := stockReduction(b, x)
	o.At = s.Now().UTC()
	if o.At.Before(h.Records[len(h.Records)-1].Tick.At) {
		return none, errStockProtection
	}
	prices := maps.Clone(marks)
	if prices == nil {
		prices = map[string]string{}
	}
	prices[o.Symbol] = o.Limit
	broker := coveredStockBroker{s.Trader, func() error {
		q, err := bid(ctx)
		if err != nil {
			return err
		}
		live, book, err := s.stockOwner(ctx, b)
		if err != nil {
			return err
		}
		// Only SubmitReserved's risk observation and this exact reservation
		// may follow the reconciled book. Never adopt a competing writer's fill.
		if len(live.Records) != len(h.Records) || book.Version != state.Version+2 || len(book.Events) == 0 {
			return account.ErrBookConflict
		}
		last := book.Events[len(book.Events)-1]
		if last.Kind != "reserve" || last.Order == nil || *last.Order != o {
			return account.ErrBookConflict
		}
		if err := account.CheckReservedOrder(book, o, prices); err != nil {
			return err
		}
		now := s.Now().UTC()
		if now.Before(o.At) || !currentExitBid(h, x, q, now) {
			return errStockProtection
		}
		return ctx.Err()
	}}
	client := cappedbook.Client{Store: s.Store, BookID: b.Book, Broker: broker}
	order, err := client.SubmitReserved(ctx, o, prices)
	return order, errors.Join(cancelErr, err)
}

type coveredStockBroker struct {
	*alpaca.PaperTrader
	check func() error
}

func (b coveredStockBroker) Submit(ctx context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	return b.SubmitCovered(ctx, o, b.check)
}

func entryDue(h pr.History, state account.CappedState, now time.Time) bool {
	p := h.Records[len(h.Records)-1].Position
	if p.Entered >= h.Binding.StockNanos || p.Triggered == "" && now.Before(h.Binding.Decision.Proposal.ExpiresAt) {
		return false
	}
	id := h.Binding.EntryID()
	return !slices.ContainsFunc(state.Events, func(c account.BookCommand) bool {
		return (c.Kind == "release" || c.Kind == "reject") && c.OrderID == id
	})
}

// Every native reservation, including a rejected or released one, consumes
// its request ID forever. Only review replay can request the remaining units.
func nextStockExit(h pr.History, state account.CappedState) pr.Reduction {
	reserved := map[string]bool{}
	for _, c := range state.Events {
		if c.Kind == "reserve" || c.Kind == "portfolio_reserve" {
			reserved[c.Order.ID] = true
		}
	}
	for _, r := range h.Records {
		if r.Request.ID != "" && !reserved[r.Request.ID] {
			return r.Request
		}
	}
	return pr.Reduction{}
}

// A higher bid still fills the requested limit. A lower one needs a new review.
func currentExitBid(h pr.History, x pr.Reduction, q pr.Quote, now time.Time) bool {
	p := h.Binding.Plan
	pos := h.Records[len(h.Records)-1].Position
	if strings.TrimSpace(q.ID) == "" || q.Market != p.Market || q.BidMicros < x.LimitMicros ||
		q.ObservedAt.Before(pos.LastFillAt) || q.AvailableAt.Before(q.ObservedAt) ||
		q.AvailableAt.After(now) || now.Sub(q.ObservedAt) > p.MaxQuoteAge ||
		x.Quantity <= 0 || x.Quantity > pos.PendingExit || pos.PendingExit > pos.Entered-pos.Exited {
		return false
	}
	for _, r := range slices.Backward(h.Records) {
		if prev := r.Tick.Bid; prev.ID != "" {
			return q == prev || q.ID != prev.ID && q.ObservedAt.After(prev.ObservedAt) && !q.AvailableAt.Before(prev.AvailableAt)
		}
	}
	return false
}
