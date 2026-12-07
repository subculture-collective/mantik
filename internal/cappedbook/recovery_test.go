package cappedbook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/recoverydrill"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// drillVenue stands in for the Alpaca paper API behind the real adapter. It
// counts every POST per client ID, so a test can prove no order was sent twice.
type drillVenue struct {
	mu     sync.Mutex
	orders map[string]alpaca.PaperOrder
	posts  map[string]int
	fills  []json.RawMessage
}

func newDrillVenue(t *testing.T) *drillVenue {
	t.Helper()
	v := &drillVenue{orders: map[string]alpaca.PaperOrder{}, posts: map[string]int{}}
	old := http.DefaultTransport
	http.DefaultTransport = v
	t.Cleanup(func() { http.DefaultTransport = old })
	return v
}

func (v *drillVenue) RoundTrip(r *http.Request) (*http.Response, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	reply := func(status int, body any) (*http.Response, error) {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw))), Request: r}, nil
	}
	if r.URL.Host != "paper-api.alpaca.markets" {
		return nil, errors.New("unexpected venue host " + r.URL.Host)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v2/account":
		return reply(200, map[string]any{"id": "paper-account", "status": "ACTIVE"})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/assets/"):
		return reply(200, map[string]any{"symbol": strings.TrimPrefix(r.URL.Path, "/v2/assets/"), "class": "us_equity", "tradable": true})
	case r.Method == http.MethodPost && r.URL.Path == "/v2/orders":
		var o alpaca.StockOrder
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			return nil, err
		}
		v.posts[o.ClientOrderID]++
		if _, exists := v.orders[o.ClientOrderID]; exists {
			return reply(422, map[string]any{"message": "client_order_id must be unique"})
		}
		order := alpaca.PaperOrder{ID: "venue-" + o.ClientOrderID, ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Qty: o.Qty, Side: o.Side, Type: o.Type, TimeInForce: o.TimeInForce, LimitPrice: o.LimitPrice, FilledQty: "0", Status: "new"}
		v.orders[o.ClientOrderID] = order
		return reply(200, order)
	case r.Method == http.MethodGet && r.URL.Path == "/v2/orders:by_client_order_id":
		if o, ok := v.orders[r.URL.Query().Get("client_order_id")]; ok {
			return reply(200, o)
		}
		return reply(404, map[string]any{"message": "order not found"})
	case r.Method == http.MethodGet && r.URL.Path == "/v2/account/activities/FILL":
		return reply(200, v.fills)
	}
	return nil, errors.New("unexpected venue request " + r.Method + " " + r.URL.Path)
}

// fill executes part of an order at its limit price.
func (v *drillVenue) fill(t *testing.T, clientID, qty string, at time.Time) {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	o, ok := v.orders[clientID]
	if !ok {
		t.Fatal("no venue order", clientID)
	}
	o.FilledQty = addDecimal(o.FilledQty, qty)
	o.Status = "partially_filled"
	if sameDecimal(o.FilledQty, o.Qty) {
		o.Status = "filled"
	}
	v.orders[clientID] = o
	v.fills = append(v.fills, json.RawMessage(fmt.Sprintf(`{"id":"fill-%d","order_id":%q,"symbol":%q,"qty":%q,"price":%q,"side":%q,"transaction_time":%q}`,
		len(v.fills)+1, o.ID, o.Symbol, qty, o.LimitPrice, o.Side, at.Format(time.RFC3339Nano))))
}

func (v *drillVenue) postCount(id string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.posts[id]
}

// drillProcess is one run of the service: its own journal lock and adapter.
type drillProcess struct {
	journal *alpaca.Journal
	trader  *alpaca.PaperTrader
	client  Client
}

func startDrillProcess(t *testing.T, store storage.CappedBookStore, dir string) drillProcess {
	t.Helper()
	j, err := alpaca.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	trader, err := alpaca.NewPaperTrader(alpaca.PaperCredentials{OAuthToken: "fixture-only"}, "paper-account", j)
	if err != nil {
		t.Fatal(err)
	}
	return drillProcess{j, trader, Client{Store: store, Broker: trader, BookID: "book"}}
}

// stop releases the journal lock as the kernel does when a process dies.
func (p drillProcess) stop(t *testing.T) {
	t.Helper()
	if err := p.journal.Close(); err != nil {
		t.Fatal(err)
	}
}

type drillCrash struct{ point string }

// crashDuring arms one interruption point and runs work until the process
// would exit there. A panic stands in for the exit; the next process starts
// from the same store and journal directory.
func crashDuring(t *testing.T, point string, work func()) {
	t.Helper()
	t.Setenv(recoverydrill.Env, point)
	recoverydrill.Exit = func(int) { panic(drillCrash{point}) }
	defer func() {
		recoverydrill.Exit = os.Exit
		t.Setenv(recoverydrill.Env, "")
		if r := recover(); r != (drillCrash{point}) {
			t.Fatal("work did not stop at", point, r)
		}
	}()
	work()
}

