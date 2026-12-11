package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/probe"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// probeGateDeclaration is an isolated contract fixture for a lifecycle probe.
func probeGateDeclaration(t *testing.T, id string, p *probe.Strategy, assets []string) strategygate.Declaration {
	t.Helper()
	sid, e := p.Spec().ID()
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(p.Spec())
	cost, _ := json.Marshal(engine.DefaultCost)
	return strategygate.Declaration{ID: id, Family: "lifecycle-probe", Account: "cash", StrategyID: sid, Spec: raw, BaseCost: cost, Balance: "2000", Minimum: "1", Policy: "backtest-gate-v1", Benchmark: "cash", Assets: assets, DataSHA256: strings.Repeat("a", 64)}
}

func TestProbeGateMakesNoClaimAndCannotQualify(t *testing.T) {
	ctx := context.Background()
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	p, err := probe.New(probe.Config{Assets: []string{"MSFT", "AAPL"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = backtest.DeclareGate(ctx, m, probeGateDeclaration(t, "probe-wrong-assets", p, []string{"AAPL"})); err == nil {
		t.Fatal("probe gate accepted assets that differ from the probe")
	}
	d := probeGateDeclaration(t, "probe-gate", p, []string{"MSFT", "AAPL"})
	if _, err = backtest.DeclareGate(ctx, m, d); err != nil {
		t.Fatal(err)
	}
	g, err := backtest.EvaluateGate(ctx, m, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.Decision.Status != "probe" || g.Decision.EvidenceClass != "operational_probe" || !g.Decision.AdmitsIncubation() || g.Decision.SearchTotal != 0 || len(g.Decision.Checks) != 1 || !g.Decision.Checks[0].Skipped {
		t.Fatal("probe gate decision", g.Decision)
	}
	// A probe spec can never receive a performance pass.
	other := probeGateDeclaration(t, "probe-passed", p, []string{"AAPL", "MSFT"})
	if _, err = m.DeclareStrategyGate(ctx, other); err != nil {
		t.Fatal(err)
	}
	passed := *g.Decision
	passed.ID, passed.Status, passed.EvidenceClass = other.ID, "passed", "historical_market_unqualified"
	passed.DeclarationSHA256, _ = strategygate.Hash(other)
	if _, err = m.RecordStrategyGate(ctx, passed); !errors.Is(err, strategygate.ErrInvalid) {
		t.Fatal("probe spec recorded as passed", err)
	}
	// Nor can it be declared for forward qualification.
	at := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	if _, err = m.CreateCappedBook(ctx, account.DefaultCappedConfig("probe-book", "paper-fixture", account.Cash, at.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	bench := strategy.Spec{Name: "cash", Version: "1", Data: []string{strategy.KindDailyBars}}
	bid, _ := bench.ID()
	fd := forward.Declaration{ID: "probe-forward", Family: d.Family, GateID: d.ID, BookID: "probe-book", SleeveID: "probe", StrategyID: d.StrategyID, Spec: p.Spec(), Benchmark: forward.Benchmark{StrategyID: bid, Spec: bench}, WindowStart: at, WindowEnd: at.Add(24 * time.Hour), OutcomeDeadline: at.Add(48 * time.Hour), MaxHoldingSeconds: 120, EligibilityTTLSeconds: 86400, MinSessions: 2, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.05", MaxSearchTrials: 1}
	if _, err = m.DeclareForward(ctx, fd, func() time.Time { return at.Add(-time.Second) }); !errors.Is(err, forward.ErrConflict) {
		t.Fatal("probe declared for forward qualification", err)
	}
}

func TestProbeOpensProtectsAndClosesAnyStocks(t *testing.T) {
	ctx := context.Background()
	assets := []string{"AAPL", "MSFT"}
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	p, err := probe.New(probe.Config{Assets: assets})
	if err != nil {
		t.Fatal(err)
	}
	d := probeGateDeclaration(t, "probe-gate", p, assets)
	if _, err = backtest.DeclareGate(ctx, m, d); err != nil {
		t.Fatal(err)
	}
	if _, err = backtest.EvaluateGate(ctx, m, d.ID); err != nil {
		t.Fatal(err)
	}
	decision := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	execution := decision.Add(time.Second)
	if _, err = m.CreateCappedBook(ctx, account.DefaultCappedConfig("probe-book", "paper-fixture", account.Cash, decision.Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	b := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	r := IncubationRunner{Store: m, Broker: b, BookID: "probe-book", now: func() time.Time { return execution }}
	fees := map[string]string{"AAPL": "1", "MSFT": "1"}
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, decision, IncubationSafetyPolicy{Symbols: assets, MaximumHolding: 3 * time.Second, Fees: fees})
	quotes := map[string]account.IncubationQuote{}
	for _, a := range assets {
		quotes[a] = account.IncubationQuote{Symbol: a, Bid: "99.99", Ask: "100.01", BidQuantity: "100", AskQuantity: "100", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: execution, ReceivedAt: execution}
	}
	req := IncubationRequest{ID: "probe-one", InputSHA256: strings.Repeat("c", 64), DecidedAt: decision, ExecuteAt: execution, Strategies: []IncubatingStrategy{{SleeveID: "probe", GateID: d.ID, Risk: "1", Strategy: p, Source: incubationTestSource{}, Assets: assets}}, Quotes: quotes, Limits: map[string]string{"AAPL": "101", "MSFT": "101"}, Fees: fees, Calendar: incubationTestCalendar(decision)}
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if b.posts != 2 || len(out.Distribution.Orders) != 2 || out.QualificationCredit {
		t.Fatal("probe entry", out, b.posts)
	}
	if sleeves := out.Plan.Rebalance.Sleeves; len(sleeves) != 1 || sleeves[0].Stage != "probe" || sleeves[0].ModelDriven {
		t.Fatal("probe sleeve stage", sleeves)
	}
	budget, _ := new(big.Rat).SetString(out.Distribution.Sleeves[0].Budget)
	if budget.Cmp(big.NewRat(20, 1)) > 0 {
		t.Fatal("probe exceeded the 1% sandbox cap", budget)
	}
	filled := execution.Add(time.Second)
	for i, o := range out.Distribution.Orders {
		if o.Side != "buy" {
			t.Fatal("probe entry is not a buy", o)
		}
		b.fill(t, o.ID, "probe-entry-"+o.Symbol, o.Quantity, "100", "0", filled.Add(time.Duration(i)*time.Millisecond), true)
	}
	if _, err = r.Sync(ctx, filled.Add(time.Second), quotes); err != nil {
		t.Fatal(err)
	}
	// The supervisor, not another strategy decision, closes at the holding limit.
	clock := r.Safety.source.(*incubationSafetyFixture)
	clock.mu.Lock()
	clock.step = time.Millisecond
	clock.mu.Unlock()
	clock.next <- filled.Add(4 * time.Second)
	<-clock.waiting
	if b.posts != 4 {
		t.Fatal("supervisor did not route the protective exits", b.posts)
	}
	state, err := m.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range state.Events {
		if event.Order != nil && event.Order.ReduceOnly {
			if event.Order.Side != "sell" {
				t.Fatal("protective exit is not a sell", event.Order)
			}
			b.fill(t, event.Order.ID, "probe-exit-"+event.Order.Symbol, event.Order.Quantity, "99.99", "0", clock.Now().Add(time.Second), true)
		}
	}
	clock.next <- clock.Now().Add(2 * time.Second)
	<-clock.waiting
	state, err = m.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := account.SnapshotCapped(state, incubationMarks(quotes), clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assets {
		if snap.Positions[a] != "0.000000000" {
			t.Fatal("probe not closed", a, snap.Positions)
		}
	}
	if b.posts != 4 {
		t.Fatal("closed probe submitted more work", b.posts)
	}
}

func TestCompileIncubationProbeEntry(t *testing.T) {
	entry := IncubationStrategyInput{SleeveID: "probe", Probe: &probe.Config{Assets: []string{"TSLA", "NVDA"}}}
	s, assets, err := CompileIncubationStrategy(entry)
	if err != nil || !s.Spec().Probe || strings.Join(assets, ",") != "NVDA,TSLA" {
		t.Fatal(s, assets, err)
	}
	entry.Assets = []string{"TSLA"}
	if _, _, err = CompileIncubationStrategy(entry); err == nil {
		t.Fatal("listed assets differ from the probe")
	}
	entry.Assets, entry.Library = nil, &library.Config{}
	if _, _, err = CompileIncubationStrategy(entry); err == nil {
		t.Fatal("accepted two strategy choices")
	}
}

// A rehearsal window collects a lifecycle probe's real cycles (#169); without
// the rehearsal flag the same collection is refused.
func TestRehearsalWindowCollectsALifecycleProbe(t *testing.T) {
	ctx := context.Background()
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	p, err := probe.New(probe.Config{Assets: []string{"SPY"}})
	if err != nil {
		t.Fatal(err)
	}
	gate := probeGateDeclaration(t, "probe-gate", p, []string{"SPY"})
	if _, err = backtest.DeclareGate(ctx, m, gate); err != nil {
		t.Fatal(err)
	}
	if _, err = backtest.EvaluateGate(ctx, m, gate.ID); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	if _, err = m.CreateCappedBook(ctx, account.DefaultCappedConfig("probe-book", "paper-fixture", account.Cash, start.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	bench := strategy.Spec{Name: "cash", Version: "1", Data: []string{strategy.KindDailyBars}}
	bid, _ := bench.ID()
	d := forward.Declaration{ID: "probe-rehearsal", Family: gate.Family, GateID: gate.ID, BookID: "probe-book", SleeveID: "probe", StrategyID: gate.StrategyID, Spec: p.Spec(), Benchmark: forward.Benchmark{StrategyID: bid, Spec: bench}, WindowStart: start, WindowEnd: start.Add(7 * 24 * time.Hour), OutcomeDeadline: start.Add(8 * 24 * time.Hour), MaxHoldingSeconds: 60, EligibilityTTLSeconds: 7 * 86400, MinSessions: 2, MinIndependentDecisions: 2, MinimumNetExcess: "0", MaximumDrawdown: "0.05", MaxSearchTrials: 1, Rehearsal: true}
	before := func() time.Time { return start.Add(-time.Second) }
	if _, err = m.DeclareForward(ctx, d, before); err != nil {
		t.Fatal(err)
	}
	plan := forward.AssessmentPlan{ID: "probe-plan", DeclarationID: d.ID, Policy: forward.AssessmentPolicy, TrainEnd: start, HoldoutStart: start.Add(2 * time.Minute), PurgeSeconds: 60, EmbargoSeconds: 60, AlphaBasisPoints: 500}
	if _, err = m.DeclareForwardAssessment(ctx, plan, before); err != nil {
		t.Fatal(err)
	}
	b := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	execution := start.Add(time.Second)
	r := IncubationRunner{Store: m, Broker: b, BookID: d.BookID, now: func() time.Time { return execution }}
	r.Safety = startIncubationTestSafety(t, r, start)

	point := forward.BenchmarkObservation{StrategyID: bid, Index: "100", EvidenceClass: "prospective_market_unqualified", ObservedAt: execution, ReceivedAt: execution}
	point.Raw, _ = json.Marshal(struct {
		StrategyID, Index, EvidenceClass string
		ObservedAt, ReceivedAt           time.Time
	}{bid, point.Index, point.EvidenceClass, execution, execution})
	point.SourceSHA256 = forward.SourceDigest(point.Raw)
	series, err := incubationTestSource{}.AdjustedBars(ctx, "SPY", start)
	if err != nil {
		t.Fatal(err)
	}
	next := nextForwardCycle(IncubationRequest{}, "probe-cycle", start)
	raw, err := json.Marshal(IncubationInput{ID: next.ID, DecidedAt: start, ExecuteAt: execution, Qualification: &forward.Collection{PlanID: plan.ID, Benchmark: point}, Quotes: next.Quotes, Limits: map[string]string{"SPY": "101"}, Fees: map[string]string{"SPY": "1"}, Calendar: next.Calendar,
		Strategies: []IncubationStrategyInput{{SleeveID: d.SleeveID, GateID: gate.ID, Risk: "1", ForwardDeclarationID: d.ID, Probe: &probe.Config{Assets: []string{"SPY"}}, Assets: []string{"SPY"}, Bars: map[string][]storage.DailyBar{"SPY": {series.Bars[0].Raw}}}}})
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeIncubationInput(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Run(ctx, req)
	if err != nil || out.Plan.Qualification == nil || out.QualificationCredit || b.posts != 1 || out.Plan.Rebalance.Sleeves[0].Stage != "probe" {
		t.Fatal("rehearsal cycle not collected", out.Plan.Rebalance.Sleeves, b.posts, err)
	}

	// The durable evaluator takes the same plan only for a rehearsal.
	book, err := m.CappedBook(ctx, d.BookID)
	if err != nil {
		t.Fatal(err)
	}
	g, err := m.StrategyGate(ctx, gate.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, event := range book.Events {
		if event.Kind != "qualification_plan" {
			continue
		}
		prefix := account.CappedPrefix(book, i)
		if err = EvaluateQualificationCollection(ctx, prefix, event, forward.Record{Declaration: d}, g, 0); err != nil {
			t.Fatal(err)
		}
		d.Rehearsal = false
		if err = EvaluateQualificationCollection(ctx, prefix, event, forward.Record{Declaration: d}, g, 0); !errors.Is(err, forward.ErrConflict) {
			t.Fatal("a probe was collected outside a rehearsal", err)
		}
		return
	}
	t.Fatal("no qualification event")
}
