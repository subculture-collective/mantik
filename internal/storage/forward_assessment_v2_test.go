package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// v2Window drives one synthetic prospective-daily-alpha-v2 window through the
// real store boundaries. It is contract evidence, never a market observation.
type v2Window struct {
	t *testing.T
	s *Memory
	d forward.Declaration
	p forward.AssessmentPlan
	b account.CappedState
}

func v2Fixture(t *testing.T, edit func(*forward.Declaration, *strategygate.Record)) *v2Window {
	t.Helper()
	s := NewMemory()
	installAssessmentFixtureEvaluator(s)
	d, at := forwardFixture(t, s)
	// 16:00 UTC stays inside regular and shortened sessions across DST.
	d.WindowStart = at.UTC().Truncate(24 * time.Hour).Add(40 * time.Hour)
	week := int64(7 * 86400)
	d.WindowEnd, d.OutcomeDeadline = d.WindowStart.AddDate(0, 0, 182), d.WindowStart.AddDate(0, 0, 196)
	d.MaxHoldingSeconds, d.EligibilityTTLSeconds = week, 182*86400
	d.MinSessions, d.MinIndependentDecisions = forward.AssessmentPolicyV2Sessions, 2
	d.MinimumNetExcess, d.MaximumDrawdown = "0", "0.5"
	g := s.strategyGates[d.GateID]
	alpha := func(period string, v float64) *strategygate.Alpha { return &strategygate.Alpha{Period: period, T: &v} }
	g.Declaration.ExperimentID, g.Declaration.BaseCandidate = "v2-gate", "base"
	g.Declaration.Pooled = &strategygate.PooledAlpha{K: 4}
	g.Decision.Diagnostics = []strategygate.Diagnostic{
		{TrialID: "v2-gate-neighbour-pooled", Alpha: alpha("", -9)},
		{TrialID: "v2-gate-base-stress", Alpha: alpha("", -8)},
		{TrialID: "v2-gate-base-pooled", Alpha: alpha("2025", -7)},
		{TrialID: "v2-gate-base-pooled", Alpha: alpha("", 4)},
	}
	if edit != nil {
		edit(&d, &g)
	}
	s.strategyGates[d.GateID] = g
	w := &v2Window{t: t, s: s}
	w.declare(d, "v2-plan", at)
	b, e := s.CappedBook(context.Background(), d.BookID)
	if e != nil {
		t.Fatal(e)
	}
	w.b = b
	return w
}

func (w *v2Window) declare(d forward.Declaration, plan string, at time.Time) {
	w.t.Helper()
	ctx := context.Background()
	if _, e := w.s.DeclareForward(ctx, d, func() time.Time { return at }); e != nil {
		w.t.Fatal(e)
	}
	hold := time.Duration(d.MaxHoldingSeconds) * time.Second
	p := forward.AssessmentPlan{ID: plan, DeclarationID: d.ID, Policy: forward.AssessmentPolicyV2, TrainEnd: d.WindowStart, HoldoutStart: d.WindowStart.Add(2 * hold), PurgeSeconds: d.MaxHoldingSeconds, EmbargoSeconds: d.MaxHoldingSeconds, AlphaBasisPoints: 500, ReplayTolerance: "0.05"}
	if _, e := w.s.DeclareForwardAssessment(ctx, p, func() time.Time { return at }); e != nil {
		w.t.Fatal(e)
	}
	w.d, w.p = d, p
}

func (w *v2Window) apply(c account.BookCommand) error {
	var e error
	ctx := context.Background()
	if c.Kind == "qualification_plan" {
		w.b, e = w.s.CollectQualification(ctx, w.d.BookID, w.b.Version, c)
	} else {
		w.b, e = w.s.ApplyCappedBook(ctx, w.d.BookID, w.b.Version, c)
	}
	if e != nil {
		w.b, _ = w.s.CappedBook(ctx, w.d.BookID)
	}
	return e
}

// cycle runs one day's qualification cycle at a price, a benchmark index and a
// target (invested or flat), filling any order it produces.
func (w *v2Window) cycle(day int, price, index string, invested bool) {
	w.t.Helper()
	w.cycleWithFillDelay(day, price, index, invested, time.Second)
}