func drillBook(t *testing.T) (storage.CappedBookStore, time.Time) {
	t.Helper()
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	store := storage.NewMemory()
	if _, err := store.CreateCappedBook(context.Background(), account.DefaultCappedConfig("book", "paper-account", account.Cash, at)); err != nil {
		t.Fatal(err)
	}
	return store, at
}

func drillIdentity(t *testing.T, store storage.CappedBookStore, dir string) RecoveryIdentity {
	t.Helper()
	j, err := alpaca.OpenExistingJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	id, err := Recovery(context.Background(), store, "book", j)
	if err != nil {
		t.Fatal(err)
	}
	if !id.Replay.HistoryVerified || id.ProviderRequests != 0 {
		t.Fatal("identity did not verify history offline", id)
	}
	return id
}

func drillOrder(id RecoveryIdentity, clientID string) RecoveryOrder {
	for _, o := range id.Orders {
		if o.ClientOrderID == clientID {
			return o
		}
	}
	return RecoveryOrder{}
}

func findingCodes(id RecoveryIdentity) []string {
	codes := []string{}
	for _, f := range id.Findings {
		codes = append(codes, f.Code)
	}
	return codes
}

// Each point stops the process at a different place in one order's life.
// After a restart, recovery never sends the order twice and never drops the
// reservation before the venue settles what happened to it.
func TestRecoveryDrillOrderInterruptionsNeverDuplicateOrLoseTheOrder(t *testing.T) {
	cases := []struct {
		point, adapter, book string
		posts                int
		findings             []string
	}{
		{recoverydrill.BookReserved, "none", "reserved", 0, []string{FindingReservationWithoutRecord}},
		{recoverydrill.IntentRetained, "intent", "reserved", 0, []string{}},
		{recoverydrill.OrderPosted, "intent", "reserved", 1, []string{}},
		{recoverydrill.OrderBound, "intent", "bound", 1, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.point, func(t *testing.T) {
			ctx := context.Background()
			venue := newDrillVenue(t)
			store, at := drillBook(t)
			dir := filepath.Join(t.TempDir(), "paper")
			o := account.BookOrder{ID: "sized-drill", Symbol: "SPY", Quantity: "2", Limit: "100", Side: "buy", Fee: "0", At: at}
			marks := map[string]string{"SPY": "100"}

			first := startDrillProcess(t, store, dir)
			crashDuring(t, tc.point, func() { _, _ = first.client.submitLedgerTest(ctx, o, marks) })
			first.stop(t)

			crashed := drillIdentity(t, store, dir)
			got := drillOrder(crashed, o.ID)
			if got.Adapter != tc.adapter || got.Book != tc.book || !slices.Equal(crashed.Pending, []string{o.ID}) || venue.postCount(o.ID) != tc.posts || !slices.Equal(findingCodes(crashed), tc.findings) {
				t.Fatal("state after the interruption", got, crashed.Pending, venue.postCount(o.ID), crashed.Findings)
			}

			second := startDrillProcess(t, store, dir)
			_, err := second.client.SyncState(ctx, at.Add(time.Minute), marks)
			switch tc.point {
			case recoverydrill.BookReserved:
				// No intent and the venue has no order: release the reservation.
				if err != nil {
					t.Fatal(err)
				}
			case recoverydrill.IntentRetained:
				// The POST never left, but only the venue can say so. Until the
				// operator resolves it, the reservation stays.
				second.stop(t)
				if !errors.Is(err, alpaca.ErrSubmissionUnknown) || !slices.Equal(drillIdentity(t, store, dir).Pending, []string{o.ID}) {
					t.Fatal("unresolved intent released or misreported", err)
				}
				second = startDrillProcess(t, store, dir)
				old := time.Now().Add(-11 * time.Minute)
				if err = os.Chtimes(filepath.Join(dir, "paper-intent-"+o.ID+".json"), old, old); err != nil {
					t.Fatal(err)
				}
				if err = second.trader.ResolveAbsent(ctx, o.ID, 10*time.Minute); err != nil {
					t.Fatal(err)
				}
				if _, err = second.client.SyncState(ctx, at.Add(2*time.Minute), marks); err != nil {
					t.Fatal(err)
				}
			default:
				// The venue holds the order: bind it, then import its fill once.
				second.stop(t)
				if err != nil || drillOrder(drillIdentity(t, store, dir), o.ID).Book != "bound" {
					t.Fatal("venue order not recovered by lookup", err)
				}
				second = startDrillProcess(t, store, dir)
				venue.fill(t, o.ID, "2", at.Add(2*time.Minute))
				if _, err = second.client.SyncState(ctx, at.Add(3*time.Minute), marks); err != nil {
					t.Fatal(err)
				}
			}
			second.stop(t)

			recovered := drillIdentity(t, store, dir)
			want := map[string]string{}
			if tc.posts == 1 {
				want["SPY"] = "2.000000000"
			}
			if len(recovered.Pending) != 0 || len(recovered.Findings) != 0 || !reflect.DeepEqual(recovered.Positions, want) || venue.postCount(o.ID) != tc.posts {
				t.Fatal("recovery lost or duplicated the order", recovered, venue.postCount(o.ID))
			}
			// Retrying the original submission sends nothing more.
			third := startDrillProcess(t, store, dir)
			_, _ = third.client.submitLedgerTest(ctx, o, marks)
			third.stop(t)
			again := drillIdentity(t, store, dir)
			if venue.postCount(o.ID) != tc.posts || len(again.Pending) != 0 || !reflect.DeepEqual(again.Positions, want) {
				t.Fatal("retry after recovery sent or reserved the order again", venue.postCount(o.ID), again)
			}
		})
	}
}

