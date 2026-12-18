package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

var errPortfolioProtection = errors.New("portfolio protection unavailable")

// protectPortfolio reconciles and delivers protections for the exact books
// bound to a portfolio. It deliberately has no entry, allocation, or
// policy-authorization path.
func protectPortfolio(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time) error {
	if store == nil || now == nil {
		return errPortfolioProtection
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil {
		return err
	}

	var failures []error
	for _, position := range bindings {
		switch {
		case position.Plan.Market.Venue == "stock" && position.Book == b.StockBookID:
			if trader == nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), errPortfolioProtection))
				continue
			}
			if err := protectBoundStock(ctx, store, b, trader, now, position); err != nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), err))
			}
		case position.Plan.Market.Venue == "kalshi" && position.Book == b.KalshiBookID && position.Sleeve == b.KalshiSleeveID:
			if err := protectBoundKalshi(ctx, store, now, position); err != nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), err))
			}
		}
	}
	return errors.Join(failures...)
}

func protectBoundStock(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time, position pr.Binding) error {
	supervisor := StockSupervisor{Store: store, Binding: b, Trader: trader, Now: now}
	at := now().UTC()
	history, err := store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return err
	}
	if history.Binding != position || len(history.Records) == 0 {
		return pr.ErrHistory
	}
	bid, hasBid := latestStockProtectionBid(ctx, store, b, position, at)
	marks := protectionMarks(position, bid, hasBid)
	if !hasBid {
		// A retained mark is enough to reconcile the native journal and cancel
		// a stale entry; it is never passed as executable sale pricing.
		stale, found := retainedProtectionBid(history)
		marks = protectionMarks(position, stale, found)
	}
	_, syncErr := supervisor.Sync(ctx, position, marks)
	history, err = store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return errors.Join(syncErr, err)
	}
	if history.Binding != position || len(history.Records) == 0 {
		return errors.Join(syncErr, pr.ErrHistory)
	}

	// This is intentionally separate from Sync: Sync catches native fills,
	// while this review supplies the latest retained bid to turn a due stop,
	// target, invalidation, or deadline into a covered request.
	if _, err = ReviewPaperPosition(ctx, store, position, len(history.Records), protectionTick(history, bid, now().UTC()), marks); err != nil && !errors.Is(err, pr.ErrIdle) {
		return errors.Join(syncErr, err)
	}
	if !hasBid {
		_, err = supervisor.Protect(ctx, position, marks, nil)
		if history.Records[len(history.Records)-1].Position.Open() > 0 {
			return errors.Join(syncErr, err, errPortfolioProtection)
		}
		return errors.Join(syncErr, err)
	}
	_, err = supervisor.Protect(ctx, position, marks, func(ctx context.Context) (pr.Quote, error) {
		fresh, ok := latestStockProtectionBid(ctx, store, b, position, now().UTC())
		if !ok {
			return pr.Quote{}, errStockProtection
		}
		return fresh, nil
	})
	return errors.Join(syncErr, err)
}

func protectBoundKalshi(ctx context.Context, store PortfolioRuntimeStore, now func() time.Time, position pr.Binding) error {
	history, err := store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return err
	}
	if history.Binding != position || len(history.Records) == 0 {
		return pr.ErrHistory
	}
	at := now().UTC()
	// Reconcile fills before comparing the observation time against them.
	changed, err := ReviewPaperPosition(ctx, store, position, len(history.Records), pr.Tick{At: at}, nil)
	if err == nil {
		history = changed
	} else if !errors.Is(err, pr.ErrIdle) {
		return err
	}
	bid := latestKalshiProtectionBid(ctx, store, position, at)
	tick := protectionTick(history, bid, at)
	if tick.Bid.ID != "" {
		if _, err = ReviewPaperPosition(ctx, store, position, len(history.Records), tick, nil); err != nil {
			return err
		}
	}
	updated, err := DeliverKalshiReductions(ctx, store, position, at)
	if err == nil && updated.Records[len(updated.Records)-1].Position.Open() > 0 && (bid.ID == "" || at.Sub(bid.ObservedAt) > position.Plan.MaxQuoteAge) {
		return errPortfolioProtection
	}
	return err
}