func (w *v2Window) cycleWithFillDelay(day int, price, index string, invested bool, delay time.Duration) {
	w.t.Helper()
	plan := w.plan(day, price, index, invested)
	if e := w.apply(account.BookCommand{ID: fmt.Sprintf("%s-%d", w.p.ID, day), Kind: "qualification_plan", At: plan.Rebalance.At, Incubation: &plan}); e != nil {
		w.t.Fatal(day, e)
	}
	marks := map[string]string{"SPY": price}
	snap, e := account.SnapshotCapped(w.b, marks, plan.Rebalance.At)
	if e != nil {
		w.t.Fatal(day, e)
	}
	held := snap.Positions["SPY"] != "" && snap.Positions["SPY"] != "0.000000000"
	if held == invested {
		return
	}
	must := func(c account.BookCommand) {
		w.t.Helper()
		if e := w.apply(c); e != nil {
			w.t.Fatal(day, c.Kind, e)
		}
	}
	id := fmt.Sprintf("%s-%d", w.p.ID, day)
	must(account.BookCommand{ID: plan.Rebalance.ID, Kind: "rebalance", At: plan.Rebalance.At, Rebalance: &plan.Rebalance, Marks: marks})
	snap, e = account.SnapshotCapped(w.b, marks, plan.Rebalance.At)
	if e != nil || len(snap.Distribution.Orders) != 1 {
		w.t.Fatal(day, snap.Distribution, e)
	}
	o := snap.Distribution.Orders[0]
	order := account.BookOrder{ID: o.ID, Symbol: o.Symbol, Quantity: o.Quantity, Limit: o.Limit, Side: o.Side, Fee: o.Fee, At: o.At, AllocationID: o.AllocationID, SleeveID: o.SleeveID, StrategyID: o.StrategyID, ReduceOnly: o.ReduceOnly}
	must(account.BookCommand{ID: id + "-reserve", Kind: "portfolio_reserve", At: o.At, Order: &order, Marks: marks})
	must(account.BookCommand{ID: id + "-bind", Kind: "bind", At: o.At, OrderID: o.ID, VenueOrderID: id + "-venue"})
	f := account.BookFill{ID: id + "-fill", OrderID: o.ID, VenueOrderID: id + "-venue", Symbol: o.Symbol, Quantity: o.Quantity, Price: price, Fee: "0.001", Side: o.Side, SourceSHA256: workerplan.Hash(id), At: o.At.Add(delay)}
	model, e := account.ModelIncubationFill(w.b, f)
	if e != nil {
		w.t.Fatal(day, e)
	}
	must(account.BookCommand{ID: f.ID, Kind: "fill", At: f.At, Fill: &f, ModelFill: model, Marks: marks})
}

func (w *v2Window) plan(day int, price, index string, invested bool) account.IncubationPlan {
	w.t.Helper()
	when := w.d.WindowStart.AddDate(0, 0, day)
	at := when.Add(time.Second)
	mid, _ := new(big.Rat).SetString(price)
	off := func(n int64) string { return new(big.Rat).Add(mid, big.NewRat(n, 100)).FloatString(2) }
	target, limit := allocation.TargetDecision{}, off(-100)
	if invested {
		target, limit = allocation.TargetDecision{Targets: []allocation.WeightTarget{{Asset: "SPY", Weight: "1"}}}, off(100)
	}
	point := forward.BenchmarkObservation{StrategyID: w.d.Benchmark.StrategyID, Index: index, EvidenceClass: "prospective_market_unqualified", ObservedAt: at, ReceivedAt: at}
	point.Raw, _ = json.Marshal(struct {
		StrategyID, Index, EvidenceClass string
		ObservedAt, ReceivedAt           time.Time
	}{point.StrategyID, point.Index, point.EvidenceClass, at, at})
	point.SourceSHA256 = forward.SourceDigest(point.Raw)
	return account.IncubationPlan{
		Qualification:       &forward.Collection{PlanID: w.p.ID, DecisionSources: []json.RawMessage{json.RawMessage(`{"contract_fixture":true}`)}, Benchmark: point},
		ForwardDeclarations: map[string]string{w.d.SleeveID: w.d.ID}, InputSHA256: strings.Repeat("c", 64), DecidedAt: when,
		Costs:     map[string]executioncost.Model{w.d.SleeveID: executioncost.Default()},
		Decisions: []account.IncubationDecision{{SleeveID: w.d.SleeveID, StrategyID: w.d.StrategyID}},
		Rebalance: allocation.RebalanceRequest{ID: fmt.Sprintf("%s-%d-allocation", w.p.ID, day), At: at,
			Sleeves: []allocation.Sleeve{{ID: w.d.SleeveID, StrategyID: w.d.StrategyID, GateID: w.d.GateID, Stage: "forward_only", ModelDriven: true, Risk: "1", Minimum: "1"}},
			Targets: []allocation.SleeveTarget{{SleeveID: w.d.SleeveID, Decision: target}}, Limits: map[string]string{"SPY": limit}, Fees: map[string]string{"SPY": "1"}},
		Quotes: map[string]account.IncubationQuote{"SPY": {Symbol: "SPY", Bid: off(-1), Ask: off(1), BidQuantity: "100", AskQuantity: "100", SourceSHA256: workerplan.Hash(day), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}},
	}
}

