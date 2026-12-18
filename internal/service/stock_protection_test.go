package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The entry POST and all account/asset checks use the supervisor fixture.
// These replies model a DELETE racing one share and two half-share sales.
type protectionVenue struct {
	mu                                                  sync.Mutex
	wrongVenue                                          bool
	deletes                                             int
	sells                                               []alpaca.StockOrder
	delay, lost, unavailable, partial, terminal, closed bool
}

func (v *protectionVenue) serve(f *stockFixture, w http.ResponseWriter, r *http.Request) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	at := f.review.At
	entry := f.entry.Position.EntryID()
	id := r.URL.Query().Get("client_order_id")
	switch r.URL.Path {
	case "/v2/orders/venue":
		if r.Method != http.MethodDelete {
			w.WriteHeader(405)
			return true
		}
		v.deletes++
		w.WriteHeader(http.StatusGatewayTimeout)
	case "/v2/orders:by_client_order_id":
		if id == entry {
			if v.wrongVenue {
				fmt.Fprintf(w, `{"id":"other","client_order_id":%q,"symbol":"TEST","qty":"2","side":"buy","type":"limit","time_in_force":"day","limit_price":"2","filled_qty":"0","status":"new"}`, id)
				return true
			}
			if v.deletes == 0 {
				return false
			}
			fmt.Fprintf(w, `{"id":"venue","client_order_id":%q,"symbol":"TEST","qty":"2","side":"buy","type":"limit","time_in_force":"day","limit_price":"2","filled_qty":"1","status":"canceled"}`, id)
			return true
		}
		for i, o := range v.sells {
			if o.ClientOrderID == id && !v.lost {
				status, qty := "new", "0"
				switch {
				case i == 0 && v.terminal:
					status, qty = "canceled", "0.5"
				case i == 0 && v.partial:
					status, qty = "partially_filled", "0.5"
				case i == 1 && v.closed:
					status, qty = "filled", "0.5"
				}
				fmt.Fprintf(w, `{"id":"sale-%d","client_order_id":%q,"symbol":"TEST","qty":%q,"side":"sell","type":"limit","time_in_force":"day","limit_price":"1.99","filled_qty":%q,"status":%q}`, i, id, o.Qty, qty, status)
				return true
			}
		}
		w.WriteHeader(404)
	case "/v2/positions/TEST":
		free := "1"
		if v.unavailable {
			free = "0.25"
		}
		fmt.Fprintf(w, `{"symbol":"TEST","qty":"1","qty_available":%q,"side":"long"}`, free)
	case "/v2/orders":
		if v.deletes == 0 {
			return false
		}
		var o alpaca.StockOrder
		if json.NewDecoder(r.Body).Decode(&o) != nil || r.Method != http.MethodPost {
			w.WriteHeader(400)
			return true
		}
		v.sells = append(v.sells, o)
		if v.lost {
			w.WriteHeader(504)
			return true
		}
		fmt.Fprintf(w, `{"id":"sale-%d","client_order_id":%q,"symbol":"TEST","qty":%q,"side":"sell","type":"limit","time_in_force":"day","limit_price":"1.99","filled_qty":"0","status":"new"}`, len(v.sells)-1, o.ClientOrderID, o.Qty)
	case "/v2/account/activities/FILL":
		if v.deletes == 0 || v.delay {
			return false
		}
		fmt.Fprintf(w, `[{"id":"race","order_id":"venue","symbol":"TEST","qty":"1","price":"2","side":"buy","transaction_time":%q}`, at.Add(f.fillDelay).Format(time.RFC3339Nano))
		for i, done := range []bool{v.partial, v.closed} {
			if done {
				fmt.Fprintf(w, `,{"id":"sold-%d","order_id":"sale-%d","symbol":"TEST","qty":"0.5","price":"1.99","side":"sell","transaction_time":%q}`, i, i, at.Add(time.Duration(21+i*4)*time.Second).Format(time.RFC3339Nano))
			}
		}
		fmt.Fprint(w, "]")
	default:
		return false
	}
	return true
}

