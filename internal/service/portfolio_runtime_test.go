package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type singlePortfolioTick struct{ at time.Time }

func (c singlePortfolioTick) Now() time.Time                          { return c.at }
func (singlePortfolioTick) Wait(context.Context, time.Duration) error { return context.Canceled }

func runtimeStatus(t *testing.T, store storage.Store, w *PortfolioRuntime, at time.Time) PortfolioStatus {
	t.Helper()
	const token = "synthetic-portfolio-test"
	handler, err := HandlerWithOptions(store, token, singlePortfolioTick{at}, ServiceOptions{PortfolioRuntime: w})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/portfolio-runtime", nil)
	denied := httptest.NewRecorder()
	handler.ServeHTTP(denied, req)
	if denied.Code != 401 {
		t.Fatal(denied.Code)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var status PortfolioStatus
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &status) != nil || rec.Header().Get("Cache-Control") != "no-store" ||
		strings.Contains(rec.Body.String(), "stock-account") || strings.Contains(rec.Body.String(), "BrokerAccountID") {
		t.Fatal(rec.Code, rec.Body)
	}
	return status
}

func TestPortfolioRuntime(t *testing.T) {
	t.Run("entry and exit", func(t *testing.T) { runtimeLifecycle(t, &cycleStore{Memory: storage.NewMemory()}, false) })
	t.Run("expired approval", func(t *testing.T) { runtimeLifecycle(t, &cycleStore{Memory: storage.NewMemory()}, true) })
}

type runtimeFixtureStore interface {
	PortfolioRuntimeStore
	reviewFixtureStore
	storage.Store
}

func TestPostgresContractsPortfolioRuntimeSimulator(t *testing.T) {
	runtimeLifecycle(t, qualificationPostgres(t), false)
}

func TestPostgresContractsPortfolioRuntimeExpired(t *testing.T) {
	runtimeLifecycle(t, qualificationPostgres(t), true)
}

