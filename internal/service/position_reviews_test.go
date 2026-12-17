package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

type reviewBooks interface {
	storage.PositionReviews
	storage.CappedBookStore
	storage.KalshiPaperBookStore
}

func reviewBinding(stock bool) pr.Binding {
	at := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	market := tp.Market{Venue: tp.KalshiSim, Instrument: "TEST", Side: "no"}
	held := pr.Market{Venue: "kalshi", Instrument: "TEST", Side: "no"}
	q := tp.Quantity{Units: 4}
	scale := int64(1)
	if stock {
		market = tp.Market{Venue: tp.AlpacaPaper, Instrument: "SPY", Side: "buy"}
		held = pr.Market{Venue: "stock", Instrument: "SPY", Side: "long"}
		q = tp.Quantity{Units: 1, Nanos: 1}
		scale = 200
	}
	opp := tp.Opportunity{ID: market.Instrument, StrategyID: "alpha", StrategyVersion: "v1", Market: market}
	plan := tp.Plan{ThesisID: "thesis", InvalidateAtMicros: 400000 * scale, ExitBy: at.Add(time.Hour)}
	p := tp.Proposal{Version: tp.Version, Opportunity: opp, EvidenceID: "thesis-1", ProposedAt: at, ExpiresAt: at.Add(time.Minute), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 450000 * scale, MaxPriceMicros: 500000 * scale, Quantity: q, Plan: plan}
	e := tp.Evidence{Observation: tp.Observation{ID: p.EvidenceID, ObservedAt: at, AvailableAt: at}, Opportunity: opp, SupportsEntry: true}
	quote := tp.Quote{Observation: tp.Observation{ID: "quote-1", ObservedAt: at, AvailableAt: at}, Market: market, Tradable: true, BidMicros: 490000 * scale, AskMicros: p.MaxPriceMicros, AskQuantity: 4}
	return pr.Binding{Book: "review", Sleeve: "main", Allocation: "allocation", Decision: tp.Evaluate(at, p, e, quote), Plan: pr.Plan{Version: "v1", Market: held, ThesisID: plan.ThesisID, StopMicros: plan.InvalidateAtMicros, ExitBy: plan.ExitBy, MaxHolding: time.Minute * 2, MaxQuoteAge: time.Minute, MaxSignalAge: time.Minute, TrimQuantity: 1, AllocationBidMicros: 510000 * scale}}
}

func TestPositionReviewBooks(t *testing.T)              { reviewContracts(t, storage.NewMemory()) }
func TestPostgresContractsPositionReviews(t *testing.T) { reviewContracts(t, qualificationPostgres(t)) }

