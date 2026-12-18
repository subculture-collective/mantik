package service

import (
	"context"
	"encoding/json"
	"errors"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

// This clock pauses a real service worker after its actual cycle. Test entry
// requests cannot assert coverage or manufacture a successful worker receipt.
type incubationSafetyFixture struct {
	mu      sync.Mutex
	at      time.Time
	next    chan time.Time
	waiting chan struct{}
	step    time.Duration
	fail    bool
	stop    func()
}

// selectiveIncubationSafetySource makes every requested symbol observable so
// tests can prove the safety worker asks for retained exposure, not the whole
// configured universe.
type selectiveIncubationSafetySource struct {
	at      time.Time
	step    time.Duration
	blocked map[string]error
	calls   [][]string
}

func (s *selectiveIncubationSafetySource) Now() time.Time { return s.at }
func (s *selectiveIncubationSafetySource) Wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.at = s.at.Add(d)
	return nil
}
func (s *selectiveIncubationSafetySource) Quotes(_ context.Context, symbols []string, _ time.Time) (map[string]account.IncubationQuote, error) {
	s.calls = append(s.calls, slices.Clone(symbols))
	if len(symbols) != 1 {
		return nil, errors.New("safety source must receive one isolated symbol")
	}
	s.at = s.at.Add(s.step)
	symbol := symbols[0]
	if err := s.blocked[symbol]; err != nil {
		return nil, err
	}
	return map[string]account.IncubationQuote{symbol: {
		Symbol:        symbol,
		Bid:           "99.99",
		Ask:           "100.01",
		BidQuantity:   "100",
		AskQuantity:   "100",
		SourceSHA256:  incubationDigest("selective-safety-" + symbol),
		EvidenceClass: "prospective_market_unqualified",
		OccurredAt:    s.at,
		ReceivedAt:    s.at,
	}}, nil
}