// collect runs a daily cycle for each of the window's first days. Each trade enters at 100 on the
// day before it exits at its price; the benchmark index never moves.
func (w *v2Window) collect(days int, exits map[int]string) {
	w.t.Helper()
	for day := range days {
		price, invested := "100", false
		if exit, ok := exits[day]; ok {
			price = exit
		} else if _, ok := exits[day+1]; ok {
			invested = true
		}
		w.cycle(day, price, "1.2", invested)
	}
}

// assess registers the family's one search first, as a live search would be
// registered by then. A rehearsal's probe family has none.
func (w *v2Window) assess() forward.Assessment {
	w.t.Helper()
	if !w.d.Rehearsal {
		forwardTrial(w.t, w.s, w.d, "one-search")
	}
	a, e := w.s.AssessForward(context.Background(), w.p.ID, func() time.Time { return w.d.OutcomeDeadline })
	if e != nil {
		w.t.Fatal(a.Status, a.Reason, e)
	}
	w.b, e = w.s.CappedBook(context.Background(), w.d.BookID)
	if e != nil {
		w.t.Fatal(e)
	}
	return a
}

// evaluate runs the statistics alone on a window too short to be declared. 126
// replayed sessions take seconds, and the arithmetic does not need them.
func (w *v2Window) evaluate() forward.Assessment {
	w.t.Helper()
	forwardTrial(w.t, w.s, w.d, "one-search")
	rec, e := w.s.ForwardDeclaration(context.Background(), w.d.ID)
	if e != nil {
		w.t.Fatal(e)
	}
	rec.Declaration.MinSessions = 2
	gateT, k := gateAlpha(w.s.strategyGates[w.d.GateID])
	return evaluateForwardV2(forward.AssessmentPlanRecord{Plan: w.p}, rec, w.b, sortedStarts(w.s.strategyTrials, w.d.Family), false, w.d.OutcomeDeadline, gateT, k)
}

func (w *v2Window) stage() string {
	w.t.Helper()
	roster, e := account.PortfolioRoster(w.b)
	if e != nil {
		w.t.Fatal(e)
	}
	return roster[w.d.SleeveID].Stage
}

func TestForwardAssessmentV2PassPromotesAndTrades(t *testing.T) {
	w := v2Fixture(t, nil)
	w.collect(130, map[int]string{2: "104", 6: "103"})
	a := w.assess()
	if a.Status != "passed" || !a.QualificationCredit || a.Sessions != 130 || a.IndependentDecisions != 2 {
		t.Fatal(a.Status, a.Reason, a.Sessions, a.IndependentDecisions, a.AlphaT, a.CombinedT, a.CriticalT)
	}
	if w.stage() != "qualified" {
		t.Fatal("pass did not promote", w.stage())
	}
	roster, _ := account.PortfolioRoster(w.b)
	req := allocation.RebalanceRequest{ID: "v2-qualified", At: w.d.OutcomeDeadline.Add(time.Second), Sleeves: []allocation.Sleeve{roster[w.d.SleeveID]}, Targets: []allocation.SleeveTarget{{SleeveID: w.d.SleeveID, Decision: allocation.TargetDecision{Targets: []allocation.WeightTarget{{Asset: "SPY", Weight: "1"}}}}}, Limits: map[string]string{"SPY": "101"}, Fees: map[string]string{"SPY": "1"}}
	if e := w.apply(account.BookCommand{ID: req.ID, Kind: "rebalance", At: req.At, Rebalance: &req, Marks: map[string]string{"SPY": "100"}}); e != nil {
		t.Fatal("qualified sleeve cannot trade", e)
	}
}