// Empty ticks still advance timers. The quote consumed by an entry or fill
// cannot serve again as a later observation of the position.
func protectionTick(h pr.History, q pr.Quote, at time.Time) pr.Tick {
	tick := pr.Tick{At: at}
	b := h.Binding
	pos := h.Records[len(h.Records)-1].Position
	if q.ID == "" || q.ID == b.Decision.Quote.ID || q.AvailableAt.After(at) || at.Sub(q.ObservedAt) > b.Plan.MaxQuoteAge ||
		!q.ObservedAt.After(pos.LastFillAt) {
		return tick
	}
	if pos.Open() == 0 && (pos.Entered != 0 || b.StockNanos == 0 || q.BidMicros > b.Plan.StopMicros || !q.ObservedAt.After(b.Decision.At)) {
		return tick
	}
	for _, rec := range h.Records {
		old := rec.Tick.Bid
		if old.ID == q.ID || !q.ObservedAt.After(old.ObservedAt) || q.AvailableAt.Before(old.AvailableAt) {
			return tick
		}
	}
	tick.Bid = q
	return tick
}

func latestKalshiProtectionBid(ctx context.Context, store PortfolioRuntimeStore, position pr.Binding, at time.Time) pr.Quote {
	books, err := store.KalshiBooksAsOf(ctx, position.Plan.Market.Instrument, at)
	if err != nil {
		return pr.Quote{}
	}
	var latest storage.KalshiOrderBook
	for _, book := range books {
		if book.MarketTicker != position.Plan.Market.Instrument || book.ObservedAt.After(at) {
			return pr.Quote{}
		}
		if book.ObservedAt.After(latest.ObservedAt) {
			latest = book
		}
	}
	price, ok, err := kalshi.BestBookBid(latest, position.Plan.Market.Side)
	if err != nil || !ok {
		return pr.Quote{}
	}
	return pr.Quote{Evidence: pr.Evidence{ID: latest.SHA256, ObservedAt: latest.ObservedAt, AvailableAt: latest.ObservedAt}, Market: position.Plan.Market, BidMicros: price}
}

func latestStockProtectionBid(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, position pr.Binding, at time.Time) (pr.Quote, bool) {
	rows, _, err := readReviewEntries(ctx, store, b, "signal/"+position.Decision.Proposal.Opportunity.ID)
	if err != nil || len(rows) != 1 || rows[0].Signal == nil || rows[0].Signal.Stock == nil {
		return pr.Quote{}, false
	}
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		return pr.Quote{}, false
	}
	input := PortfolioInput{Signal: *rows[0].Signal}
	input.stockQuote(ctx, feed, at)
	if input.Problem != "" || input.Quote.ID == "" || input.Quote.Market.Venue != "alpaca_paper" || input.Quote.Market.Instrument != position.Plan.Market.Instrument || input.Quote.BidMicros <= 0 {
		return pr.Quote{}, false
	}
	return pr.Quote{Evidence: pr.Evidence{ID: input.Quote.ID, ObservedAt: input.Quote.ObservedAt, AvailableAt: input.Quote.AvailableAt}, Market: position.Plan.Market, BidMicros: input.Quote.BidMicros}, true
}

func retainedProtectionBid(h pr.History) (pr.Quote, bool) {
	for index := len(h.Records) - 1; index >= 0; index-- {
		bid := h.Records[index].Tick.Bid
		if bid.ID != "" && bid.Market == h.Binding.Plan.Market && bid.BidMicros > 0 {
			return bid, true
		}
	}
	return pr.Quote{}, false
}

func protectionMarks(position pr.Binding, bid pr.Quote, available bool) map[string]string {
	if !available {
		return nil
	}
	return map[string]string{position.Plan.Market.Instrument: new(big.Rat).SetFrac(big.NewInt(bid.BidMicros), big.NewInt(1_000_000)).FloatString(6)}
}