func protectionFixture(t *testing.T, m stockTestStore, invalidated bool) (*stockFixture, *protectionVenue, pr.Quote) {
	t.Helper()
	v := &protectionVenue{delay: true}
	f := stockFixtureWithBroker(t, m, v.serve)
	ctx := t.Context()
	b := f.entry.Position
	f.fillDelay = 16 * time.Second
	if _, err := f.Route(ctx); err != nil {
		t.Fatal(err)
	}
	f.Enabled, f.Current, f.Authorize = false, nil, nil
	f.now = f.review.At.Add(17 * time.Second)
	want := pr.EntryOutsidePlan
	if invalidated {
		f.now = f.review.At.Add(3 * time.Second)
		f.fillDelay = 2 * time.Second
		want = pr.Invalidation
		signal := pr.Signal{PlanVersion: b.Plan.Version, ThesisID: b.Plan.ThesisID, State: "invalidated", Evidence: pr.Evidence{ID: "withdrawn", ObservedAt: f.now, AvailableAt: f.now}}
		if _, err := ReviewPaperPosition(ctx, m, b, 1, pr.Tick{At: f.now, Signal: signal}, nil); err != nil {
			t.Fatal(err)
		}
	}
	marks := map[string]string{"TEST": "2"}
	if _, err := f.Protect(ctx, b, marks, nil); !errors.Is(err, cappedbook.ErrFillsBehindOrder) || v.deletes != 1 {
		t.Fatal("missed cancellation or late activity", err, v.deletes)
	}
	if c := readReserved(t, m, f.Binding, f.now).Capital.Stocks; c.PendingMicros != 4_001_000 {
		t.Fatal("released before activities", c)
	}
	if err := f.journal.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	v.delay = false
	if _, err := f.Protect(ctx, b, marks, nil); err != nil || v.deletes != 1 {
		t.Fatal("failed to reconcile lost cancellation", err)
	}
	h, err := m.ReviewPosition(ctx, b, 0, nil)
	if err != nil || h.Binding != b || h.Records[len(h.Records)-1].Position.Triggered != want {
		t.Fatal("lost protective obligation", err, h)
	}
	f.now = f.review.At.Add(19 * time.Second)
	q := pr.Quote{Evidence: pr.Evidence{ID: "latest", ObservedAt: f.now, AvailableAt: f.now}, Market: b.Plan.Market, BidMicros: 1_990_000}
	h, err = ReviewPaperPosition(ctx, m, b, len(h.Records), pr.Tick{At: f.now, Bid: q}, marks)
	if err != nil || h.Records[len(h.Records)-1].Request.Quantity != pr.StockUnitsPerShare {
		t.Fatal("uncovered request", err, h)
	}
	f.now = f.now.Add(time.Second)
	return f, v, q
}

func TestStockProtection(t *testing.T)                  { stockProtection(t, storage.NewMemory()) }
func TestPostgresContractsStockProtection(t *testing.T) { stockProtection(t, qualificationPostgres(t)) }

