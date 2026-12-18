package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// KalshiReductionStore has no entry, allocator, model or venue dependency.
type KalshiReductionStore interface {
	storage.PositionReviews
	kalshi.PaperBookStore
	kalshi.SimulationStore
	kalshi.ResultReader
	KalshiEventAsOf(context.Context, string, time.Time) (storage.KalshiEvent, bool, error)
}

// DeliverKalshiReductions reconciles one retained binding, then attempts its
// outstanding requests once. A lost save receipt requires another pass from
// storage. No in-memory order or receipt is authoritative.
func DeliverKalshiReductions(ctx context.Context, store KalshiReductionStore, b pr.Binding, at time.Time) (pr.History, error) {
	if b.Plan.Market.Venue != "kalshi" || at.IsZero() {
		return pr.History{}, pr.ErrHistory
	}
	h, err := store.ReviewPosition(ctx, b, 0, nil)
	if err != nil {
		return pr.History{}, err
	}
	if h.Binding != b || len(h.Records) == 0 {
		return pr.History{}, pr.ErrHistory
	}

	// Capture exactly the owner snapshot checked under the review lock.
	// Save compares its version, including after a concurrent fill or settlement.
	var book *kalshi.PaperBook
	next, err := store.ReviewPosition(ctx, b, len(h.Records), func(current pr.History, owner storage.PositionBook) (pr.Record, error) {
		k, err := kalshi.LoadPaperBook(owner.Kalshi)
		if err != nil {
			return pr.Record{}, err
		}
		book = k
		return reviewKalshiPosition(current, k, owner.Kalshi, pr.Tick{At: at})
	})
	if err == nil {
		h = next
	} else if !errors.Is(err, pr.ErrIdle) {
		return pr.History{}, err
	}
	state, err := book.SleeveState(b.Sleeve)
	if err != nil || book.ID() != b.Book {
		return pr.History{}, pr.ErrHistory
	}
	pos := h.Records[len(h.Records)-1].Position
	m := b.Plan.Market
	for _, q := range state.Resting {
		if q.ID != b.EntryID() {
			continue
		}
		if pos.Triggered != "" || pos.PendingExit > 0 || !at.Before(q.ExpiresAt) {
			if err := book.CancelIntent(b.Sleeve, q.ID, "position_review", at); err != nil {
				return pr.History{}, err
			}
			// Missing pricing must never leave the buy balance live.
			if err := book.Save(ctx, store); err != nil {
				return pr.History{}, err
			}
		}
	}
	held := pos.Entered - pos.Exited - pos.Settled
	if held == 0 {
		return h, nil
	}
	if state.Positions[m.Instrument+"/"+m.Side] != held || pos.PendingExit > held {
		return pr.History{}, pr.ErrHistory
	}
	result, found, err := store.KalshiResultAsOf(ctx, m.Instrument, at)
	if err != nil {
		return pr.History{}, err
	}
	switch {
	case found && result.Scored():
		if err := book.SettleResult(ctx, store, b.Sleeve, m.Instrument, at); err != nil {
			return pr.History{}, err
		}
	case found || pos.PendingExit == 0:
		return h, nil
	default:
		if err := executeKalshiRequests(ctx, store, book, h, at); err != nil {
			return pr.History{}, err
		}
	}
	if len(book.Pending()) == 0 {
		return h, nil
	}
	if err := book.Save(ctx, store); err != nil {
		return pr.History{}, err
	}
	return ReviewPaperPosition(ctx, store, b, len(h.Records), pr.Tick{At: at}, nil)
}

// Freeze the selected rows so the simulator validates and consumes the
// exact depth whose observation clock we checked.
type reductionSnapshot struct {
	market storage.KalshiMarket
	book   storage.KalshiOrderBook
}

func (s reductionSnapshot) KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error) {
	return []storage.KalshiMarket{s.market}, nil
}
func (s reductionSnapshot) KalshiBooksAsOf(context.Context, string, time.Time) ([]storage.KalshiOrderBook, error) {
	return []storage.KalshiOrderBook{s.book}, nil
}

func executeKalshiRequests(ctx context.Context, store KalshiReductionStore, book *kalshi.PaperBook, h pr.History, at time.Time) error {
	b := h.Binding
	m := b.Plan.Market
	books, err := store.KalshiBooksAsOf(ctx, m.Instrument, at)
	if err != nil {
		return err
	}
	var snap reductionSnapshot
	for _, row := range books {
		if row.MarketTicker != m.Instrument || row.ObservedAt.After(at) {
			return pr.ErrHistory
		}
		if row.ObservedAt.After(snap.book.ObservedAt) {
			snap.book = row
		}
	}
	if snap.book.ObservedAt.IsZero() || at.Sub(snap.book.ObservedAt) > b.Plan.MaxQuoteAge {
		return nil
	}
	markets, err := store.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		return err
	}
	for _, row := range markets {
		if row.Ticker == m.Instrument {
			if snap.market.Ticker != "" {
				return pr.ErrHistory
			}
			snap.market = row
		}
	}
	if snap.market.Ticker == "" {
		return nil
	}
	e, found, err := store.KalshiEventAsOf(ctx, snap.market.EventTicker, at)
	if err != nil || !found {
		return err
	}
	event := kalshi.EventObservation{Ticker: e.EventTicker, ObservedAt: e.ObservedAt, SHA256: e.SHA256, Original: e.Original}
	remaining := h.Records[len(h.Records)-1].Position.PendingExit
	for _, r := range h.Records {
		x := r.Request
		if x.ID == "" {
			continue
		}
		if _, _, _, done := book.TakerExecution(b.Sleeve, x.ID); done {
			continue
		}
		if x.Quantity > remaining {
			return pr.ErrHistory
		}
		remaining -= x.Quantity
		if !snap.book.ObservedAt.After(x.At) {
			continue
		}
		order := kalshi.SimOrder{ID: x.ID, At: x.At, Side: m.Side, MarketTicker: m.Instrument, Action: "sell", Contracts: x.Quantity, Limit: fmt.Sprintf("0.%06d", x.LimitMicros)}
		if _, err := book.ExecuteReduction(ctx, snap, b.Sleeve, order, at, event); err != nil {
			return err
		}
	}
	if remaining != 0 {
		return pr.ErrHistory
	}
	return nil
}
