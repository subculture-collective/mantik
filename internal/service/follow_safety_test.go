package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// followVenue models PaperTrader: lookups by client ID never POST, a rejected ID
// stays rejected, and an unresolved submission cannot be aborted.
type followVenue struct {
	t              *testing.T
	posts, lookups int
	orders         map[string]alpaca.PaperOrder
	spent          map[string]error
	failNext       error
	onSubmit       func(alpaca.StockOrder)
	activities     []json.RawMessage
}

func (*followVenue) PaperAccountID() string { return "broker" }
func (b *followVenue) AbortUnsubmitted(_ context.Context, id string) error {
	if errors.Is(b.spent[id], alpaca.ErrSubmissionUnknown) {
		return alpaca.ErrSubmissionUnknown
	}
	return nil
}
func (b *followVenue) Order(_ context.Context, id string) (alpaca.PaperOrder, error) {
	b.lookups++
	if err := b.spent[id]; err != nil {
		return alpaca.PaperOrder{}, err
	}
	v, ok := b.orders[id]
	if !ok {
		return v, alpaca.ErrPaperNotSubmitted
	}
	return v, nil
}
func (b *followVenue) Submit(_ context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	if err := b.failNext; err != nil {
		b.failNext = nil
		if !errors.Is(err, alpaca.ErrBackpressure) {
			b.spent[o.ClientOrderID] = err
		}
		return alpaca.PaperOrder{}, err
	}
	for _, old := range b.orders {
		if o.Side == "sell" && old.Side == "sell" && old.Symbol == o.Symbol && old.Status == "new" {
			b.t.Errorf("two live exits: %s and %s", old.ClientOrderID, o.ClientOrderID)
		}
	}
	b.posts++
	b.orders[o.ClientOrderID] = alpaca.PaperOrder{ID: "venue-" + o.ClientOrderID, ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Qty: o.Qty, Side: o.Side, Type: o.Type, TimeInForce: o.TimeInForce, LimitPrice: o.LimitPrice, Status: "new", FilledQty: "0"}
	if b.onSubmit != nil {
		b.onSubmit(o)
	}
	return b.orders[o.ClientOrderID], nil
}
func (b *followVenue) Fills(context.Context, time.Time) ([]json.RawMessage, error) {
	return b.activities, nil
}

func (b *followVenue) fill(id string, at time.Time) {
	v := b.orders[id]
	v.Status, v.FilledQty = "filled", v.Qty
	b.orders[id] = v
	raw, _ := json.Marshal(map[string]any{"id": "fill-" + id, "order_id": v.ID, "symbol": v.Symbol, "qty": v.Qty, "price": v.LimitPrice, "side": v.Side, "transaction_time": at})
	b.activities = append(b.activities, raw)
}

// end closes every open sell without a fill, as the end of the day does.
func (b *followVenue) end(status string) {
	for id, v := range b.orders {
		if v.Side == "sell" && v.Status == "new" {
			v.Status = status
			b.orders[id] = v
		}
	}
}

// followQuotes returns a bid for each symbol in bids and fails on any other.
type followQuotes struct {
	bids  map[string]string
	asked []string
}

func (q *followQuotes) Quotes(_ context.Context, symbols []string, at time.Time) (map[string]account.IncubationQuote, error) {
	out := map[string]account.IncubationQuote{}
	for _, symbol := range symbols {
		q.asked = append(q.asked, symbol)
		bid, ok := q.bids[symbol]
		if !ok {
			return nil, errors.New("independent safety quote missing or misbound")
		}
		out[symbol] = account.IncubationQuote{Symbol: symbol, Bid: bid, Ask: bid, BidQuantity: "100", AskQuantity: "100", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}
	}
	return out, nil
}

// followTicks advances a second on every read.
type followTicks struct{ at time.Time }

func (c *followTicks) Now() time.Time                                  { c.at = c.at.Add(time.Second); return c.at }
func (c *followTicks) Wait(ctx context.Context, _ time.Duration) error { return ctx.Err() }

const followBook = "follow-book"

var followStart = time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)

// followChain drives retained copy-follow records against a memory store.
type followChain struct {
	t        *testing.T
	store    *storage.Memory
	venue    *followVenue
	quotes   *followQuotes
	worker   *FollowExitWorker
	receiver string
	policy   string
	n        int
}