// Fills are the venue's effect and the book's fill events acknowledge them.
// A sync stopped part way records the remaining fills once after a restart.
func TestRecoveryDrillFillInterruptionsRecordEachFillOnce(t *testing.T) {
	for _, tc := range []struct {
		point    string
		recorded int
	}{{recoverydrill.FillsRead, 0}, {recoverydrill.FillRecorded, 1}} {
		t.Run(tc.point, func(t *testing.T) {
			ctx := context.Background()
			venue := newDrillVenue(t)
			store, at := drillBook(t)
			dir := filepath.Join(t.TempDir(), "paper")
			o := account.BookOrder{ID: "sized-fills", Symbol: "SPY", Quantity: "2", Limit: "100", Side: "buy", Fee: "0", At: at}
			marks := map[string]string{"SPY": "100"}

			first := startDrillProcess(t, store, dir)
			if _, err := first.client.submitLedgerTest(ctx, o, marks); err != nil {
				t.Fatal(err)
			}
			venue.fill(t, o.ID, "1", at.Add(time.Minute))
			venue.fill(t, o.ID, "1", at.Add(2*time.Minute))
			crashDuring(t, tc.point, func() { _, _ = first.client.SyncState(ctx, at.Add(3*time.Minute), marks) })
			first.stop(t)

			crashed := drillIdentity(t, store, dir)
			if len(crashed.FillIDs) != tc.recorded || !slices.Equal(crashed.Pending, []string{o.ID}) {
				t.Fatal("state after the interruption", crashed.FillIDs, crashed.Pending)
			}
			second := startDrillProcess(t, store, dir)
			if _, err := second.client.SyncState(ctx, at.Add(4*time.Minute), marks); err != nil {
				t.Fatal(err)
			}
			second.stop(t)
			recovered := drillIdentity(t, store, dir)
			if !slices.Equal(recovered.FillIDs, []string{"fill-1", "fill-2"}) || len(recovered.Pending) != 0 || recovered.Positions["SPY"] != "2.000000000" || recovered.Cash != "1800.000000000" || drillOrder(recovered, o.ID).Book != "released" {
				t.Fatal("fills lost or doubled", recovered)
			}
			third := startDrillProcess(t, store, dir)
			if _, err := third.client.SyncState(ctx, at.Add(5*time.Minute), marks); err != nil {
				t.Fatal(err)
			}
			third.stop(t)
			if again := drillIdentity(t, store, dir); again.Version != recovered.Version || again.StateSHA256 != recovered.StateSHA256 || venue.postCount(o.ID) != 1 {
				t.Fatal("a repeated sync acknowledged a fill twice", again.Version, recovered.Version)
			}
		})
	}
}