// A window that holds to its end has no limit per position: the store
// collects a hold far longer than a week, and the assessment counts it. Entry
// closes when the exit falls due, before the window ends.
func TestForwardAssessmentV2HoldsToTheWindowEnd(t *testing.T) {
	w := v2Fixture(t, func(d *forward.Declaration, _ *strategygate.Record) {
		d.MaxHoldingSeconds, d.HoldToWindowEnd, d.ExitLeadSeconds = 0, true, 5*86400
	})
	for day := range 30 {
		w.cycle(day, "100", "1.2", true)
	}
	w.cycle(30, "104", "1.2", false)
	w.cycle(31, "100", "1.2", true)
	w.cycle(32, "103", "1.2", false)
	a := w.evaluate()
	if a.Status != "passed" || a.IndependentDecisions != 2 {
		t.Fatal(a.Status, a.Reason, a.IndependentDecisions)
	}
	late := w.plan(177, "100", "1.2", true)
	if e := w.apply(account.BookCommand{ID: "late-entry", Kind: "qualification_plan", At: late.Rebalance.At, Incubation: &late}); e == nil {
		t.Fatal("an entry was collected after the exit fell due")
	}
}

func TestForwardAssessmentV2LossIsRetainedAsFailed(t *testing.T) {
	w := v2Fixture(t, func(d *forward.Declaration, _ *strategygate.Record) { d.MaximumDrawdown = "0.15" })
	w.collect(130, map[int]string{2: "98", 6: "97"})
	a := w.assess()
	if a.Status != "failed" || a.Reason != "net_forward_alpha_not_above_zero" || a.QualificationCredit {
		t.Fatal(a.Status, a.Reason)
	}
	retry, e := w.s.AssessForward(context.Background(), w.p.ID, func() time.Time { panic("retained failure reread the clock") })
	if e != nil || !reflect.DeepEqual(a, retry) || w.stage() == "qualified" {
		t.Fatal(retry.Status, w.stage(), e)
	}
}

// The ceiling bounds the loss on the money the sleeve had in the market. Many
// other trades in the window must not dilute it.
func TestForwardAssessmentV2DrawdownIgnoresTurnover(t *testing.T) {
	w := v2Fixture(t, func(d *forward.Declaration, _ *strategygate.Record) { d.MaximumDrawdown = "0.1" })
	w.collect(22, map[int]string{2: "108", 6: "108", 10: "108", 14: "108", 20: "80"})
	a := w.evaluate()
	drawdown, _ := new(big.Rat).SetString(a.MaximumDrawdown)
	if a.Status != "failed" || a.Reason != "declared_drawdown_exceeded" || drawdown.Cmp(big.NewRat(15, 100)) < 0 {
		t.Fatal(a.Status, a.Reason, a.MaximumDrawdown)
	}
	net, _ := new(big.Rat).SetString(a.NetReturn)
	bench, ok := new(big.Rat).SetString(a.BenchmarkReturn)
	if !ok {
		t.Fatal(a.Status, a.Reason, a.BenchmarkReturn)
	}
	excess, _ := new(big.Rat).SetString(a.NetExcess)
	if excess.Sign() <= 0 || new(big.Rat).Sub(net, bench).Cmp(excess) != 0 {
		t.Fatal("returns do not add up", a.NetReturn, a.BenchmarkReturn, a.NetExcess)
	}
}

// A rising benchmark is charged against the exposure that was held, and the
// report says how much of the return it accounts for.
func TestForwardAssessmentV2ReportsTheMatchedBenchmark(t *testing.T) {
	w := v2Fixture(t, nil)
	for day := range 10 {
		index, price := "1", "100"
		if day >= 6 {
			index, price = "1.03", "103"
		}
		w.cycle(day, price, index, day == 5)
	}
	w.cycle(10, "100", "1.03", true)
	w.cycle(11, "100", "1.03", false)
	a := w.evaluate()
	bench, ok := new(big.Rat).SetString(a.BenchmarkReturn)
	if !ok {
		t.Fatal(a.Status, a.Reason, a.BenchmarkReturn)
	}
	if bench.Cmp(big.NewRat(29, 1000)) < 0 || bench.Cmp(big.NewRat(31, 1000)) > 0 {
		t.Fatal(a.Status, a.Reason, a.NetReturn, a.BenchmarkReturn, a.NetExcess)
	}
}