func runtimeLifecycle(t *testing.T, store runtimeFixtureStore, expired bool) {
	t.Helper()
	ctx := t.Context()
	b, at, k, in, schedule := runtimeInputs(t, store)
	o := in.Kalshi[0]
	var grant PortfolioGrant
	var outage error
	start := func() *PortfolioRuntime {
		t.Helper()
		w, err := NewPortfolioRuntime(schedule, nil, func() (PortfolioInbox, error) { return in, outage }, func() (PortfolioGrant, error) { return grant, nil })
		if err != nil {
			t.Fatal(err)
		}
		w.recipes[o.RecipeID] = k.Recipe
		return w
	}
	w := start()
	w.Run(ctx, store, singlePortfolioTick{at})
	status := runtimeStatus(t, store, w, at)
	if status.Protection != "healthy" || status.Entry != "paused" || status.Preview == nil || status.Allocation == nil || status.Allocation.Decisions[0].Status != "allocated" {
		t.Fatalf("review %+v allocation %+v", status, status.Allocation)
	}
	if readReserved(t, store, b, at).ReservationVersion != 0 {
		t.Fatal("preview spent capital")
	}
	now := at.Add(time.Second)
	clock := func() time.Time { return now }
	grant = *status.Preview
	grant.SHA256 = strings.Repeat("a", 64)
	w.review(ctx, store, clock)
	if readReserved(t, store, b, now).ReservationVersion != 0 {
		t.Fatal("wrong approval accepted")
	}
	grant = *status.Preview
	if expired {
		now = k.Terms.ExpiresAt
		w.protect(ctx, store, clock)
		w.review(ctx, store, clock)
		status = runtimeStatus(t, store, w, now)
		if status.Entry != "refused" || status.Allocation.Decisions[0].Reasons[0] != "entry_expired" || readReserved(t, store, b, now).ReservationVersion != 0 {
			t.Fatal(status)
		}
		return
	}
	w.review(ctx, store, clock)
	if w.status.Entry != "dispatched" || readReserved(t, store, b, now).ReservationVersion != 2 {
		t.Fatal(w.status)
	}
	w = start()
	now = now.Add(time.Second)
	w.Run(ctx, store, singlePortfolioTick{now})
	if readReserved(t, store, b, now).ReservationVersion != 2 {
		t.Fatal("restart duplicated an order")
	}
	grant = PortfolioGrant{}
	outage = errors.New("simulated evidence outage")
	now = now.Add(time.Second)
	recordReductionDepth(t, store, k.Decision.Subject, now, "0.95", 4)
	w.protect(ctx, store, clock)
	w.review(ctx, store, clock)
	if w.status.Protection != "healthy" || w.status.Review != "unavailable" {
		t.Fatal(w.status)
	}
	now = now.Add(time.Second)
	recordReductionDepth(t, store, k.Decision.Subject, now, "0.89", 4)
	w.protect(ctx, store, clock)
	// The order cannot fill from the same book that triggered the stop.
	now = now.Add(time.Second)
	recordReductionDepth(t, store, k.Decision.Subject, now, "0.90", 4)
	w.protect(ctx, store, clock)
	bindings, err := store.PositionBindings(ctx)
	if err != nil || len(bindings) != 1 {
		t.Fatal(err, len(bindings))
	}
	h, err := store.ReviewPosition(ctx, bindings[0], 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := h.Records[len(h.Records)-1].Position
	if p.Entered != 1 || p.Exited != 1 || p.Open() != 0 {
		t.Fatal("protective exit during outage", p, w.status)
	}
}

func TestPortfolioRuntimeRejectsUnboundSchedule(t *testing.T) {
	s := &cycleStore{Memory: storage.NewMemory()}
	b, at := reservationFixture(t, s)
	recordLongshotMarket(t, s, at)
	k := routeReview(t, s, b, at, "taker", 1_000_000)
	schedule := PortfolioSchedule{Binding: b, Policy: k.Policy, Interval: time.Second}
	if _, err := NewPortfolioRuntime(schedule, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPortfolioRuntime(schedule, nil, nil, func() (PortfolioGrant, error) { return PortfolioGrant{}, nil }); err == nil {
		t.Fatal("entry without protection or explicit schedule")
	}
	schedule.Policy.ID = "wrong"
	if _, err := NewPortfolioRuntime(schedule, nil, nil, nil); err == nil {
		t.Fatal("policy mismatch")
	}
}

func runtimeInputs(t *testing.T, store runtimeFixtureStore) (PortfolioBinding, time.Time, KalshiEntryReview, PortfolioInbox, PortfolioSchedule) {
	t.Helper()
	b, at := reservationFixture(t, store)
	b.Budget.StockLimitMicros = 0
	if status := runtimeStatus(t, store, nil, at); status.Entry != "disabled" || status.Protection != "disabled" {
		t.Fatal(status)
	}
	recordLongshotMarket(t, store, at)
	k := routeReview(t, store, b, at, "taker", 1_000_000)
	sig, err := ShadowKalshi(k.Recipe.Spec(), k.Decision, k.Terms)
	if err != nil {
		t.Fatal(err)
	}
	o := sig.Opportunity()
	c := k.Cost
	in := PortfolioInbox{
		Kalshi:    []PortfolioKalshiSignal{{RecipeID: o.StrategyVersion, Decision: k.Decision, Terms: k.Terms}},
		Estimates: []PortfolioEstimate{{Observation: c.Observation, SourceID: c.SourceID, EvidenceID: sig.proposal.EvidenceID, QuoteID: c.QuoteID, Basis: c.Basis, NetEdgeBPS: c.NetEdgeBPS, FeeBoundMicros: &c.FeeBoundMicros}},
		Dispatch:  &PortfolioDispatch{OpportunityID: o.ID, Sleeve: b.KalshiSleeveID, Terms: k.Terms, Plan: k.Plan},
	}
	schedule := PortfolioSchedule{Binding: b, Policy: k.Policy, Interval: time.Second, Protect: true, Start: at, End: at.Add(time.Minute)}
	return b, at, k, in, schedule
}
