package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Only the existing loopback transport can reach this venue. A timed-out
// entry is recovered as a fill by client ID after both journals reopen.
type rehearsalVenue struct {
	mu                sync.Mutex
	orders            []alpaca.StockOrder
	recovered, closed bool
}

func (v *rehearsalVenue) serve(f *stockFixture, w http.ResponseWriter, r *http.Request) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	reply := func(format string, args ...any) {
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			w.WriteHeader(500)
		}
	}
	at := f.review.At
	switch r.URL.Path {
	case "/v2/assets/SPY":
		reply(`{"symbol":"SPY","class":"us_equity","tradable":true}`)
	case "/v2/positions/SPY":
		reply(`{"symbol":"SPY","qty":"0.04","qty_available":"0.04","side":"long"}`)
	case "/v2/account/activities/FILL":
		if !v.recovered {
			reply("[]")
			break
		}
		reply(`[{"id":"buy-receipt","order_id":"buy","symbol":"SPY","qty":"0.04","price":"99","side":"buy","transaction_time":%q}`, at.Add(2*time.Second).Format(time.RFC3339Nano))
		if v.closed {
			reply(`,{"id":"sale-receipt","order_id":"sell","symbol":"SPY","qty":"0.04","price":"94","side":"sell","transaction_time":%q}`, at.Add(6*time.Second).Format(time.RFC3339Nano))
		}
		reply("]")
	case "/v2/orders", "/v2/orders:by_client_order_id":
		id := r.URL.Query().Get("client_order_id")
		if r.Method == http.MethodPost {
			var order alpaca.StockOrder
			if json.NewDecoder(r.Body).Decode(&order) != nil {
				w.WriteHeader(400)
				return true
			}
			v.orders = append(v.orders, order)
			id = order.ClientOrderID
		}
		for _, o := range v.orders {
			if id != o.ClientOrderID {
				continue
			}
			if !v.recovered {
				w.WriteHeader(http.StatusGatewayTimeout)
				return true
			}
			status, qty := "new", "0"
			if o.Side == "buy" || v.closed {
				status, qty = "filled", "0.04"
			}
			reply(`{"id":%q,"client_order_id":%q,"symbol":"SPY","qty":"0.04","side":%q,"type":"limit","time_in_force":"day","limit_price":%q,"filled_qty":%q,"status":%q}`, o.Side, id, o.Side, o.LimitPrice, qty, status)
			return true
		}
		w.WriteHeader(404)
	default:
		return false
	}
	return true
}