func TestForwardAssessmentV2AbortReleasesTheSleeve(t *testing.T) {
	w := v2Fixture(t, nil)
	w.cycle(0, "100", "1.2", false)
	a := w.assess()
	if a.Status != "aborted_operational" || a.QualificationCredit || account.ForwardBindings(w.b)[w.d.SleeveID] != "" {
		t.Fatal(a.Status, a.Reason, account.ForwardBindings(w.b))
	}
	at := w.d.OutcomeDeadline.Add(time.Hour)
	next := w.d
	next.ID = "forward-two"
	next.WindowStart = at.Add(time.Hour)
	next.WindowEnd, next.OutcomeDeadline = next.WindowStart.AddDate(0, 0, 182), next.WindowStart.AddDate(0, 0, 196)
	// The next window trades under a gate that counted the registered search.
	g := w.s.strategyGates[w.d.GateID]
	g.Decision.SearchTotal = 1
	w.s.strategyGates[w.d.GateID] = g
	w.declare(next, "v2-plan-two", at)
	w.cycle(0, "100", "1.2", true)
	w.cycle(1, "101", "1.2", false)
	if account.ForwardBindings(w.b)[w.d.SleeveID] != next.ID {
		t.Fatal("new window is not bound")
	}
	// Only what came before the abort is forgiven.
	plan := w.plan(2, "100", "1.2", false)
	plan.Qualification = nil
	if e := w.apply(account.BookCommand{ID: "ordinary", Kind: "incubation_plan", At: plan.Rebalance.At, Incubation: &plan}); e != nil {
		t.Fatal(e)
	}
	plan = w.plan(3, "100", "1.2", false)
	if e := w.apply(account.BookCommand{ID: "after-ordinary", Kind: "qualification_plan", At: plan.Rebalance.At, Incubation: &plan}); e == nil || !strings.Contains(e.Error(), "separate_new_window_owner") {
		t.Fatal("an ordinary plan inside the new window was accepted", e)
	}
}

// A window that ends holding a late-filled position is not free to reuse.
func TestForwardAssessmentV2OpenLateEpisodeDoesNotAbort(t *testing.T) {
	w := v2Fixture(t, nil)
	w.cycleWithFillDelay(0, "100", "1.2", true, 23*time.Hour+59*time.Minute)
	a := w.evaluate()
	if a.Status != "unavailable" || a.Reason != "unclosed_or_overlapping_exposure" || a.QualificationCredit || a.ExcludedDays != 0 {
		t.Fatal(a.Status, a.Reason)
	}
}

// A lifecycle probe's gate has no alpha and no search trials. Its rehearsal
// still ends in a retained conclusion, without credit (#169).
func TestForwardAssessmentV2RehearsalWithoutGateAlphaCompletes(t *testing.T) {
	w := v2Fixture(t, func(d *forward.Declaration, g *strategygate.Record) {
		d.Rehearsal = true
		g.Declaration.Pooled, g.Decision.Diagnostics = nil, nil
	})
	w.collect(130, map[int]string{2: "98", 6: "97"})
	a := w.assess()
	if a.Status != "rehearsal_complete" || a.Reason != "rehearsal_without_gate_alpha" || a.QualificationCredit || a.SearchTotal != 0 || w.stage() == "qualified" {
		t.Fatal(a.Status, a.Reason, a.SearchTotal, w.stage())
	}
	if retained, ok := assessmentRetry(w.b, w.p.ID); !ok || retained.SHA256 != a.SHA256 {
		t.Fatal("rehearsal conclusion is not retained")
	}
}

// A protective exit has no benchmark observation of its own. Its quote price
// must never be read as an index: the collected index starts near 1.
func TestProtectiveExitKeepsTheCollectedBenchmarkScale(t *testing.T) {
	w := v2Fixture(t, nil)
	w.cycle(0, "100", "1.2", true)
	plan := w.plan(1, "90", "1.2", false)
	plan.Qualification = nil
	entry := *w.b.Events[0].Incubation
	protective := protectivePlan(plan, w.p.ID, w.d.Benchmark.StrategyID, entry.Qualification.Benchmark.Index)
	b := protective.Qualification.Benchmark
	if b.Index != "1.2" || !b.ObservedAt.Equal(plan.Quotes["SPY"].OccurredAt) || b.Validate(plan.Rebalance.At) != nil {
		t.Fatal(b)
	}
	if e := protectivePlan(plan, w.p.ID, w.d.Benchmark.StrategyID, "").Qualification.Benchmark.Validate(plan.Rebalance.At); e == nil {
		t.Fatal("an exit before any collection has a benchmark")
	}
}