func reviewContracts(t *testing.T, store reviewBooks) {
	ctx := context.Background()
	b := reviewBinding(true)
	start := b.Decision.At
	at := func(second int) time.Time { return start.Add(time.Duration(second) * time.Second) }
	state, err := store.CreateCappedBook(ctx, account.DefaultCappedConfig(b.Book, "paper", account.Cash, start))
	if err != nil {
		t.Fatal(err)
	}
	apply := func(c account.BookCommand) {
		t.Helper()
		c.Marks = map[string]string{"SPY": "100"}
		state, err = store.ApplyCappedBook(ctx, b.Book, state.Version, c)
		if err != nil {
			t.Fatal(c.ID, err)
		}
	}
	reserve := func(o account.BookOrder) {
		t.Helper()
		apply(account.BookCommand{ID: "reserve-" + o.ID, Kind: "reserve", Order: &o, At: o.At})
		apply(account.BookCommand{ID: "bind-" + o.ID, Kind: "bind", OrderID: o.ID, VenueOrderID: "venue-" + o.ID, At: o.At})
	}
	fill := func(o account.BookOrder, id, qty string, when time.Time) {
		t.Helper()
		apply(account.BookCommand{ID: id, Kind: "fill", At: when, Fill: &account.BookFill{ID: id, OrderID: o.ID, VenueOrderID: "venue-" + o.ID, Symbol: o.Symbol, Side: o.Side, Quantity: qty, Price: o.Limit, Fee: "0", SourceSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(id))), At: when}})
	}
	review := func(v int, tick pr.Tick) pr.Record {
		t.Helper()
		h, err := ReviewPaperPosition(ctx, store, b, v, tick, nil)
		if err != nil {
			t.Fatalf("step %d: %v", v, err)
		}
		return h.Records[v]
	}
	bid := func(s int, id string, price int64) pr.Tick {
		return pr.Tick{At: at(s), Bid: pr.Quote{Evidence: pr.Evidence{ID: id, ObservedAt: at(s), AvailableAt: at(s)}, Market: b.Plan.Market, BidMicros: price}}
	}
	review(0, pr.Tick{At: start})
	buy := account.BookOrder{ID: b.EntryID(), Symbol: "SPY", At: at(1), Side: "buy", Limit: "100", Quantity: "1.000000001", Fee: "0", AllocationID: b.Allocation, SleeveID: b.Sleeve, StrategyID: "alpha"}
	reserve(buy)
	fill(buy, "first", "0.125", at(2))
	first := review(1, pr.Tick{At: at(2)})
	if first.Position.Entered != 125000000 || first.NextReview != at(122) {
		t.Fatal(first)
	}
	fill(buy, "second", "0.875000001", at(4))
	tick := bid(5, "rise", 105000000)
	tick.Signal = pr.Signal{Evidence: pr.Evidence{ID: "intact", ObservedAt: tick.At, AvailableAt: tick.At}, ThesisID: "thesis", PlanVersion: b.Plan.Version, State: "intact"}
	r := review(2, tick)
	if r.NextReview != first.NextReview || r.Position.Entered != 1000000001 || r.Result.Action != pr.RequestAllocation || r.Request.ID != "" {
		t.Fatal(r)
	}
	changed := b
	changed.Plan.ExitBy = at(4000)
	if _, err := ReviewPaperPosition(ctx, store, changed, 3, pr.Tick{At: at(122)}, nil); err == nil {
		t.Fatal("changed plan")
	}
	for _, bad := range []pr.Tick{tick, bid(4, "late", 81000000), {At: at(121)}} {
		if _, err := ReviewPaperPosition(ctx, store, b, 3, bad, nil); err == nil {
			t.Fatal("bad event", bad)
		}
	}
	apply(account.BookCommand{ID: "halt", Kind: "halt", At: at(6)})
	changedRecords, err := ReconcilePaperPositions(ctx, store, at(122))
	if err != nil {
		t.Fatal(err)
	}
	r = changedRecords[b.ID()]
	if idle, err := ReconcilePaperPositions(ctx, store, at(122)); err != nil || len(idle) != 0 {
		t.Fatal(idle, err)
	}
	if r.Position.Triggered != pr.Deadline || r.Request.ID != "" {
		t.Fatal(r)
	}
	// Race the same fresh price and lose the winning response.
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { _, e := ReviewPaperPosition(ctx, store, b, 4, bid(123, "fresh", 99000000), nil); results <- e })
	}
	wg.Wait()
	a, c := <-results, <-results
	if (a == nil) == (c == nil) || !errors.Is(errors.Join(a, c), pr.ErrHistory) {
		t.Fatal(a, c)
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil || !reflect.DeepEqual(bindings, []pr.Binding{b}) {
		t.Fatal(bindings, err)
	}
	h, err := store.ReviewPosition(ctx, b, 0, nil)
	if err != nil || len(h.Records) != 5 {
		t.Fatal(h, err)
	}
	r = h.Records[4]
	if r.Request.Quantity != 1000000001 || r.Position.PendingExit != r.Request.Quantity {
		t.Fatal(r)
	}
	if again := review(5, bid(124, "recovered", 110000000)); again.Request.ID != "" || again.Position.Triggered != pr.Deadline {
		t.Fatal(again)
	}
	sell := stockReduction(b, r.Request)
	reserve(sell)
	fill(sell, "sold", "0.5", at(125))
	r = review(6, pr.Tick{At: at(125)})
	if r.Position.PendingExit != 500000001 || r.Request.ID != "" || r.Position.Exited != 500000000 {
		t.Fatal(r)
	}
	apply(account.BookCommand{ID: "expired", Kind: "release", At: at(126), OrderID: sell.ID, VenueOrderID: "venue-" + sell.ID})
	r = review(7, pr.Tick{At: at(126)})
	if r.Request.ID == sell.ID || r.Request.Quantity != 500000001 {
		t.Fatal(r)
	}
	sell = stockReduction(b, r.Request)
	reserve(sell)
	fill(sell, "closed", sell.Quantity, at(127))
	r = review(8, pr.Tick{At: at(127)})
	if r.Position.Entered != r.Position.Exited || r.Position.PendingExit != 0 || !r.NextReview.IsZero() {
		t.Fatal(r)
	}
	if _, err := ReviewPaperPosition(ctx, store, b, 9, bid(128, "reopen", 110000000), nil); err == nil {
		t.Fatal("reopened")
	}
	b = reviewBinding(false)
	log, err := store.CreateKalshiBook(ctx, storage.KalshiBook{ID: b.Book, InitialMicros: 10000000})
	if err != nil {
		t.Fatal(err)
	}
	version := int64(0)
	appendCommands := func(cmds ...storage.KalshiBookCommand) {
		t.Helper()
		version, err = store.AppendKalshiBookCommands(ctx, log.ID, version, cmds)
		if err != nil {
			t.Fatal(err)
		}
	}
	appendCommands(storage.KalshiBookCommand{Kind: storage.KalshiBookOpen, Sleeve: b.Sleeve, At: start, Payload: []byte(`{"label":"rehearsal","capital_micros":10000000}`)})
	review(0, pr.Tick{At: start})
	trade := func(id, action, limit string, price, contracts, filled int64, when time.Time) {
		t.Helper()
		done := when.Add(time.Second)
		o := kalshi.SimOrder{ID: id, MarketTicker: "TEST", Side: "no", Action: action, At: when, Limit: limit, Contracts: contracts}
		sha := strings.Repeat("b", 64)
		f := kalshi.SimFill{OrderID: id, MarketTicker: "TEST", Side: "no", Action: action, At: done, PriceMicros: price, Contracts: filled, FeeMicros: 300, SourceSHA256: sha, FeeSourceSHA256: sha + "/" + sha}
		raw, e := json.Marshal(map[string]any{"order": o, "at": done, "fills": 1})
		if e != nil {
			t.Fatal(e)
		}
		data, e := json.Marshal(map[string]any{"fill": f})
		if e != nil {
			t.Fatal(e)
		}
		appendCommands(storage.KalshiBookCommand{Kind: "order", Sleeve: b.Sleeve, At: done, Evidence: []string{sha, sha, sha, sha}, Payload: raw}, storage.KalshiBookCommand{Kind: "fill", Sleeve: b.Sleeve, At: done, Evidence: []string{sha, sha, sha}, Payload: data})
	}
	trade(b.EntryID(), "buy", "0.5", 500000, 4, 3, at(1))
	r = review(1, bid(3, "stop", 400000))
	if r.Request.Quantity != 3 || r.Result.Protection != pr.Stop {
		t.Fatal(r)
	}
	trade(r.Request.ID, "sell", "0.4", 400000, 3, 2, at(3))
	r = review(2, pr.Tick{At: at(4)})
	if r.Position.Exited != 2 || r.Request.Quantity != 1 || r.Position.PendingExit != 1 {
		t.Fatal(r)
	}
	trade(r.Request.ID, "sell", "0.4", 400000, 1, 1, at(4))
	r = review(3, pr.Tick{At: at(6)})
	if r.Position.Exited != 3 || r.Position.PendingExit != 0 {
		t.Fatal(r)
	}
}