func TestPostgresContractsPortfolioRehearsal(t *testing.T) {
	ctx := t.Context()
	store := qualificationPostgres(t)
	venue := new(rehearsalVenue)
	f := stockFixtureWithBroker(t, store, venue.serve)
	b, at := f.Binding, f.now
	b.Budget.ReserveMicros = 95_000_000
	feed := newQuotePublisher(t, store, at.Add(-time.Second))
	feed.at = at
	feed.quote("competition", 9900)
	in, policy := stockRuntimeInbox(t, store, feed, b, f.review.Session)
	recordLongshotMarket(t, store, at)
	k := routeReview(t, store, b, at, "taker", 1_000_000)
	sig, err := ShadowKalshi(k.Recipe.Spec(), k.Decision, k.Terms)
	if err != nil {
		t.Fatal(err)
	}
	o := sig.Opportunity()
	maps.Copy(policy.Strategies, k.Policy.Strategies)
	maps.Copy(policy.Instruments, k.Policy.Instruments)
	in.Kalshi = []PortfolioKalshiSignal{{RecipeID: o.StrategyVersion, Decision: k.Decision, Terms: k.Terms}}
	c := k.Cost
	in.Estimates = append(in.Estimates, PortfolioEstimate{Observation: c.Observation, SourceID: c.SourceID, EvidenceID: sig.proposal.EvidenceID, QuoteID: c.QuoteID, Basis: c.Basis, NetEdgeBPS: c.NetEdgeBPS, FeeBoundMicros: &c.FeeBoundMicros})
	schedule := PortfolioSchedule{Binding: b, Policy: policy, Interval: time.Second, Protect: true, Start: at, End: at.Add(time.Minute)}
	var grant PortfolioGrant
	var outage error
	start := func() *PortfolioRuntime {
		w, err := NewPortfolioRuntime(schedule, f.Trader, func() (PortfolioInbox, error) { return in, outage }, func() (PortfolioGrant, error) { return grant, nil })
		if err != nil {
			t.Fatal(err)
		}
		w.recipes[o.StrategyVersion] = k.Recipe
		return w
	}
	w := start()
	w.Run(ctx, store, singlePortfolioTick{at})
	status := runtimeStatus(t, store, w, at)
	if status.Preview == nil || status.Allocation == nil || len(status.Allocation.Decisions) != 2 {
		t.Fatal("missing competition", status, status.Allocation)
	}
	original, err := ReadPortfolioReview(ctx, store, b, status.Preview.ReviewID)
	if err != nil || original.Plan.StockMicros != 3_960_000 || original.Plan.KalshiMicros != 972_100 || original.Plan.IdleMicros != 67_900 {
		t.Fatal(err, status.Allocation)
	}
	// Grant absence leaves the winner unsubmitted. A competing venue cannot
	// take its place, even with the winning grant.
	if readReserved(t, store, b, at).ReservationVersion != 0 || status.Entry != "paused" {
		t.Fatal("entry without a grant")
	}
	grant = *status.Preview
	stock := in.Dispatch
	in.Dispatch = &PortfolioDispatch{OpportunityID: o.ID, Terms: k.Terms, Plan: k.Plan, Sleeve: b.KalshiSleeveID}
	w.review(ctx, store, f.Now)
	if w.status.Entry != "refused" || readReserved(t, store, b, at).ReservationVersion != 0 {
		t.Fatal("bypassed winner")
	}
	in.Dispatch = stock
	f.now = at.Add(time.Second)
	w.review(ctx, store, f.Now)
	pending := readReserved(t, store, b, f.now)
	if w.status.Entry != "reconcile" || pending.ReservationVersion != 2 || pending.Capital.Stocks.PendingMicros != 3_960_000 || pending.Capital.UncommittedMicros != 1_040_000 {
		t.Fatal("unconfirmed order released", w.status, pending.Capital)
	}
	if err = f.journal.Close(); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = storage.OpenPostgres(ctx, qualificationPostgresURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	f.open(t)
	f.Store = store
	feed.publisher = store
	venue.mu.Lock()
	venue.recovered = true
	venue.mu.Unlock()
	f.now = at.Add(3 * time.Second)
	w = start()
	w.Run(ctx, store, singlePortfolioTick{f.now})
	filled := readReserved(t, store, b, f.now)
	if filled.ReservationVersion != 2 || filled.Capital.Stocks.DeployedMicros != 3_960_000 || filled.Capital.Stocks.PendingMicros != 0 || filled.Capital.UncommittedMicros != 1_040_000 {
		t.Fatal("recovered spend", w.status, filled.Capital)
	}
	grant = PortfolioGrant{}
	outage = errors.New("synthetic inbox outage")
	f.now = at.Add(5 * time.Second)
	feed.at = f.now
	feed.quote("stop", 9400)
	w.review(ctx, store, f.Now)
	w.protect(ctx, store, f.Now)
	if w.status.Review != "unavailable" || w.status.Protection != "healthy" {
		t.Fatal(w.status)
	}
	venue.mu.Lock()
	venue.closed = true
	venue.mu.Unlock()
	f.now = at.Add(7 * time.Second)
	w.protect(ctx, store, f.Now)
	w.protect(ctx, store, f.Now)
	// Disarm the runtime after reconciliation. The readback must remain
	// replayable from storage after the workers are removed.
	if disabled := runtimeStatus(t, store, nil, f.now); disabled.Entry != "disabled" || disabled.Protection != "disabled" {
		t.Fatal(disabled)
	}
	if replay, err := ReadPortfolioReview(ctx, store, b, original.ID); err != nil || replay.Snapshot.SHA256 != original.Snapshot.SHA256 || replay.Plan.IdleMicros != original.Plan.IdleMicros {
		t.Fatal("lost original review", err)
	}
	stocks, err := store.ForwardTrials(ctx)
	if err != nil || len(stocks) != 0 {
		t.Fatal("changed stock trials", err)
	}
	contracts, err := store.KalshiForwardTrials(ctx)
	if err != nil || len(contracts) != 0 {
		t.Fatal("changed simulator trials", err)
	}
	venue.mu.Lock()
	defer venue.mu.Unlock()
	if len(venue.orders) != 2 || venue.orders[0].Side != "buy" || venue.orders[1].Side != "sell" || venue.orders[1].Qty != "0.040000000" {
		t.Fatal("orders", venue.orders, w.status)
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil || len(bindings) != 1 {
		t.Fatal(err, len(bindings))
	}
	h, err := store.ReviewPosition(ctx, bindings[0], 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := h.Records[len(h.Records)-1].Position
	final := readReserved(t, store, b, f.now)
	if p.Open() != 0 || p.Entered != 40_000_000 || p.Exited != p.Entered || final.ReservationVersion != 2 || final.Capital.Stocks.PendingMicros+final.Capital.Stocks.DeployedMicros != 0 || final.Capital.Kalshi.PendingMicros+final.Capital.Kalshi.DeployedMicros != 0 {
		t.Fatal("reconciliation", p, final.Capital)
	}
	t.Log("one buy, one covered sale, two reservation records, zero open units or claims")
}