func stockProtection(t *testing.T, m stockTestStore) {
	f, v, q := protectionFixture(t, m, false)
	ctx := t.Context()
	b := f.entry.Position
	marks := map[string]string{"TEST": "1.99"}
	deliver := func() error {
		_, err := f.Protect(ctx, b, marks, func(context.Context) (pr.Quote, error) { return q, nil })
		return err
	}
	book, err := m.CappedBook(ctx, b.Book)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ApplyCappedBook(ctx, b.Book, book.Version, account.BookCommand{ID: "halt", Kind: "halt", At: f.now}); err != nil {
		t.Fatal(err)
	}
	v.lost = true
	if err := deliver(); !errors.Is(err, alpaca.ErrSubmissionUnknown) || len(v.sells) != 1 {
		t.Fatal("lost sale", err, v.sells)
	}
	h, err := m.ReviewPosition(ctx, b, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := alpaca.StockOrder{ClientOrderID: h.Records[len(h.Records)-1].Request.ID, Symbol: "TEST", Qty: "1.000000000", Side: "sell", Type: "limit", TimeInForce: "day", LimitPrice: "1.99"}
	if v.sells[0] != want {
		t.Fatal(v.sells)
	}
	if err := f.journal.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(f.root, "paper-intent-"+want.ClientOrderID+".json"), old, old); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	if err := deliver(); !errors.Is(err, alpaca.ErrSubmissionUnknown) || len(v.sells) != 1 {
		t.Fatal("retried ambiguous sell", err, v.sells)
	}
	v.lost, v.partial = false, true
	f.now = f.now.Add(2 * time.Second)
	if err := deliver(); err != nil || len(v.sells) != 1 {
		t.Fatal(err, v.sells)
	}
	h, err = m.ReviewPosition(ctx, b, 0, nil)
	if err != nil || h.Records[len(h.Records)-1].Position.PendingExit != pr.StockUnitsPerShare/2 {
		t.Fatal(err, h)
	}
	v.terminal = true
	f.now = f.now.Add(time.Second)
	q.ID, q.ObservedAt, q.AvailableAt = "again", f.now, f.now
	// The first sale supersedes the old bid. Retain the new observation
	// before the terminal release makes the remaining shares available.
	if _, err := ReviewPaperPosition(ctx, m, b, len(h.Records), pr.Tick{At: f.now, Bid: q}, marks); err != nil {
		t.Fatal(err)
	}
	if err := deliver(); err != nil || len(v.sells) != 2 || v.sells[1].ClientOrderID == want.ClientOrderID || v.sells[1].Qty != "0.500000000" {
		t.Fatal("wrong remainder", err, v.sells)
	}
	v.closed = true
	f.now = f.now.Add(4 * time.Second)
	for range 2 {
		if err := deliver(); err != nil || len(v.sells) != 2 {
			t.Fatal(err, v.sells)
		}
	}
	h, err = m.ReviewPosition(ctx, b, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := h.Records[len(h.Records)-1].Position
	if p.Exited != pr.StockUnitsPerShare || p.Entered != p.Exited || p.PendingExit != 0 || h.Binding.StockNanos != 2*pr.StockUnitsPerShare || h.Binding.Decision.Proposal.Quantity.Units != 3 {
		t.Fatal(p, h.Binding)
	}
}

func TestStockProtectionRefusals(t *testing.T) {
	for _, tc := range []string{"price", "stale", "wrong market", "book changed", "unavailable", "new review"} {
		t.Run(tc, func(t *testing.T) {
			m := storage.NewMemory()
			f, v, q := protectionFixture(t, m, true)
			ctx, b := t.Context(), f.entry.Position
			v.unavailable = tc == "unavailable"
			_, err := f.Protect(ctx, b, map[string]string{"TEST": "2"}, func(context.Context) (pr.Quote, error) {
				switch tc {
				case "price":
					q.BidMicros -= 10000
				case "stale":
					f.now = f.now.Add(6 * time.Second)
				case "wrong market":
					q.Market.Instrument = "OTHER"
				case "book changed":
					book, e := m.CappedBook(ctx, b.Book)
					if e != nil {
						t.Fatal(e)
					}
					if _, e := m.ApplyCappedBook(ctx, b.Book, book.Version, account.BookCommand{ID: "halt", Kind: "halt", At: f.now}); e != nil {
						t.Fatal(e)
					}
				case "new review":
					// A new review raced delivery.
					h, e := m.ReviewPosition(ctx, b, 0, nil)
					if e != nil {
						t.Fatal(e)
					}
					q.ID, q.ObservedAt, q.AvailableAt = "changed", f.now, f.now
					if _, e := ReviewPaperPosition(ctx, m, b, len(h.Records), pr.Tick{At: f.now, Bid: q}, nil); e != nil {
						t.Fatal(e)
					}
				}
				return q, nil
			})
			if err == nil || len(v.sells) != 0 {
				t.Fatal("unsafe delivery", err, v.sells)
			}
			h, err := f.Sync(ctx, b, map[string]string{"TEST": "2"})
			if err != nil || h.Records[len(h.Records)-1].Position.Triggered != pr.Invalidation {
				t.Fatal("lost protection after refusal", err, h)
			}
		})
	}
}

func TestStockProtectionChangedVenue(t *testing.T) {
	v := &protectionVenue{wrongVenue: true}
	f := stockFixtureWithBroker(t, storage.NewMemory(), v.serve)
	ctx := t.Context()
	if _, err := f.Route(ctx); err != nil {
		t.Fatal(err)
	}
	f.now = f.entry.Position.Decision.Proposal.ExpiresAt
	if _, err := f.Protect(ctx, f.entry.Position, nil, nil); !errors.Is(err, alpaca.ErrSubmissionUnknown) || v.deletes != 0 {
		t.Fatal("canceled another order", err, v.deletes)
	}
}

func TestStockProtectionConcurrent(t *testing.T) {
	f, v, q := protectionFixture(t, storage.NewMemory(), true)
	ctx, b := t.Context(), f.entry.Position
	marks := map[string]string{"TEST": "2"}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, _ = f.Protect(ctx, b, marks, func(context.Context) (pr.Quote, error) { return q, nil })
		})
	}
	wg.Wait()
	if _, err := f.Protect(ctx, b, marks, func(context.Context) (pr.Quote, error) { return q, nil }); err != nil || len(v.sells) != 1 {
		t.Fatal("concurrent sale", err, v.sells)
	}
}