func TestReviewRejectsChangedTermsAndUnrelatedEffects(t *testing.T) {
	b := reviewBinding(false)
	at := b.Decision.At
	bind := pr.Tick{At: at}
	for name, change := range map[string]func(*pr.Binding){
		"fabricated approval": func(b *pr.Binding) { b.Decision.Evidence.SupportsEntry = false },
		"expired":             func(b *pr.Binding) { b.Decision.At = b.Decision.Proposal.ExpiresAt },
		"fractional contract": func(b *pr.Binding) { b.Decision.Proposal.Quantity.Nanos = 1 },
		"changed thesis":      func(b *pr.Binding) { b.Plan.ThesisID = "other" },
		"changed stop":        func(b *pr.Binding) { b.Plan.StopMicros-- },
		"delayed deadline":    func(b *pr.Binding) { b.Plan.ExitBy = b.Plan.ExitBy.Add(time.Nanosecond) },
		"wrong side":          func(b *pr.Binding) { b.Plan.Market.Side = "yes" },
		"missing allocation":  func(b *pr.Binding) { b.Allocation = "" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := b
			change(&bad)
			if _, err := (pr.History{Binding: bad}).Advance(pr.Tick{At: bad.Decision.At}, nil); err == nil {
				t.Fatal("accepted invalid binding")
			}
		})
	}
	h := pr.History{Binding: b}
	start, err := h.Advance(bind, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Records = []pr.Record{start}
	fillAt := at.Add(time.Second)
	f := pr.Effect{ID: "fill", OrderID: b.EntryID(), Source: "owner", At: fillAt, AvailableAt: fillAt, Quantity: 2}
	now := at.Add(2 * time.Second)
	tick := pr.Tick{At: now}
	for name, change := range map[string]func(*pr.Effect){
		"unbound":          func(f *pr.Effect) { f.OrderID = "other" },
		"duplicate":        func(f *pr.Effect) { f.ID = "fill" },
		"too many":         func(f *pr.Effect) { f.Quantity = 3 },
		"backdated":        func(f *pr.Effect) { f.At = at },
		"future source":    func(f *pr.Effect) { f.AvailableAt = now.Add(time.Nanosecond) },
		"missing evidence": func(f *pr.Effect) { f.Source = "" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := f
			bad.ID = "another"
			change(&bad)
			if _, err := h.Advance(tick, []pr.Effect{f, bad}); err == nil {
				t.Fatal("accepted invalid fill")
			}
		})
	}
	f.At = b.Decision.Proposal.ExpiresAt
	f.AvailableAt = f.At
	if _, err := h.Advance(pr.Tick{At: f.At}, []pr.Effect{f}); err == nil {
		t.Fatal("admitted fill at expiry")
	}
}