func newFollowChain(t *testing.T) *followChain {
	t.Helper()
	ctx := context.Background()
	z := &followChain{t: t, store: storage.NewMemory(), venue: &followVenue{t: t, orders: map[string]alpaca.PaperOrder{}, spent: map[string]error{}}, quotes: &followQuotes{bids: map[string]string{"SPY": "100"}}}
	history, err := z.store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	z.receiver = history.ReceiverID
	z.policy = z.apply(followStart, socialwatch.Command{Policy: &socialwatch.PolicyCommand{ID: "policy", ReceiverID: z.receiver, Policy: socialwatch.Policy{
		ID: "watch", Provider: "recorded", AccountID: "account-a", Symbols: []string{"SPY", "XYZ"}, Behavior: "bounded_paper_follow",
		Follow:                     &socialwatch.FollowBounds{MaxOrderNotionalCents: 2000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600},
		MaxObservationDelaySeconds: 86400, Enabled: true,
	}}}).Entry.Policy.SHA256
	if _, err := z.store.CreateCappedBook(ctx, account.DefaultCappedConfig(followBook, "broker", account.Cash, followStart.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if z.worker, err = NewFollowExitWorker(z.quotes, z.venue, "0.05"); err != nil {
		t.Fatal(err)
	}
	return z
}

func (z *followChain) id(prefix string) string { z.n++; return fmt.Sprintf("%s-%d", prefix, z.n) }

func (z *followChain) apply(at time.Time, cmd socialwatch.Command) socialwatch.Receipt {
	z.t.Helper()
	receipt, err := z.store.ApplySocialCommand(context.Background(), cmd, func() time.Time { return at })
	if err != nil {
		z.t.Fatalf("apply: %v", err)
	}
	return receipt
}

func (z *followChain) history() socialwatch.Catalog {
	z.t.Helper()
	h, err := z.store.SocialHistory(context.Background())
	if err != nil {
		z.t.Fatal(err)
	}
	return h
}

func (z *followChain) state() account.CappedState {
	z.t.Helper()
	s, err := z.store.CappedBook(context.Background(), followBook)
	if err != nil {
		z.t.Fatal(err)
	}
	return s
}

func (z *followChain) book(cmd account.BookCommand) {
	z.t.Helper()
	if _, err := z.store.ApplyCappedBook(context.Background(), followBook, z.state().Version, cmd); err != nil {
		z.t.Fatal(cmd.Kind, err)
	}
}

func (z *followChain) capture(at time.Time, post, symbol, side, kind string, revision int64) (string, string) {
	z.t.Helper()
	o := socialwatch.Original{Schema: socialwatch.CopyRecordingSchema, Source: socialwatch.SourceRef{Provider: "recorded", AccountID: "account-a", PostID: post}, Revision: revision, Kind: kind, OccurredAt: at, ObservedAt: at, Text: "x", Symbols: []string{symbol},
		Activity: &socialwatch.Activity{Kind: "observed_fill", State: "reported", SourceSymbol: symbol, Symbol: symbol, MappingVersion: "v1", Side: side, QuantityUnits: 5, QuantityUnitClaim: "shares", PriceCents: 10000, OrderRef: post}}
	if kind == "delete" {
		o.Text, o.Symbols, o.Activity = "", []string{}, nil
	}
	raw, _ := json.Marshal(o)
	id := z.id("capture")
	record := z.apply(at, socialwatch.Command{Capture: &socialwatch.CaptureCommand{ID: id, ReceiverID: z.receiver, WatchID: "watch", PolicySHA256: z.policy, EvidenceClass: "recorded_copy_unqualified", Original: string(raw), OriginalSHA256: workerplan.Digest(raw)}}).Entry.Capture
	return id, record.SHA256
}

func (z *followChain) accept(at time.Time, post, symbol, side string) socialwatch.FollowAcceptance {
	z.t.Helper()
	capture, hash := z.capture(at, post, symbol, side, "post", 1)
	p := z.apply(at, socialwatch.Command{Follow: &socialwatch.FollowCommand{ID: z.id("select"), ReceiverID: z.receiver, CaptureID: capture, CaptureSHA256: hash}}).Entry.Follow.Proposal
	return z.apply(at, socialwatch.Command{FollowAccept: &socialwatch.FollowAcceptCommand{ID: z.id("accept"), ReceiverID: z.receiver, ProposalID: p.ID, ProposalSHA256: p.SHA256}}).Entry.FollowAccept.Acceptance
}

func (z *followChain) post(at time.Time, path string, body map[string]any) (int, string) {
	z.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer follow-token")
	w := httptest.NewRecorder()
	handlerWithOptions(z.store, "follow-token", briefClock{at}, ServiceOptions{PaperBroker: z.venue}).ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// intent retains a ready execution intent through the HTTP routes.
func (z *followChain) intent(at time.Time, acceptance socialwatch.FollowAcceptance, marks map[string]string) socialwatch.FollowExecutionIntent {
	z.t.Helper()
	var receipt socialwatch.Receipt
	code, body := z.post(at, "/v1/copy-follow-acceptances/"+acceptance.ID+"/admit", map[string]any{"id": z.id("admit"), "book_id": followBook, "marks": marks})
	if code != 201 || json.Unmarshal([]byte(body), &receipt) != nil {
		z.t.Fatal(code, body)
	}
	admission := receipt.Entry.FollowAdmission.Admission
	receipt = socialwatch.Receipt{}
	code, body = z.post(at, "/v1/copy-follow-admissions/"+admission.ID+"/execute", map[string]any{"id": z.id("execute"), "marks": marks})
	if code != 201 || json.Unmarshal([]byte(body), &receipt) != nil {
		z.t.Fatal(code, body)
	}
	return receipt.Entry.FollowExecutionIntent.Intent
}

func (z *followChain) place(at time.Time, intent socialwatch.FollowExecutionIntent, marks map[string]string) (int, string) {
	z.t.Helper()
	return z.post(at, "/v1/copy-follow-execution-intents/"+intent.ID+"/place", map[string]any{"id": z.id("place"), "fee": "0.05", "marks": marks})
}

// filled places one follow and fills it a second later.
func (z *followChain) filled(at time.Time, symbol string, marks map[string]string) socialwatch.FollowExecutionIntent {
	z.t.Helper()
	intent := z.intent(at, z.accept(at, z.id("post"), symbol, "buy"), marks)
	if code, body := z.place(at, intent, marks); code != 201 {
		z.t.Fatal(code, body)
	}
	z.venue.fill(socialwatch.FollowClientOrderID(intent.ID), at.Add(time.Second))
	z.sync(at.Add(2*time.Second), marks)
	return intent
}

func (z *followChain) sync(at time.Time, marks map[string]string) {
	z.t.Helper()
	if _, err := (cappedbook.Client{Store: z.store, Broker: z.venue, BookID: followBook}).SyncState(context.Background(), at, marks); err != nil {
		z.t.Fatal(err)
	}
}

func (z *followChain) cycle(clock Clock) error {
	z.t.Helper()
	return z.worker.Cycle(context.Background(), z.store, clock)
}

func (z *followChain) sells() (out []alpaca.PaperOrder) {
	for _, o := range z.venue.orders {
		if o.Side == "sell" {
			out = append(out, o)
		}
	}
	return out
}

func (z *followChain) position(symbol string) string {
	z.t.Helper()
	s := z.state()
	snap, err := account.SnapshotCapped(s, map[string]string{"SPY": "100", "XYZ": "10", "QQQ": "100"}, followStart.AddDate(0, 1, 0))
	if err != nil {
		z.t.Fatal(err)
	}
	return snap.Positions[symbol]
}

var (
	spyMarks      = map[string]string{"SPY": "100"}
	afterDeadline = followStart.Add(3700 * time.Second)
)

func TestFollowPlaceChecksTheSourceBeforePosting(t *testing.T) {
	for name, change := range map[string]func(*followChain){
		"edited":  func(z *followChain) { z.capture(followStart, "post-a", "SPY", "buy", "edit", 2) },
		"deleted": func(z *followChain) { z.capture(followStart, "post-a", "SPY", "buy", "delete", 2) },
		"watch changed": func(z *followChain) {
			z.apply(followStart, socialwatch.Command{Policy: &socialwatch.PolicyCommand{ID: "policy-2", ReceiverID: z.receiver, PreviousSHA256: z.policy, Policy: socialwatch.Policy{
				ID: "watch", Provider: "recorded", AccountID: "account-a", Symbols: []string{"SPY"}, Behavior: "bounded_paper_follow",
				Follow:                     &socialwatch.FollowBounds{MaxOrderNotionalCents: 2000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600},
				MaxObservationDelaySeconds: 86400,
			}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			z := newFollowChain(t)
			intent := z.intent(followStart, z.accept(followStart, "post-a", "SPY", "buy"), spyMarks)
			change(z)
			if code, body := z.place(followStart, intent, spyMarks); code != 409 || z.venue.posts != 0 {
				t.Fatalf("stale source reached the venue: posts=%d %d %s", z.venue.posts, code, body)
			}
		})
	}
}

func TestFollowOrderAtTheVenueAlwaysGetsAPlacement(t *testing.T) {
	t.Run("source changes during the POST", func(t *testing.T) {
		z := newFollowChain(t)
		intent := z.intent(followStart, z.accept(followStart, "post-a", "SPY", "buy"), spyMarks)
		z.venue.onSubmit = func(alpaca.StockOrder) { z.capture(followStart, "post-a", "SPY", "buy", "edit", 2) }
		if code, body := z.place(followStart, intent, spyMarks); code != 201 || len(z.history().FollowPlacements) != 1 {
			t.Fatal("venue order not retained", code, body)
		}
	})
	t.Run("response lost and nobody retries", func(t *testing.T) {
		z := newFollowChain(t)
		intent := z.intent(followStart, z.accept(followStart, "post-a", "SPY", "buy"), spyMarks)
		clientID := socialwatch.FollowClientOrderID(intent.ID)
		z.venue.failNext = alpaca.ErrSubmissionUnknown
		if code, body := z.place(followStart, intent, spyMarks); code != 503 {
			t.Fatal(code, body)
		}
		// The POST had reached the venue after all, and the order fills.
		delete(z.venue.spent, clientID)
		limit := fmt.Sprintf("%d.%02d", intent.LimitPriceCents/100, intent.LimitPriceCents%100)
		z.venue.orders[clientID] = alpaca.PaperOrder{ID: "venue-" + clientID, ClientOrderID: clientID, Symbol: "SPY", Qty: intent.Quantity, Side: "buy", Type: "limit", TimeInForce: "day", LimitPrice: limit, Status: "new", FilledQty: "0"}
		z.venue.fill(clientID, followStart.Add(time.Second))
		if err := z.cycle(briefClock{followStart.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		placements := z.history().FollowPlacements
		if len(placements) != 1 || !placements[0].PlacedAt.Equal(followStart) {
			t.Fatalf("placement not recovered at its reservation clock: %+v", placements)
		}
		if err := z.cycle(briefClock{afterDeadline}); err != nil || len(z.sells()) != 1 {
			t.Fatal("recovered order has no exit", err, z.sells())
		}
	})
}

func TestFollowExitStartsANewAttemptAfterAFailedOne(t *testing.T) {
	for name, fail := range map[string]error{"not submitted": alpaca.ErrBackpressure, "venue rejection": alpaca.ErrPaperRejected} {
		t.Run(name, func(t *testing.T) {
			z := newFollowChain(t)
			z.filled(followStart, "SPY", spyMarks)
			z.venue.failNext = fail
			if err := z.cycle(briefClock{afterDeadline}); err == nil || len(z.sells()) != 0 {
				t.Fatal("first attempt should fail", err)
			}
			// Attempts are spaced; the position counts as unprotected meanwhile.
			if err := z.cycle(briefClock{afterDeadline.Add(10 * time.Second)}); err == nil || len(z.sells()) != 0 {
				t.Fatal("attempt repeated at once", err)
			}
			if err := z.cycle(briefClock{afterDeadline.Add(30 * time.Second)}); err != nil || len(z.sells()) != 1 {
				t.Fatal("exit never retried", err, z.sells())
			}
			z.venue.fill(z.sells()[0].ClientOrderID, afterDeadline.Add(31*time.Second))
			for i := range 3 {
				if err := z.cycle(briefClock{afterDeadline.Add(time.Duration(60+30*i) * time.Second)}); err != nil {
					t.Fatal(err)
				}
			}
			exits := z.history().FollowExits
			if len(exits) != 1 || exits[0].Attempt != 2 || len(z.sells()) != 1 || z.position("SPY") != "0.000000000" {
				t.Fatalf("exits=%+v sells=%+v position=%s", exits, z.sells(), z.position("SPY"))
			}
		})
	}
}

func TestFollowExitThatExpiresUnfilledIsTriedAgain(t *testing.T) {
	z := newFollowChain(t)
	z.filled(followStart, "SPY", spyMarks)
	for i := range 3 { // one live exit is never doubled
		if err := z.cycle(briefClock{afterDeadline.Add(time.Duration(i) * 30 * time.Second)}); err != nil || len(z.sells()) != 1 {
			t.Fatal(err, z.sells())
		}
	}
	z.venue.end("expired")
	z.quotes.bids["SPY"] = "80"
	next := followStart.Add(24 * time.Hour)
	if err := z.cycle(briefClock{next}); err != nil || len(z.sells()) != 2 {
		t.Fatal("expired exit left the shares unprotected", err, z.sells())
	}
	exits := z.history().FollowExits
	if len(exits) != 2 || exits[0].ClientOrderID == exits[1].ClientOrderID {
		t.Fatalf("exits = %+v", exits)
	}
	// The manual route reports the newest exit and posts nothing more.
	code, body := z.post(next, "/v1/copy-follow-placements/"+exits[0].PlacementID+"/exit", map[string]any{"id": "manual", "fee": "0.05", "marks": map[string]string{"SPY": "80"}})
	if code != 200 || !strings.Contains(body, `"attempt":2`) || len(z.sells()) != 2 {
		t.Fatal(code, body)
	}
}

// A crash after the reservation, or a lost response, must never become a second
// order: the same attempt is found again and retained.
func TestFollowExitRecoversTheSameAttemptAfterARestart(t *testing.T) {
	z := newFollowChain(t)
	z.filled(followStart, "SPY", spyMarks)
	z.venue.failNext = alpaca.ErrSubmissionUnknown
	if err := z.cycle(briefClock{afterDeadline}); err == nil {
		t.Fatal("lost response reported as success")
	}
	if err := z.cycle(briefClock{afterDeadline.Add(time.Hour)}); err == nil || len(z.sells()) != 0 {
		t.Fatal("unresolved exit posted again", err, z.sells())
	}
	var order account.BookOrder
	for _, e := range z.state().Events {
		if e.Order != nil && e.Order.ReduceOnly {
			order = *e.Order
		}
	}
	delete(z.venue.spent, order.ID)
	z.venue.orders[order.ID] = alpaca.PaperOrder{ID: "venue-exit", ClientOrderID: order.ID, Symbol: "SPY", Qty: order.Quantity, Side: "sell", Type: "limit", TimeInForce: "day", LimitPrice: order.Limit, Status: "new", FilledQty: "0"}
	for i := range 2 {
		if err := z.cycle(briefClock{afterDeadline.Add(time.Hour + time.Duration(i+1)*time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	exits := z.history().FollowExits
	if len(exits) != 1 || exits[0].VenueOrderID != "venue-exit" || !exits[0].PlacedAt.Equal(afterDeadline) || len(z.sells()) != 1 {
		t.Fatalf("exits=%+v sells=%+v", exits, z.sells())
	}
}

func TestFollowExitWorksOnAHaltedBook(t *testing.T) {
	z := newFollowChain(t)
	z.filled(followStart, "SPY", spyMarks)
	z.book(account.BookCommand{ID: "halt", Kind: "halt", At: followStart.Add(time.Minute)})
	if err := z.cycle(briefClock{afterDeadline}); err != nil || len(z.sells()) != 1 {
		t.Fatal("halt stopped a protective exit", err, z.sells())
	}
}

// The second due exit reads its own clock, so the first one's fill, which lands
// after the cycle began, is not dated in its future.
func TestFollowExitsInOneCycleReadTheirOwnClock(t *testing.T) {
	z := newFollowChain(t)
	z.filled(followStart, "SPY", spyMarks)
	z.filled(followStart.Add(10*time.Second), "XYZ", map[string]string{"SPY": "100", "XYZ": "10"})
	z.quotes.bids["XYZ"] = "10"
	clock := &followTicks{at: afterDeadline}
	z.venue.onSubmit = func(o alpaca.StockOrder) { z.venue.fill(o.ClientOrderID, clock.at.Add(500*time.Millisecond)) }
	if err := z.cycle(clock); err != nil {
		t.Fatal(err)
	}
	if s := z.state(); len(z.sells()) != 2 || s.Events[len(s.Events)-1].Kind == "halt" {
		t.Fatalf("sells=%+v last=%+v", z.sells(), s.Events[len(s.Events)-1])
	}
}

func TestFollowAcceptanceIsPlacedOnce(t *testing.T) {
	z := newFollowChain(t)
	acceptance := z.accept(followStart, "post-a", "SPY", "buy")
	for i := range 4 {
		at := followStart.Add(time.Duration(i) * time.Second)
		code, body := z.place(at, z.intent(at, acceptance, spyMarks), spyMarks)
		if want := 201; i == 0 && code != want || i > 0 && (code != 409 || !strings.Contains(body, "acceptance_already_placed")) {
			t.Fatal(i, code, body)
		}
	}
	if h := z.history(); z.venue.posts != 1 || len(h.FollowPlacements) != 1 {
		t.Fatalf("posts=%d placements=%d", z.venue.posts, len(h.FollowPlacements))
	}
}

func TestFollowExitSkipsOnlyTheFollowWithoutAQuote(t *testing.T) {
	z := newFollowChain(t)
	both := map[string]string{"SPY": "100", "XYZ": "10"}
	z.filled(followStart, "XYZ", map[string]string{"XYZ": "10"})
	z.filled(followStart.Add(10*time.Second), "SPY", both)
	if err := z.cycle(briefClock{afterDeadline}); err == nil {
		t.Fatal("missing quote not reported")
	}
	if s := z.sells(); len(s) != 1 || s[0].Symbol != "SPY" {
		t.Fatalf("sells = %+v", s)
	}
	if ready := z.worker.Readiness(afterDeadline); ready.Ready || ready.Code != "follow_exit_quote_invalid" || len(ready.EvidenceRefs) != 1 {
		t.Fatalf("readiness = %+v", ready)
	}
	// Once SPY is sold, only the symbol still followed is asked for.
	z.venue.fill(z.sells()[0].ClientOrderID, afterDeadline.Add(time.Second))
	z.sync(afterDeadline.Add(time.Minute), both)
	z.quotes.asked = nil
	_ = z.cycle(briefClock{afterDeadline.Add(2 * time.Minute)})
	if strings.Join(z.quotes.asked, ",") != "XYZ" {
		t.Fatal("asked for", z.quotes.asked)
	}
}

func TestFollowIntentExpires(t *testing.T) {
	z := newFollowChain(t)
	intent := z.intent(followStart, z.accept(followStart, "post-a", "SPY", "buy"), spyMarks)
	if code, body := z.place(followStart.Add(followIntentLife+time.Second), intent, spyMarks); code != 409 || !strings.Contains(body, "intent_expired") || z.venue.posts != 0 {
		t.Fatal("old mark accepted", code, body)
	}
	if code, body := z.place(followStart.Add(followIntentLife), intent, spyMarks); code != 201 {
		t.Fatal(code, body)
	}
}

func TestFollowSellsOnlyItsOwnShares(t *testing.T) {
	z := newFollowChain(t)
	// Another sleeve holds 1 SPY in the same book.
	other := account.BookOrder{ID: "other", Symbol: "SPY", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", AllocationID: "a", SleeveID: "other", StrategyID: "s", At: followStart}
	z.book(account.BookCommand{ID: "reserve-other", Kind: "reserve", At: followStart, Order: &other, Marks: spyMarks})
	z.book(account.BookCommand{ID: "bind-other", Kind: "bind", At: followStart, OrderID: "other", VenueOrderID: "venue-other"})
	z.book(account.BookCommand{ID: "fill-other", Kind: "fill", At: followStart, Marks: spyMarks, Fill: &account.BookFill{ID: "fill-other", OrderID: "other", VenueOrderID: "venue-other", Symbol: "SPY", Quantity: "1", Price: "100", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: followStart}})
	preview := PreviewFollowAdmission(z.accept(followStart, "post-a", "SPY", "sell"), z.state(), spyMarks, followStart)
	if !strings.Contains(strings.Join(preview.Reasons, ","), "insufficient_long_position") {
		t.Fatalf("copied sale may sell another sleeve's shares: %+v", preview)
	}
	order := account.BookOrder{ID: "copied-sale", Symbol: "SPY", Quantity: "0.2", Limit: "100", Side: "sell", Fee: "0.05", AllocationID: "i", SleeveID: followSleeve, StrategyID: "copy_follow", ReduceOnly: true, At: followStart}
	if _, err := (cappedbook.Client{Store: z.store, Broker: z.venue, BookID: followBook}).SubmitReserved(context.Background(), order, spyMarks); !errors.Is(err, cappedbook.ErrRiskRefused) || z.venue.posts != 0 {
		t.Fatal("sold another sleeve's shares", err)
	}
}

// A copied sale takes shares from the follow sleeve, so the bought placement's
// own exit must not sell them again.
func TestFollowExitLeavesSharesACopiedSaleSold(t *testing.T) {
	z := newFollowChain(t)
	z.filled(followStart, "SPY", spyMarks)
	z.filled(followStart.Add(10*time.Second), "SPY", spyMarks)
	at := followStart.Add(time.Minute)
	intent := z.intent(at, z.accept(at, "post-sell", "SPY", "sell"), spyMarks)
	if code, body := z.place(at, intent, spyMarks); code != 201 {
		t.Fatal(code, body)
	}
	z.venue.fill(socialwatch.FollowClientOrderID(intent.ID), at.Add(time.Second))
	z.venue.onSubmit = func(o alpaca.StockOrder) { z.venue.fill(o.ClientOrderID, afterDeadline) }
	for i := range 3 {
		if err := z.cycle(briefClock{afterDeadline.Add(time.Duration(i) * 30 * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if p := z.position("SPY"); p != "0.000000000" {
		t.Fatal("position", p)
	}
}

func TestFollowEntryThatDiedUnfilledLeavesTheWorker(t *testing.T) {
	z := newFollowChain(t)
	for i := range 3 {
		at := followStart.Add(time.Duration(i) * time.Second)
		intent := z.intent(at, z.accept(at, z.id("post"), "SPY", "buy"), spyMarks)
		if code, body := z.place(at, intent, spyMarks); code != 201 {
			t.Fatal(code, body)
		}
		id := socialwatch.FollowClientOrderID(intent.ID)
		o := z.venue.orders[id]
		o.Status = "expired"
		z.venue.orders[id] = o
	}
	if err := z.cycle(briefClock{afterDeadline}); err != nil {
		t.Fatal(err)
	}
	z.venue.lookups, z.quotes.asked = 0, nil
	if err := z.cycle(briefClock{afterDeadline.Add(time.Minute)}); err != nil || z.venue.lookups != 0 || len(z.quotes.asked) != 0 {
		t.Fatal("dead entries still polled", err, z.venue.lookups, z.quotes.asked)
	}
}

func TestFollowRefusesABookSomethingElseTrades(t *testing.T) {
	z := newFollowChain(t)
	acceptance := z.accept(followStart, "post-a", "SPY", "buy")
	intent := z.intent(followStart, acceptance, spyMarks)
	// Even an order that never reached the venue marks the book as shared.
	other := account.BookOrder{ID: "other", Symbol: "SPY", Quantity: "0.1", Limit: "100", Side: "buy", Fee: "0", AllocationID: "a", SleeveID: "other", StrategyID: "s", At: followStart}
	z.book(account.BookCommand{ID: "reserve-other", Kind: "reserve", At: followStart, Order: &other, Marks: spyMarks})
	z.book(account.BookCommand{ID: "reject-other", Kind: "reject", At: followStart, OrderID: "other"})
	if code, body := z.place(followStart, intent, spyMarks); code != 409 || !strings.Contains(body, "book_not_dedicated_to_follow") || z.venue.posts != 0 {
		t.Fatal(code, body)
	}
	code, body := z.post(followStart, "/v1/copy-follow-acceptances/"+acceptance.ID+"/admit", map[string]any{"id": "admit-shared", "book_id": followBook, "marks": spyMarks})
	if code != 201 || !strings.Contains(body, "book_not_dedicated_to_follow") || !strings.Contains(body, "not_admitted") {
		t.Fatal(code, body)
	}
}