func (f *incubationSafetyFixture) Now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.at }
func (f *incubationSafetyFixture) Wait(ctx context.Context, _ time.Duration) error {
	select {
	case f.waiting <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case at := <-f.next:
		f.mu.Lock()
		f.at = at
		f.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (f *incubationSafetyFixture) Quotes(_ context.Context, symbols []string, at time.Time) (map[string]account.IncubationQuote, error) {
	f.mu.Lock()
	step, fail := f.step, f.fail
	f.at = f.at.Add(step)
	at = f.at
	f.mu.Unlock()
	if fail {
		return nil, errors.New("independent quote source unavailable")
	}
	out := map[string]account.IncubationQuote{}
	for _, symbol := range symbols {
		out[symbol] = account.IncubationQuote{Symbol: symbol, Bid: "99.99", Ask: "100.01", BidQuantity: "100", AskQuantity: "100", SourceSHA256: incubationDigest("safety-quotes" + at.Format(time.RFC3339Nano)), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}
	}
	return out, nil
}
func startIncubationTestSafety(t *testing.T, r IncubationRunner, at time.Time) *IncubationSafetyWorker {
	t.Helper()
	return startIncubationTestSafetyWithPolicy(t, r, at, IncubationSafetyPolicy{Symbols: []string{"SPY"}, MaximumHolding: 60 * 24 * time.Hour, Fees: map[string]string{"SPY": "1"}})
}
func startIncubationTestSafetyWithPolicy(t *testing.T, r IncubationRunner, at time.Time, policy IncubationSafetyPolicy) *IncubationSafetyWorker {
	t.Helper()
	clock := &incubationSafetyFixture{at: at, next: make(chan time.Time), waiting: make(chan struct{})}
	worker, err := NewIncubationSafetyWorker(r, clock, policy, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = worker.Run(ctx, clock) }()
	clock.stop = sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(clock.stop)
	<-clock.waiting
	state, err := r.Store.CappedBook(context.Background(), r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if c := incubationFixtureCoverage(worker, r.Store, state, at); !c.Ready {
		t.Fatal(c)
	}
	return worker
}
func advanceIncubationTestSafety(t *testing.T, w *IncubationSafetyWorker, at time.Time) {
	t.Helper()
	clock := w.source.(*incubationSafetyFixture)
	clock.next <- at
	<-clock.waiting
	state, err := w.runner.Store.CappedBook(context.Background(), w.runner.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if c := incubationFixtureCoverage(w, w.runner.Store, state, at); !c.Ready {
		t.Fatal(c)
	}
}

// Fixture setup can replay a full qualification journal under race instrumentation.
// Use the repository's race allowance here, without changing production deadlines.
func incubationFixtureCoverage(w *IncubationSafetyWorker, store IncubationStore, state account.CappedState, at time.Time) workhealth.Check {
	ctx, cancel := context.WithTimeout(context.Background(), raceDeadlineScale*2*time.Second)
	defer cancel()
	marks := map[string]string{}
	for _, symbol := range w.policy.Symbols {
		marks[symbol] = "100"
	}
	return w.coverageWithClock(ctx, store, state, func() time.Time { return at }, marks)
}
func stopIncubationTestSafety(w *IncubationSafetyWorker) {
	w.source.(*incubationSafetyFixture).stop()
}

func TestIncubationSafetyCoverageAssociationAndLifecycle(t *testing.T) {
	for _, name := range []string{"different-store", "different-book", "different-account", "uncovered-symbol", "expired", "future", "source-failure", "not-started", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			r, req, _, b := incubationFixture(t, false)
			ctx := context.Background()
			state, err := r.Store.CappedBook(ctx, r.BookID)
			if err != nil {
				t.Fatal(err)
			}
			at := req.ExecuteAt
			marks := incubationMarks(req.Quotes)
			worker := r.Safety
			switch name {
			case "different-store":
				// Same exact config and journal in a different storage instance
				// must not borrow the original worker's live responsibility.
				other := storage.NewMemory()
				if _, err := other.CreateCappedBook(ctx, state.Config); err != nil {
					t.Fatal(err)
				}
				r.Store = other
			case "different-book":
				state.Config.ID = "other-book"
			case "different-account":
				state.Config.BrokerAccountID = "other-account"
			case "uncovered-symbol":
				marks["QQQ"] = "100"
			case "expired":
				at = at.Add(4 * time.Minute)
			case "future":
				at = state.Config.OpenedAt
			case "source-failure":
				clock := worker.source.(*incubationSafetyFixture)
				clock.mu.Lock()
				clock.fail = true
				clock.mu.Unlock()
				clock.next <- at
				<-clock.waiting
			case "not-started":
				worker, err = NewIncubationSafetyWorker(r, worker.source, worker.policy, time.Second)
				if err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				// The owner's context, not a caller-authored stopped report, withdraws
				// live responsibility even before the worker finishes its shutdown.
				worker.mu.Lock()
				cancelled, cancel := context.WithCancel(worker.ctx)
				cancel()
				worker.ctx = cancelled
				worker.mu.Unlock()
			}
			if check := worker.coverage(r.Store, state, at, marks); check.Ready {
				t.Fatal(name, check)
			}
			if b.posts != 0 {
				t.Fatal("coverage inspection submitted work")
			}
		})
	}
}

func TestIncubationSafetyWorkerActuallyDeliversAndReconcilesExit(t *testing.T) {
	for _, name := range []string{"owner-kill", "holding-deadline", "partial-restart"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r, req, strat, b := incubationFixture(t, false)
			if name != "owner-kill" {
				r.Safety.source.(*incubationSafetyFixture).stop()
				r.Safety = startIncubationTestSafetyWithPolicy(t, r, req.DecidedAt, IncubationSafetyPolicy{Symbols: []string{"SPY"}, MaximumHolding: 3 * time.Second, Fees: map[string]string{"SPY": "1"}})
			}
			out, err := r.Run(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			entry := out.Distribution.Orders[0]
			filled := req.ExecuteAt.Add(time.Second)
			b.fill(t, entry.ID, "safety-entry-fill", entry.Quantity, "100", "0", filled, true)
			if _, err = r.Sync(ctx, filled.Add(time.Second), req.Quotes); err != nil {
				t.Fatal(err)
			}
			c := cappedbook.Client{Store: r.Store, Broker: b, BookID: r.BookID}
			at := filled.Add(3 * time.Second)
			if name == "owner-kill" {
				if _, err = c.Control(ctx, "safety-owner-kill", at, risk.Control{Action: "kill"}); err != nil {
					t.Fatal(err)
				}
			}
			clock := r.Safety.source.(*incubationSafetyFixture)
			clock.mu.Lock()
			clock.step = time.Millisecond
			clock.mu.Unlock()
			b.ambiguous = name == "partial-restart"
			// A worker cycle, without another entry/model request, must route the exit.
			clock.next <- at.Add(time.Second)
			<-clock.waiting
			if b.posts != 2 || strat.calls != 1 {
				t.Fatal("worker did not deliver independent protective exit", b.posts, strat.calls)
			}
			state, err := r.Store.CappedBook(ctx, r.BookID)
			if err != nil {
				t.Fatal(err)
			}
			var exit *account.BookOrder
			for _, event := range state.Events {
				if event.Order != nil && event.Order.ReduceOnly {
					exit = event.Order
				}
			}
			if exit == nil || exit.Side != "sell" {
				t.Fatal("missing protective reservation")
			}
			if check := r.Safety.coverage(r.Store, state, clock.Now(), incubationMarks(req.Quotes)); check.Ready {
				t.Fatal("queued exit reported fulfilled", check)
			}
			if name == "partial-restart" {
				clock.stop()
				replayPartialExit(t, r, b, exit, clock.Now())
				return
			}
			b.fill(t, exit.ID, "safety-exit-fill", exit.Quantity, "99.99", "0", clock.Now().Add(time.Second), true)
			clock.next <- clock.Now().Add(2 * time.Second)
			<-clock.waiting
			state, err = r.Store.CappedBook(ctx, r.BookID)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := account.SnapshotCapped(state, incubationMarks(req.Quotes), clock.Now())
			if err != nil {
				t.Fatal(err)
			}
			if snap.Positions["SPY"] != "0.000000000" || snap.Risk.Kill != (name == "owner-kill") || b.posts != 2 || strat.calls != 1 {
				t.Fatal("exit not reconciled or owner controls lost", snap, b.posts, strat.calls)
			}
			// A fixed-time inspection cannot consume a later synthetic quote.
			clock.mu.Lock()
			clock.step = 0
			clock.mu.Unlock()
			if check := r.Safety.coverage(r.Store, state, clock.Now(), incubationMarks(req.Quotes)); !check.Ready {
				t.Fatal(check)
			}
			for _, event := range state.Events {
				if event.Incubation != nil && event.Incubation.Health != nil && event.Incubation.Health.QualificationCredit {
					t.Fatal("safety work awarded qualification")
				}
			}
		})
	}
}

// A symbol can remain configured after every position in it has closed. Its
// bad collector data must not prevent monitoring the retained SPY position.
func TestIncubationSafetyIgnoresUnheldInvalidConfiguredSymbol(t *testing.T) {
	ctx := context.Background()
	r, req, _, b := incubationFixture(t, false)
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	entry := out.Distribution.Orders[0]
	filled := req.ExecuteAt.Add(time.Second)
	b.fill(t, entry.ID, "safety-isolation-entry", entry.Quantity, "100", "0", filled, true)
	if _, err := r.Sync(ctx, filled.Add(time.Second), req.Quotes); err != nil {
		t.Fatal(err)
	}
	r.Safety.source.(*incubationSafetyFixture).stop()
	at := filled.Add(2 * time.Second)
	source := &selectiveIncubationSafetySource{at: at, blocked: map[string]error{"BWET": errors.New("crossed quote")}}
	worker, err := NewIncubationSafetyWorker(r, source, IncubationSafetyPolicy{
		Symbols:        []string{"SPY", "BWET"},
		MaximumHolding: time.Hour,
		Fees:           map[string]string{"SPY": "1", "BWET": "1"},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.Safety = worker
	_, scope, err := worker.cycleScope(ctx, fixedHealthClock{at})
	if err != nil {
		t.Fatal(err)
	}
	if len(source.calls) != 1 || len(source.calls[0]) != 1 || source.calls[0][0] != "SPY" {
		t.Fatalf("safety quote requests = %#v, want only held SPY", source.calls)
	}
	if len(scope.covered) != 1 || scope.covered[0] != "SPY" || len(scope.uncovered) != 0 {
		t.Fatalf("safety scope = %#v, want SPY covered only", scope)
	}
}

// An unavailable quote for one actually held sleeve must remain an explicit
// protective obligation without preventing a fresh, independently held sleeve
// from receiving its own reduce-only paper exit.
func TestIncubationSafetyProtectsCoveredHoldingWhenOtherHeldSymbolIsUnavailable(t *testing.T) {
	ctx := context.Background()
	r, req, broker := twoSleeveSafetyFixtureWithSymbol(t, false, "QQQ")
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, req.DecidedAt, IncubationSafetyPolicy{
		Symbols:        []string{"SPY", "QQQ"},
		MaximumHolding: 3 * time.Second,
		Fees:           map[string]string{"SPY": "1", "QQQ": "1"},
	})
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	orders := sleeveOrderIDs(t, r)
	trend, stale := orders["trend"], orders["stale"]
	if trend.Symbol != "SPY" || stale.Symbol != "QQQ" || len(out.Distribution.Orders) != 2 {
		t.Fatalf("entry orders = %#v", orders)
	}
	trendFill := req.ExecuteAt.Add(time.Second)
	staleFill := trendFill.Add(3 * time.Second)
	broker.fill(t, trend.ID, "mixed-trend-fill", trend.Quantity, "100", "0", trendFill, true)
	broker.fill(t, stale.ID, "mixed-stale-fill", stale.Quantity, "100", "0", staleFill, true)
	if _, err := r.Sync(ctx, staleFill.Add(time.Second), req.Quotes); err != nil {
		t.Fatal(err)
	}
	r.Safety.source.(*incubationSafetyFixture).stop()
	source := &selectiveIncubationSafetySource{
		at:      trendFill.Add(4 * time.Second),
		step:    time.Millisecond,
		blocked: map[string]error{"QQQ": errors.New("quote crossed")},
	}
	worker, err := NewIncubationSafetyWorker(r, source, IncubationSafetyPolicy{
		Symbols:        []string{"SPY", "QQQ"},
		MaximumHolding: 3 * time.Second,
		Fees:           map[string]string{"SPY": "1", "QQQ": "1"},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.Safety = worker
	posts := broker.posts
	_, scope, err := worker.cycleScope(ctx, source)
	if err == nil || !slices.Contains(scope.covered, "SPY") || !slices.Contains(scope.uncovered, "QQQ") {
		t.Fatalf("cycle err=%v scope=%#v, want SPY covered and QQQ uncovered", err, scope)
	}
	refs, _ := failureRefs(err)
	if !slices.Contains(refs, "symbol:QQQ") {
		t.Fatalf("failure refs = %v, want symbol:QQQ", refs)
	}
	if broker.posts != posts+1 {
		t.Fatalf("paper posts = %d, want exactly one covered protective sale after %d; cycle error: %v", broker.posts, posts, err)
	}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	exits := map[string]int{}
	for _, event := range state.Events {
		if event.Order != nil && event.Order.ReduceOnly {
			exits[event.Order.Symbol]++
		}
	}
	if exits["SPY"] != 1 || exits["QQQ"] != 0 {
		t.Fatalf("protective exits = %v, want one SPY and no QQQ", exits)
	}
	if _, _, err := worker.cycleScope(ctx, source); err == nil || broker.posts != posts+1 {
		t.Fatalf("repeat safety cycle duplicated delivery: posts=%d err=%v", broker.posts, err)
	}
}

func TestIncubationSafetyWorkerRejectsInvalidPolicy(t *testing.T) {
	for _, fee := range []string{"", "-1", "1/2", "nan", strings.Repeat("1", 20)} {
		t.Run(fee, func(t *testing.T) {
			r, _, _, _ := incubationFixture(t, false)
			if _, err := NewIncubationSafetyWorker(r, r.Safety.source, IncubationSafetyPolicy{Symbols: []string{"SPY"}, MaximumHolding: time.Hour, Fees: map[string]string{"SPY": fee}}, time.Second); err == nil {
				t.Fatal("invalid safety fee accepted", fee)
			}
		})
	}
}

// twoSleeveSafetyFixture adds a second sleeve ("stale") bound to a forward
// declaration whose outcome window has already ended by entry time. The
// trend sleeve carries the live exposure.
func twoSleeveSafetyFixture(t *testing.T, staleFlat bool) (IncubationRunner, IncubationRequest, *incubationTestBroker) {
	return twoSleeveSafetyFixtureWithSymbol(t, staleFlat, "SPY")
}

func twoSleeveSafetyFixtureWithSymbol(t *testing.T, staleFlat bool, staleSymbol string) (IncubationRunner, IncubationRequest, *incubationTestBroker) {
	t.Helper()
	ctx := context.Background()
	r, req, _, b := incubationFixture(t, false)
	stale := &incubationTestStrategy{name: "incubation-fixture-stale"}
	if staleSymbol != "SPY" {
		stale.decide = func(strategy.View) (strategy.Decision, error) {
			return strategy.Decision{Targets: []strategy.Target{{Asset: staleSymbol, Weight: "1"}}, State: []byte("next")}, nil
		}
	}
	if staleFlat {
		stale.decide = func(strategy.View) (strategy.Decision, error) {
			return strategy.Decision{State: []byte("flat")}, nil
		}
	}
	// The stale strategy needs its own passed gate (one strategy version may
	// own only one incubation sleeve).
	{
		m := r.Store.(*storage.Memory)
		rawStale, _ := json.Marshal(stale.Spec())
		costRaw, _ := json.Marshal(engine.DefaultCost)
		gd := strategygate.Declaration{Assets: []string{staleSymbol}, ID: "stale-gate", Family: "incubation-fixture", Account: "cash", Spec: rawStale, BaseCost: costRaw, Balance: "2000", Minimum: "1", Policy: "backtest-gate-v1", Benchmark: "cash", DataSHA256: strings.Repeat("a", 64)}
		sidStale, e2 := stale.Spec().ID()
		if e2 != nil {
			t.Fatal(e2)
		}
		gd.StrategyID = sidStale
		g, e2 := m.DeclareStrategyGate(ctx, gd)
		if e2 != nil {
			t.Fatal(e2)
		}
		hash, _ := strategygate.Hash(gd)
		if _, e2 = m.RecordStrategyGate(ctx, strategygate.Decision{ID: gd.ID, StrategyID: sidStale, DeclarationSHA256: hash, FamilySHA256: strings.Repeat("b", 64), Policy: gd.Policy, EvidenceClass: "historical_market_unqualified", Status: "passed", Stage: "incubation", Minimum: "1", At: g.DeclaredAt, Checks: []strategygate.Check{{Code: "fixture", Passed: true, Reason: "isolated_runner_contract_fixture"}}}); e2 != nil {
			t.Fatal(e2)
		}
	}
	bench := strategy.Spec{Name: "cash", Version: "1", Data: []string{strategy.KindDailyBars}}
	bid, e := bench.ID()
	if e != nil {
		t.Fatal(e)
	}
	sid, e := stale.Spec().ID()
	if e != nil {
		t.Fatal(e)
	}
	d := forward.Declaration{
		ID: "stale-decl", Family: "incubation-fixture", GateID: "stale-gate",
		BookID: r.BookID, SleeveID: "stale", StrategyID: sid, Spec: stale.Spec(),
		Benchmark:               forward.Benchmark{StrategyID: bid, Spec: bench},
		WindowStart:             req.DecidedAt,
		WindowEnd:               req.DecidedAt.Add(time.Hour),
		OutcomeDeadline:         req.DecidedAt.Add(2 * time.Hour),
		MaxHoldingSeconds:       3600,
		EligibilityTTLSeconds:   3600,
		MinSessions:             5,
		MinIndependentDecisions: 5,
		MinimumNetExcess:        "0",
		MaximumDrawdown:         "0.15",
		MaxSearchTrials:         4,
	}
	if _, e = r.Store.(forward.Store).DeclareForward(ctx, d, func() time.Time { return req.DecidedAt.Add(-time.Second) }); e != nil {
		t.Fatal(e)
	}
	req.Strategies = append(req.Strategies, IncubatingStrategy{
		SleeveID: "stale", GateID: "stale-gate", Risk: "0.02",
		Strategy: stale, Source: incubationTestSource{}, Assets: []string{staleSymbol},
		ForwardDeclarationID: d.ID,
	})
	if staleSymbol != "SPY" {
		quote := req.Quotes["SPY"]
		quote.Symbol = staleSymbol
		quote.SourceSHA256 = incubationDigest("fixture-quote-" + staleSymbol)
		quote.BidQuantity, quote.AskQuantity = "1000", "1000"
		req.Quotes[staleSymbol] = quote
		req.Limits[staleSymbol] = "101"
		req.Fees[staleSymbol] = "1"
	}
	return r, req, b
}

func sleeveOrderIDs(t *testing.T, r IncubationRunner) map[string]account.BookOrder {
	t.Helper()
	state, err := r.Store.CappedBook(context.Background(), r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	orders := map[string]account.BookOrder{}
	for _, e := range state.Events {
		if e.Order != nil && !e.Order.ReduceOnly {
			orders[e.Order.SleeveID] = *e.Order
		}
	}
	return orders
}

// #165 AC1: an expired bound sleeve that was never exposed must not flatten
// the exposed sleeve sharing the book.
func TestIncubationSafetySkipsUnexposedExpiredSleeve(t *testing.T) {
	ctx := context.Background()
	r, req, b := twoSleeveSafetyFixture(t, true)
	r.Safety = startIncubationTestSafety(t, r, req.ExecuteAt)
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatalf("run: %v admission=%+v", err, out.Admission)
	}
	if len(out.Distribution.Orders) != 1 {
		t.Fatalf("expected only the trend entry order, got %d", len(out.Distribution.Orders))
	}
	entry := out.Distribution.Orders[0]
	filled := req.ExecuteAt.Add(time.Second)
	b.fill(t, entry.ID, "trend-entry-fill", entry.Quantity, "100", "0", filled, true)
	if _, err = r.Sync(ctx, filled.Add(time.Second), req.Quotes); err != nil {
		t.Fatal(err)
	}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	eventsBefore := len(state.Events)
	postsBefore := b.posts
	clock := r.Safety.source.(*incubationSafetyFixture)
	// Past the stale declaration's outcome deadline (DecidedAt+2h).
	clock.next <- req.DecidedAt.Add(2*time.Hour + time.Second)
	<-clock.waiting
	if b.posts != postsBefore {
		t.Fatal("expired unexposed sleeve triggered a protective exit on the shared book")
	}
	state, err = r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	protective := 0
	for _, e := range state.Events[eventsBefore:] {
		if e.Incubation != nil && e.Incubation.Protective() {
			protective++
		}
	}
	if protective != 0 {
		t.Fatalf("safety cycle retained %d protective events from the unexposed expired sleeve", protective)
	}
}

// #165 AC2: a holding-deadline trigger flattens only its own sleeve.
func TestIncubationSafetyFlattensOnlyTriggeredSleeve(t *testing.T) {
	ctx := context.Background()
	r, req, b := twoSleeveSafetyFixture(t, false)
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, req.DecidedAt, IncubationSafetyPolicy{Symbols: []string{"SPY"}, MaximumHolding: 3 * time.Second, Fees: map[string]string{"SPY": "1"}})
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	orders := sleeveOrderIDs(t, r)
	staleOrder, trendOrder := orders["stale"], orders["trend"]
	if staleOrder.ID == "" || trendOrder.ID == "" || len(out.Distribution.Orders) != 2 {
		t.Fatalf("expected entry orders for both sleeves: %v", orders)
	}
	_ = out
	staleFill := req.ExecuteAt.Add(time.Second)
	b.fill(t, staleOrder.ID, "stale-fill", staleOrder.Quantity, "100", "0", staleFill, true)
	trendFill := staleFill.Add(3 * time.Second)
	b.fill(t, trendOrder.ID, "trend-fill", trendOrder.Quantity, "100", "0", trendFill, true)
	if _, err = r.Sync(ctx, trendFill, req.Quotes); err != nil {
		t.Fatal(err)
	}
	postsBefore := b.posts
	clock := r.Safety.source.(*incubationSafetyFixture)
	clock.mu.Lock()
	clock.step = time.Millisecond
	clock.mu.Unlock()
	// Stale holding (opened staleFill, 3s policy) expired; trend's has not.
	clock.next <- staleFill.Add(4 * time.Second)
	<-clock.waiting
	if b.posts != postsBefore+1 {
		t.Fatalf("expected exactly one protective exit (stale sleeve), posts %d -> %d", postsBefore, b.posts)
	}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	flattened := map[string]bool{}
	for _, e := range state.Events {
		if e.Incubation != nil && e.Incubation.Protective() {
			for _, tg := range e.Incubation.Rebalance.Targets {
				if !tg.Decision.HoldExposure {
					flattened[tg.SleeveID] = true
				}
			}
		}
		if e.Order != nil && e.Order.ReduceOnly && e.Order.SleeveID == "trend" {
			t.Fatal("untriggered trend sleeve was flattened")
		}
	}
	if len(flattened) != 1 || !flattened["stale"] {
		t.Fatalf("protective flattened sleeves = %v, want [stale]", flattened)
	}
}

// A copy-follow order lives in another process's paper journal, so incubation
// cannot tell an order still being submitted from one that never was.
func TestIncubationLeavesACopyFollowBookAlone(t *testing.T) {
	ctx := context.Background()
	r, req, _, b := incubationFixture(t, false)
	order := account.BookOrder{ID: "follow-one", Symbol: "SPY", Quantity: "0.1", Limit: "100", Side: "buy", Fee: "0", AllocationID: "intent", SleeveID: followSleeve, StrategyID: "copy_follow", At: req.DecidedAt}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	state, err = r.Store.ApplyCappedBook(ctx, r.BookID, state.Version, account.BookCommand{ID: "reserve-follow", Kind: "reserve", At: req.DecidedAt, Order: &order, Marks: incubationMarks(req.Quotes)})
	if err != nil {
		t.Fatal(err)
	}
	protective := req
	protective.Protective, protective.Strategies = true, nil
	for name, act := range map[string]func() error{
		"cycle":      func() error { _, err := r.Run(ctx, req); return err },
		"protective": func() error { _, err := r.Run(ctx, protective); return err },
		"sync":       func() error { _, err := r.Sync(ctx, req.ExecuteAt, req.Quotes); return err },
		"safety":     func() error { _, err := r.Safety.cycle(ctx, fixedHealthClock{req.ExecuteAt}); return err },
	} {
		if err := act(); !errors.Is(err, errBookFollows) {
			t.Fatal(name, err)
		}
	}
	after, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil || after.Version != state.Version || b.posts != 0 {
		t.Fatal("incubation touched the book", err, after.Version, b.posts)
	}
}

func TestIncubationSharingABookWithCopyFollowCanOnlyExit(t *testing.T) {
	ctx := context.Background()
	r, req, _, b := incubationFixture(t, false)
	if _, err := r.Run(ctx, req); err != nil {
		t.Fatal(err)
	}
	at := req.ExecuteAt.Add(time.Second)
	order := account.BookOrder{ID: "follow-one", Symbol: "SPY", Quantity: "0.1", Limit: "100", Side: "buy", Fee: "0", AllocationID: "intent", SleeveID: followSleeve, StrategyID: "copy_follow", At: at}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Store.ApplyCappedBook(ctx, r.BookID, state.Version, account.BookCommand{ID: "reserve-follow", Kind: "reserve", At: at, Order: &order, Marks: incubationMarks(req.Quotes)}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Safety.cycle(ctx, fixedHealthClock{at}); err != nil {
		t.Fatal("exits stopped on a shared book", err)
	}
	next := req
	next.ID, next.DecidedAt, next.ExecuteAt = "cycle-two", at.Add(time.Second), at.Add(2*time.Second)
	r.now = func() time.Time { return next.ExecuteAt }
	if _, err = r.Run(ctx, next); !errors.Is(err, errBookFollows) || b.posts != 1 {
		t.Fatal(err, b.posts)
	}
}

// A qualified sleeve holds as long as its rule says: the policy's holding
// limit applies only until it is qualified and again once it is demoted.
func TestIncubationSafetyHoldingLimitSkipsQualifiedSleeves(t *testing.T) {
	w := &IncubationSafetyWorker{policy: IncubationSafetyPolicy{MaximumHolding: time.Hour}}
	opened := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	at := opened.Add(400 * 24 * time.Hour)
	state := account.CappedState{}
	if !w.holdingDue(state, "s", opened, at) {
		t.Fatal("a sleeve that is not qualified kept its position past the holding limit")
	}
	if w.holdingDue(state, "s", time.Time{}, at) || w.holdingDue(state, "s", opened, opened.Add(time.Hour-time.Nanosecond)) {
		t.Fatal("a flat sleeve, or one inside the limit, was due")
	}
	state.Events = append(state.Events, account.BookCommand{Qualification: &forward.Assessment{SleeveID: "s", Status: "passed"}})
	if w.holdingDue(state, "s", opened, at) {
		t.Fatal("a qualified sleeve was sold at the holding limit")
	}
	if !w.holdingDue(state, "other", opened, at) {
		t.Fatal("another sleeve's qualification lifted this sleeve's limit")
	}
	state.Events = append(state.Events, account.BookCommand{Review: &account.StrategyReview{SleeveID: "s", Action: "demote"}})
	if !w.holdingDue(state, "s", opened, at) {
		t.Fatal("a demoted sleeve kept its position past the holding limit")
	}
}

// The broker accepted the sell but lost its acknowledgement. The first
// client sees a partial fill. A fresh client reads the same journal and
// broker history, including the first fill, after a scheduled contribution.
func replayPartialExit(t *testing.T, r IncubationRunner, b *incubationTestBroker, exit *account.BookOrder, at time.Time) {
	t.Helper()
	ctx := context.Background()
	marks := map[string]string{"SPY": "100"}
	client := cappedbook.Client{Store: r.Store, Broker: b, BookID: r.BookID}
	b.fill(t, exit.ID, "partial", "0.1", "100", "0", at.Add(time.Second), false)
	snap, err := client.Sync(ctx, at.Add(2*time.Second), marks)
	// The fixture buys 0.989108910 shares at $100. Selling 0.1 at
	// the same price returns $10 and leaves the rest reserved.
	if err != nil || len(snap.Pending) != 1 || snap.Cash != "1911.089109000" || snap.Positions["SPY"] != "0.889108910" {
		t.Fatal(snap, err)
	}
	restart := at.Add(8 * 24 * time.Hour)
	if _, err = client.Fund(ctx, restart); err != nil {
		t.Fatal(err)
	}
	recovered := cappedbook.Client{Store: r.Store, Broker: b, BookID: r.BookID}
	for i := range 3 {
		now := restart.Add(time.Duration(i+1) * time.Second)
		if i == 1 {
			// A delayed report of a fill from the original DAY order.
			b.fill(t, exit.ID, "remainder", "0.889108910", "100", "0", at.Add(3*time.Second), true)
		}
		if _, err = recovered.Fund(ctx, now); err != nil {
			t.Fatal(err)
		}
		snap, err = recovered.Sync(ctx, now, marks)
		if err != nil || snap.Deposits != 1 || b.posts != 2 || b.submissions != 2 {
			t.Fatal(i, snap, err, b.posts, b.submissions)
		}
		if i == 0 {
			if snap.Cash != "2411.089109000" || snap.Positions["SPY"] != "0.889108910" || len(snap.Pending) != 1 {
				t.Fatal(snap)
			}
		} else if snap.Cash != "2500.000000000" || snap.Positions["SPY"] != "0.000000000" || len(snap.Pending) != 0 {
			t.Fatal(i, snap)
		}
	}
}

func TestIncubationSafetyIndependentQuoteClock(t *testing.T) {
	r, req, _, _ := incubationFixture(t, false)
	state, err := r.Store.CappedBook(t.Context(), r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	clock := r.Safety.source.(*incubationSafetyFixture)
	at := req.ExecuteAt
	marks := incubationMarks(req.Quotes)
	set := func(now time.Time) {
		clock.mu.Lock()
		clock.at = now
		clock.mu.Unlock()
	}
	set(at.Add(time.Second))
	if c := r.Safety.coverage(r.Store, state, at, marks); c.Ready || c.Code != "book_safety_quote_unavailable" {
		t.Fatal(c)
	}
	set(at.Add(-59 * time.Second))
	if c := r.Safety.coverage(r.Store, state, at, marks); !c.Ready || !c.ExpiresAt.Equal(at.Add(time.Second+time.Nanosecond)) {
		t.Fatal(c)
	}
}
