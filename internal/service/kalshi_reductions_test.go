package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func (s *kalshiRouteFixture) reductionBook(t *testing.T) *kalshi.PaperBook {
	t.Helper()
	book, err := kalshi.OpenPaperBook(t.Context(), s, s.b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func recordReductionDepth(t *testing.T, s interface {
	RecordKalshiData(context.Context, []storage.KalshiMarket, []storage.KalshiOrderBook) (storage.KalshiReceipt, error)
}, ticker string, at time.Time, price string, n int) {
	t.Helper()
	levels := fmt.Sprintf(`{"yes_dollars":[["0.03","50"]],"no_dollars":[[%q,"%d"]]}`, price, n)
	raw := `{"orderbook_fp":` + levels + `}`
	if _, err := s.RecordKalshiData(t.Context(), nil, []storage.KalshiOrderBook{{MarketTicker: ticker, ObservedAt: at, Original: raw, Book: []byte(levels), SHA256: cycleHash(raw)}}); err != nil {
		t.Fatal(err)
	}
}

func (s *kalshiRouteFixture) stop(t *testing.T, at time.Time, price int64) pr.Reduction {
	t.Helper()
	b := s.funding.Position
	h, err := s.ReviewPosition(t.Context(), b, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := pr.Quote{Evidence: pr.Evidence{ID: at.String(), ObservedAt: at, AvailableAt: at}, Market: b.Plan.Market, BidMicros: price}
	h, err = ReviewPaperPosition(t.Context(), s, b, len(h.Records), pr.Tick{At: at, Bid: q}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := h.Records[len(h.Records)-1]
	if r.Request.ID == "" || r.Position.Triggered != pr.Stop {
		t.Fatal(r)
	}
	return r.Request
}

func (s *kalshiRouteFixture) deliver(t *testing.T, at time.Time) pr.Record {
	t.Helper()
	h, err := DeliverKalshiReductions(t.Context(), s, s.funding.Position, at)
	if err != nil {
		t.Fatal(err)
	}
	return h.Records[len(h.Records)-1]
}

func stoppedTaker(t *testing.T) (*kalshiRouteFixture, pr.Reduction) {
	t.Helper()
	s := newKalshiRoute(t, "taker")
	s.route(t)
	s.depth(t, "0.03")
	s.cycle(t, s.at.Add(time.Second))
	return s, s.stop(t, s.at.Add(2*time.Second), 900000)
}

func TestKalshiReductionPartialAndTerminal(t *testing.T) {
	old := http.DefaultTransport
	var calls atomic.Int64
	http.DefaultTransport = incubationTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unexpected external request")
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	s, x := stoppedTaker(t)
	b := s.funding.Position
	at := x.At.Add(time.Second)
	recordReductionDepth(t, s, s.review.Decision.Subject, at, "0.90", 1)
	r := s.deliver(t, at)
	if x.Quantity != 2 || r.Position.Exited != 1 || r.Position.PendingExit != 0 || !r.Deferred || r.Position.Triggered != pr.Stop {
		t.Fatal(x, r)
	}
	s.check(t, at, 0, 972050)
	book := s.reductionBook(t)
	o, _, fills, ok := book.TakerExecution(b.Sleeve, x.ID)
	if !ok || o.Action != "sell" || !o.At.Equal(x.At) || o.Contracts != 2 || len(fills) != 1 || fills[0].Contracts != 1 || fills[0].FeeMicros == 0 {
		t.Fatal(o, fills)
	}
	s.deliver(t, at)
	if s.reductionBook(t).Version() != book.Version() {
		t.Fatal("replayed partial sale")
	}
	x2 := s.stop(t, at.Add(time.Second), 900000)
	if x2.Quantity != 1 || x2.ID == x.ID {
		t.Fatal(x2)
	}
	// An unchanged level cannot replenish the single consumed contract.
	at = x2.At.Add(time.Second)
	recordReductionDepth(t, s, s.review.Decision.Subject, at, "0.90", 1)
	r = s.deliver(t, at)
	_, _, fills, ok = s.reductionBook(t).TakerExecution(b.Sleeve, x2.ID)
	if !ok || len(fills) != 0 || r.Position.Exited != 1 || r.Position.PendingExit != 0 {
		t.Fatal(r, fills)
	}
	x3 := s.stop(t, at.Add(time.Second), 880000)
	at = x3.At.Add(time.Second)
	recordReductionDepth(t, s, s.review.Decision.Subject, at, "0.88", 4)
	r = s.deliver(t, at)
	if x3.Quantity != 1 || r.Position.Exited != 2 || r.Position.PendingExit != 0 || calls.Load() != 0 {
		t.Fatal(r, calls.Load())
	}
	s.check(t, at, 0, 0)
}

func TestKalshiReductionRestart(t *testing.T) {
	for _, saved := range []bool{true, false} {
		s, x := stoppedTaker(t)
		b := s.funding.Position
		at := x.At.Add(time.Second)
		recordReductionDepth(t, s, s.review.Decision.Subject, at, "0.90", 8)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := DeliverKalshiReductions(ctx, s, b, at); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := DeliverKalshiReductions(t.Context(), lostKalshiAppend{s, saved}, b, at); err == nil {
			t.Fatal("lost receipt")
		}
		_, _, _, done := s.reductionBook(t).TakerExecution(b.Sleeve, x.ID)
		if done != saved {
			t.Fatal("unexpected commit")
		}
		for range 2 {
			r := s.deliver(t, at.Add(time.Second))
			if r.Position.Exited != 2 || r.Position.PendingExit != 0 {
				t.Fatal(r)
			}
		}
		report := s.reductionBook(t).Report().Sleeves[0].Report
		if len(report.Fills) != 2 || report.Fills[1].OrderID != x.ID || report.Fills[1].Action != "sell" {
			t.Fatal(report)
		}
	}
}

func TestKalshiReductionPausedMaker(t *testing.T) {
	s := newKalshiRoute(t, "maker")
	b := s.route(t)
	at := s.at.Add(2 * time.Second)
	raw := fmt.Sprintf(`{"trade_id":"print","ticker":%q,"created_time":%q,"yes_price_dollars":"0.0400","no_price_dollars":"0.9600","count_fp":"1.00","taker_side":"yes","taker_book_side":"bid","is_block_trade":false}`, s.review.Decision.Subject, s.at.Add(time.Second).Format(time.RFC3339Nano))
	print, err := storage.NewKalshiTrade(raw, "KXHIGHNY", cycleHash(raw), at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordKalshiTrades(t.Context(), []storage.KalshiTrade{print}); err != nil {
		t.Fatal(err)
	}
	s.cycle(t, at)
	k := s.reductionBook(t)
	if err := k.Pause(at); err != nil {
		t.Fatal(err)
	}
	if err := k.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ExecuteReduction(t.Context(), s, b.Sleeve, s.review.Decision.Intents[0].Order, at, kalshi.EventObservation{}); err == nil {
		t.Fatal("reduction bought contracts")
	}
	x := s.stop(t, at.Add(time.Second), 900000)
	r := s.deliver(t, x.At)
	report := s.reductionBook(t).Report().Sleeves[0].Report
	if x.Quantity != 1 || r.Position.PendingExit != 1 || report.ReservedMicros != 0 || report.MakerOrders[0].Active || len(report.Fills) != 1 {
		t.Fatal(r, report)
	}
	recordReductionDepth(t, s, s.review.Decision.Subject, x.At.Add(time.Second), "0.90", 5)
	late := x.At.Add(2 * time.Minute)
	if got := s.deliver(t, late); got.Position.PendingExit != 1 {
		t.Fatal("stale depth", got)
	}
	recordReductionDepth(t, s, s.review.Decision.Subject, late, "0.91", 5)
	r = s.deliver(t, late)
	if r.Position.Exited != 1 || r.Position.PendingExit != 0 || !s.reductionBook(t).Paused() {
		t.Fatal(r)
	}
}

func TestKalshiReductionSettlement(t *testing.T) {
	for _, mode := range []string{"already settled", "lost receipt", "during sale"} {
		t.Run(mode, func(t *testing.T) {
			s, x := stoppedTaker(t)
			ctx := t.Context()
			b := s.funding.Position
			at := s.at.Add(7 * time.Hour)
			raw := fmt.Sprintf(`{"market":{"ticker":%q,"status":"finalized","market_type":"binary","result":"no","close_time":%q,"settlement_ts":%q}}`, b.Plan.Market.Instrument, s.funding.Sources.CloseTime, at.Format(time.RFC3339))
			result, err := storage.NewKalshiResult(raw, cycleHash(raw), storage.KalshiResultSourceMarkets, at)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.RecordKalshiResult(ctx, result); err != nil {
				t.Fatal(err)
			}
			settle := func() {
				k := s.reductionBook(t)
				if err := k.SettleResult(ctx, s.Memory, b.Sleeve, b.Plan.Market.Instrument, at); err != nil {
					t.Fatal(err)
				}
				if err := k.Save(ctx, s.Memory); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "already settled":
				settle()
			case "lost receipt":
				if _, err := DeliverKalshiReductions(ctx, lostKalshiAppend{s, true}, b, at); err == nil {
					t.Fatal("lost receipt")
				}
			case "during sale":
				s.interrupt = settle
				saleAt := x.At.Add(time.Second)
				recordReductionDepth(t, s, s.review.Decision.Subject, saleAt, "0.90", 3)
				if _, err := DeliverKalshiReductions(ctx, s, b, saleAt); !errors.Is(err, kalshi.ErrPaperBookStale) {
					t.Fatal(err)
				}
			}
			for range 2 {
				r := s.deliver(t, at)
				if r.Position.Settled != 2 || r.Position.Exited != 0 || r.Position.PendingExit != 0 || !r.NextReview.IsZero() || r.Request.ID != "" || len(r.Effects) != 1 || !r.Effects[0].Settlement || r.Effects[0].Source != result.SHA256 {
					t.Fatal(r)
				}
			}
			view, err := readPositionHistory(ctx, s, s, overviewEvidence{Binding: s.b}, at)
			if err != nil || len(view.Positions) != 1 || view.Positions[0].State != "Settled" || !slices.Contains(view.Positions[0].Summary, HistoryFact{"Open at review", "0 contracts"}) {
				t.Fatal(view, err)
			}
			report := s.reductionBook(t).Report().Sleeves[0].Report
			if len(report.Fills) != 1 || report.PayoutMicros != 2000000 {
				t.Fatal(report)
			}
		})
	}
}

func TestKalshiReductionConcurrentDelivery(t *testing.T) {
	s, x := stoppedTaker(t)
	b := s.funding.Position
	at := x.At.Add(time.Second)
	recordReductionDepth(t, s, s.review.Decision.Subject, at, "0.90", 10)
	other := b
	other.Sleeve = "other"
	if _, err := DeliverKalshiReductions(t.Context(), s, other, at); !errors.Is(err, pr.ErrHistory) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := DeliverKalshiReductions(t.Context(), s, b, at); results <- err }()
	}
	for range 2 {
		if err := <-results; err != nil && !errors.Is(err, kalshi.ErrPaperBookStale) && !errors.Is(err, pr.ErrHistory) {
			t.Fatal(err)
		}
	}
	r := s.deliver(t, at)
	report := s.reductionBook(t).Report().Sleeves[0].Report
	if r.Position.Exited != 2 || r.Position.PendingExit != 0 || len(report.Fills) != 2 || report.Fills[1].OrderID != x.ID {
		t.Fatal(r, report)
	}
}

func TestKalshiReductionExpiredUnfilled(t *testing.T) {
	s := newKalshiRoute(t, "taker")
	b := s.route(t)
	r := s.deliver(t, b.Decision.Proposal.ExpiresAt)
	report := s.reductionBook(t).Report().Sleeves[0].Report
	if report.MakerOrders[0].Active || report.ReservedMicros != 0 || len(report.Fills) != 0 || r.Position.Entered != 0 || r.Request.ID != "" {
		t.Fatal(r, report)
	}
}