func TestReviewThesisAndPendingProtection(t *testing.T) {
	b := reviewBinding(false)
	b.Plan.MaxHolding = 0
	h := pr.History{Binding: b}
	now := b.Decision.At
	var effects []pr.Effect
	advance := func(tick pr.Tick, blocked bool) pr.Record {
		t.Helper()
		r, err := h.Advance(tick, effects)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			r = r.DeferReduction()
		}
		h.Records = append(h.Records, r)
		return r
	}
	advance(pr.Tick{At: now}, false)
	now = now.Add(time.Second)
	effects = []pr.Effect{{ID: "fill", OrderID: b.EntryID(), Source: "book", At: now, AvailableAt: now, Quantity: 3}}
	r := advance(pr.Tick{At: now}, false)
	if r.NextReview != b.Plan.ExitBy {
		t.Fatal(r)
	}
	now = now.Add(time.Second)
	tick := pr.Tick{At: now, Bid: pr.Quote{Market: b.Plan.Market, Evidence: pr.Evidence{ID: "bid", ObservedAt: now, AvailableAt: now}, BidMicros: 490000}, Signal: pr.Signal{Evidence: pr.Evidence{ID: "weaken", ObservedAt: now, AvailableAt: now}, State: "weakened", ThesisID: b.Plan.ThesisID, PlanVersion: b.Plan.Version}}
	for name, change := range map[string]func(*pr.Tick){
		"wrong bid":        func(t *pr.Tick) { t.Bid.Market.Side = "yes" },
		"future signal":    func(t *pr.Tick) { t.Signal.AvailableAt = now.Add(time.Nanosecond) },
		"stale bid":        func(t *pr.Tick) { t.At = now.Add(b.Plan.MaxQuoteAge + 1); t.Signal = pr.Signal{} },
		"unrelated thesis": func(t *pr.Tick) { t.Signal.ThesisID = "other" },
		"pre-fill":         func(t *pr.Tick) { t.Bid.ObservedAt = effects[0].At },
		"reused evidence":  func(t *pr.Tick) { t.Bid.ID = t.Signal.ID },
	} {
		t.Run(name, func(t *testing.T) {
			bad := tick
			change(&bad)
			if _, err := h.Advance(bad, effects); err == nil {
				t.Fatal("accepted invalid observation")
			}
		})
	}
	trim := advance(tick, false)
	if trim.Result.Action != pr.Reduce || trim.Request.Quantity != 1 {
		t.Fatal(trim)
	}
	now = now.Add(time.Second)
	signal := tick.Signal
	signal.State = "invalidated"
	signal.Evidence = pr.Evidence{ID: "invalid", ObservedAt: now, AvailableAt: now}
	r = advance(pr.Tick{At: now, Signal: signal}, true)
	if r.Request.ID != "" || r.Position.PendingExit != 1 || r.Position.Triggered != pr.Invalidation {
		t.Fatal(r)
	}
	now = now.Add(time.Second)
	tick.Bid.Evidence = pr.Evidence{ID: "recovered", ObservedAt: now, AvailableAt: now}
	r = advance(pr.Tick{At: now, Bid: tick.Bid}, false)
	if r.Request.Quantity != 2 || r.Position.PendingExit != 3 {
		t.Fatal(r)
	}
	now = now.Add(time.Second)
	effects = append(effects, pr.Effect{ID: "extra", OrderID: trim.Request.ID, At: now, AvailableAt: now, Quantity: 2, Source: "book"})
	if _, err := h.Advance(pr.Tick{At: now}, effects); err == nil {
		t.Fatal("accepted fill beyond trim")
	}
	effects[1].Quantity = 1
	effects[0].Source = "replaced"
	if _, err := h.Advance(pr.Tick{At: now}, effects); err == nil {
		t.Fatal("accepted changed history")
	}
}

func TestPositionReviewRefusesReusedStockSource(t *testing.T) {
	b := reviewBinding(true)
	at := b.Decision.At
	o := account.BookOrder{ID: b.EntryID(), Symbol: "SPY", At: at, Side: "buy", Limit: "100", Quantity: "1.000000001", Fee: "0", AllocationID: b.Allocation, SleeveID: b.Sleeve, StrategyID: "alpha"}
	s := account.CappedState{Config: account.DefaultCappedConfig(b.Book, "paper", account.Cash, at)}
	s.Events = append(s.Events, account.BookCommand{Kind: "reserve", Order: &o, At: at})
	for _, id := range []string{"f1", "f2"} {
		s.Events = append(s.Events, account.BookCommand{Kind: "fill", At: at, Fill: &account.BookFill{ID: id, OrderID: o.ID, At: at, Quantity: "0.1", Price: "100", SourceSHA256: strings.Repeat("f", 64)}})
	}
	h := pr.History{Binding: b, Records: []pr.Record{{Tick: pr.Tick{At: at}}}}
	if _, err := stockEffects(h, s, at); err == nil {
		t.Fatal("reused stock source")
	}
}