// A journal restored from a copy taken before the order has no intent for an
// order the venue holds. Recovery must refuse to release the reservation, and
// the matching journal must still recover it.
func TestRecoveryDrillRefusesAJournalOlderThanTheBook(t *testing.T) {
	ctx := context.Background()
	venue := newDrillVenue(t)
	store, at := drillBook(t)
	root := t.TempDir()
	dir := filepath.Join(root, "paper")
	o := account.BookOrder{ID: "sized-skew", Symbol: "SPY", Quantity: "2", Limit: "100", Side: "buy", Fee: "0", At: at}
	marks := map[string]string{"SPY": "100"}

	first := startDrillProcess(t, store, dir)
	stale, err := first.journal.Archive(ctx, filepath.Join(root, "stale-archive"))
	if err != nil {
		t.Fatal(err)
	}
	crashDuring(t, recoverydrill.OrderPosted, func() { _, _ = first.client.submitLedgerTest(ctx, o, marks) })
	first.stop(t)
	restored := filepath.Join(root, "restored")
	if _, err = alpaca.RestoreArchive(ctx, stale.Path, stale.SHA256, restored); err != nil {
		t.Fatal(err)
	}

	skewed := drillIdentity(t, store, restored)
	if !slices.Equal(findingCodes(skewed), []string{FindingReservationWithoutRecord}) {
		t.Fatal("skewed pair not flagged", skewed.Findings)
	}
	wrong := startDrillProcess(t, store, restored)
	if _, err = wrong.client.SyncState(ctx, at.Add(time.Minute), marks); !errors.Is(err, alpaca.ErrJournalBehindVenue) {
		t.Fatal("stale journal released a live venue order", err)
	}
	wrong.stop(t)
	if after := drillIdentity(t, store, restored); !slices.Equal(after.Pending, []string{o.ID}) || after.Journal.Aborts != 0 {
		t.Fatal("stale journal changed the obligation", after)
	}

	right := startDrillProcess(t, store, dir)
	if _, err = right.client.SyncState(ctx, at.Add(2*time.Minute), marks); err != nil {
		t.Fatal(err)
	}
	right.stop(t)
	if got := drillOrder(drillIdentity(t, store, dir), o.ID); got.Book != "bound" || venue.postCount(o.ID) != 1 {
		t.Fatal("matching journal did not recover the order", got)
	}
}

// A coherent backup restores to an equal identity: the same book head and the
// same journal inventory, including every order fence.
func TestRecoveryIdentitySurvivesJournalArchiveAndRestore(t *testing.T) {
	ctx := context.Background()
	venue := newDrillVenue(t)
	store, at := drillBook(t)
	root := t.TempDir()
	dir := filepath.Join(root, "paper")
	marks := map[string]string{"SPY": "100"}
	p := startDrillProcess(t, store, dir)
	filled := account.BookOrder{ID: "sized-filled", Symbol: "SPY", Quantity: "2", Limit: "100", Side: "buy", Fee: "0", At: at}
	if _, err := p.client.submitLedgerTest(ctx, filled, marks); err != nil {
		t.Fatal(err)
	}
	venue.fill(t, filled.ID, "2", at.Add(time.Minute))
	open := filled
	open.ID, open.At = "sized-open", at.Add(2*time.Minute)
	if _, err := p.client.submitLedgerTest(ctx, open, marks); err != nil {
		t.Fatal(err)
	}
	if _, err := p.client.SyncState(ctx, at.Add(3*time.Minute), marks); err != nil {
		t.Fatal(err)
	}
	archive, err := p.journal.Archive(ctx, filepath.Join(root, "archive"))
	if err != nil {
		t.Fatal(err)
	}
	p.stop(t)
	before := drillIdentity(t, store, dir)
	restored := filepath.Join(root, "restored")
	if _, err = alpaca.RestoreArchive(ctx, archive.Path, archive.SHA256, restored); err != nil {
		t.Fatal(err)
	}
	after := drillIdentity(t, store, restored)
	if !reflect.DeepEqual(before, after) || !slices.Equal(after.Pending, []string{open.ID}) || after.Positions["SPY"] != "2.000000000" || after.Journal.Intents != 2 {
		t.Fatal("restored identity differs", before, after)
	}
}

func TestRecoveryFindingsFlagABookOlderThanItsJournal(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	state, err := account.NewCappedState(account.DefaultCappedConfig("book", "paper-account", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	o := account.BookOrder{ID: "sized-bound", Symbol: "SPY", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at}
	for _, c := range []account.BookCommand{{ID: "reserve-" + o.ID, Kind: "reserve", At: at, Order: &o, Marks: map[string]string{"SPY": "100"}}, {ID: "bind-" + o.ID, Kind: "bind", At: at, OrderID: o.ID, VenueOrderID: "venue-1"}} {
		if state, err = account.ApplyCappedCommand(state, c); err != nil {
			t.Fatal(err)
		}
	}
	changed := alpaca.StockOrder{ClientOrderID: "sized-unknown", Symbol: "SPY", Qty: "1", Side: "buy", Type: "limit", TimeInForce: "day", LimitPrice: "100"}
	id, err := RecoveryFromState(state, alpaca.PaperRecords{Intents: map[string]alpaca.StockOrder{changed.ClientOrderID: changed}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(findingCodes(id), []string{FindingBoundWithoutIntent, FindingIntentWithoutReservation}) {
		t.Fatal(id.Findings)
	}
	changed.ClientOrderID, changed.Qty = o.ID, "2"
	if id, err = RecoveryFromState(state, alpaca.PaperRecords{Intents: map[string]alpaca.StockOrder{o.ID: changed}}); err != nil || !slices.Equal(findingCodes(id), []string{FindingIntentDiffers}) {
		t.Fatal(id.Findings, err)
	}
}