func TestStockProtectionStopBeforeEntryPost(t *testing.T) {
	f := newStockFixture(t, storage.NewMemory())
	b := f.entry.Position
	calls := 0
	f.Authorize = func(ctx context.Context, _ string) error {
		calls++
		if calls == 2 {
			f.now = f.now.Add(time.Second)
			q := pr.Quote{Evidence: pr.Evidence{ID: "stop", ObservedAt: f.now, AvailableAt: f.now}, Market: b.Plan.Market, BidMicros: b.Plan.StopMicros}
			h, err := ReviewPaperPosition(ctx, f.Store, b, 1, pr.Tick{At: f.now, Bid: q}, nil)
			if err != nil || h.Records[1].Position.Triggered != pr.Stop {
				t.Fatal(err, h)
			}
		}
		return nil
	}
	if _, err := f.Route(t.Context()); !errors.Is(err, errStockEntry) || calls != 2 || f.posts.Load() != 0 {
		t.Fatal("entry ignored a stop", err, calls, f.posts.Load())
	}
}

func TestStockProtectionDelayedActivity(t *testing.T) {
	b := reviewBinding(true)
	b.StockNanos = pr.StockUnitsPerShare
	h := pr.History{Binding: b}
	at := b.Decision.At
	var effects []pr.Effect
	record := func(elapsed time.Duration) pr.Record {
		t.Helper()
		r, err := h.Advance(pr.Tick{At: at.Add(elapsed)}, effects)
		if err != nil {
			t.Fatal(err)
		}
		h.Records = append(h.Records, r)
		return r
	}
	record(0)
	later := at.Add(2 * time.Second)
	earlier := at.Add(time.Second)
	effects = append(effects, pr.Effect{ID: "later", OrderID: b.EntryID(), Source: "activity-1", At: later, AvailableAt: later, Quantity: b.StockNanos / 2})
	record(2 * time.Second)
	effects = append(effects, pr.Effect{ID: "earlier", OrderID: b.EntryID(), Source: "activity-2", At: earlier, AvailableAt: at.Add(3 * time.Second), Quantity: b.StockNanos / 2})
	r := record(3 * time.Second)
	if r.Position.Entered != b.StockNanos || r.Position.FirstFillAt != earlier || r.Position.LastFillAt != later ||
		r.NextReview != earlier.Add(b.Plan.MaxHolding) || h.Validate(effects) != nil {
		t.Fatal("delayed activity moved the holding deadline", r)
	}
}
