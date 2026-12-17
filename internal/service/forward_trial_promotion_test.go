package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// trialWindow drives one admitted trial's forward window through the store's
// book boundaries, one synthetic cycle a day. It is contract evidence, never
// a market observation.
// trialTestStore is what a trial's window, assessment, cycle and reviews use.
type trialTestStore interface {
	IncubationStore
	ForwardTrialAdmissionStore
	storage.TheoryStore
	storage.TheoryCheckStore
	AssessForward(context.Context, string, func() time.Time) (forward.Assessment, error)
}

type trialWindow struct {
	t      *testing.T
	m      trialTestStore
	trials []forwardtrial.Trial
	trial  forwardtrial.Trial
	d      forward.Declaration
	g      strategygate.Record
	b      account.CappedState
	admit  time.Time
	venue  *incubationTestBroker
}

// broker is the paper venue as the book left it: each synthetic window order
// was placed and filled there.
func (w *trialWindow) broker() *incubationTestBroker {
	w.t.Helper()
	if w.venue != nil {
		return w.venue
	}
	b := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	orders := map[string]account.BookOrder{}
	venues := map[string]string{}
	for _, e := range w.b.Events {
		switch {
		case e.Kind == "portfolio_reserve" && e.Order != nil:
			orders[e.Order.ID] = *e.Order
		case e.Kind == "bind":
			venues[e.OrderID] = e.VenueOrderID
		}
	}
	for id, o := range orders {
		b.orders[id] = alpaca.PaperOrder{ID: venues[id], ClientOrderID: id, Symbol: o.Symbol, Qty: o.Quantity, Side: o.Side, Type: "limit", TimeInForce: "day", LimitPrice: o.Limit, Status: "filled", FilledQty: o.Quantity}
	}
	for _, e := range w.b.Events {
		if e.Kind != "fill" || e.Fill == nil {
			continue
		}
		b.fills = append(b.fills, venueFill(w.t, *e.Fill))
	}
	return b
}

// venueFill is the paper venue's activity for a fill.
func venueFill(t *testing.T, f account.BookFill) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": f.ID, "order_id": f.VenueOrderID, "symbol": f.Symbol, "side": f.Side, "qty": f.Quantity, "price": f.Price, "commission": f.Fee, "transaction_time": f.At})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// newTrialWindow admits three leads to a fresh balance-funded book and picks
// the trial trading LEE.
func newTrialWindow(t *testing.T) *trialWindow {
	t.Helper()
	ctx := context.Background()
	var m trialTestStore
	if strings.Contains(t.Name(), "PostgresContracts") {
		m = qualificationPostgres(t)
	} else {
		memory, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
		if err != nil {
			t.Fatal(err)
		}
		m = memory
	}
	var err error
	at := time.Date(2027, 1, 4, 15, 0, 0, 0, time.UTC)
	cfg := account.DefaultCappedConfig("trial-book", "paper-fixture", account.Cash, at.Add(-time.Hour))
	cfg.FundingMode, cfg.OpeningCash, cfg.DepositAmount, cfg.EveryWeeks = account.BalanceFunded, "100000", "0", 0
	if _, err = m.CreateCappedBook(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	noteAt := at.Add(-48 * time.Hour)
	recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.6, noteAt)
	recordLead(t, m, "GCI", []string{"GCI", "NWSA"}, 22, 0.9, noteAt.Add(time.Hour))
	recordLead(t, m, "ABC", []string{"ABC"}, 23, 0.5, noteAt.Add(2*time.Hour))
	if _, _, err = AdmitForwardTrials(ctx, m, "trial-book", at.Add(2*time.Minute), strings.Repeat("c", 64), func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	w := &trialWindow{t: t, m: m, admit: at}
	if w.trials, err = m.ForwardTrials(ctx); err != nil || len(w.trials) != 3 {
		t.Fatal(len(w.trials), err)
	}
	for _, trial := range w.trials {
		if slices.Equal(trial.Symbols, []string{"LEE"}) {
			w.trial = trial
		}
	}
	rec, err := m.ForwardDeclaration(ctx, w.trial.DeclarationID)
	if err != nil {
		t.Fatal(err)
	}
	w.d = rec.Declaration
	if w.g, err = m.StrategyGate(ctx, w.trial.GateID); err != nil {
		t.Fatal(err)
	}
	w.reload()
	return w
}

func (w *trialWindow) reload() {
	w.t.Helper()
	var err error
	if w.b, err = w.m.CappedBook(context.Background(), "trial-book"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *trialWindow) apply(c account.BookCommand) {
	w.t.Helper()
	var err error
	if w.b, err = w.m.ApplyCappedBook(context.Background(), "trial-book", w.b.Version, c); err != nil {
		w.t.Fatal(c.ID, c.Kind, err)
	}
}

// cycle records one day's trial cycle at a price and a benchmark index, then
// fills the order it sizes, if any. A trial cycle carries the benchmark in the
// plan itself, not in a qualification collection.
func (w *trialWindow) cycle(day int, price, index string, invested bool) {
	w.t.Helper()
	symbol := w.trial.Symbols[0]
	when := w.d.WindowStart.AddDate(0, 0, day)
	at := when.Add(time.Second)
	mid, _ := new(big.Rat).SetString(price)
	off := func(n int64) string { return new(big.Rat).Add(mid, big.NewRat(n, 100)).FloatString(2) }
	target, limit := allocation.TargetDecision{}, off(-100)
	if invested {
		target, limit = allocation.TargetDecision{Targets: []allocation.WeightTarget{{Asset: symbol, Weight: "1"}}}, off(100)
	}
	bench, err := admit.Benchmark()
	if err != nil {
		w.t.Fatal(err)
	}
	obs, err := NewBenchmarkObservation(bench.StrategyID, index, "contract fixture", at, at)
	if err != nil {
		w.t.Fatal(err)
	}
	reading, err := allocation.NewAccountBalance("paper-fixture", "100000", strings.Repeat("f", 64), when.Add(-time.Second), when.Add(-time.Second))
	if err != nil {
		w.t.Fatal(err)
	}
	cost, err := executioncost.FromDeclaration(w.g.Declaration.BaseCost, true)
	if err != nil {
		w.t.Fatal(err)
	}
	plan := account.IncubationPlan{
		Benchmark: &obs, ForwardDeclarations: map[string]string{w.d.SleeveID: w.d.ID}, InputSHA256: strings.Repeat("c", 64), DecidedAt: when,
		Costs:     map[string]executioncost.Model{w.d.SleeveID: cost},
		Decisions: []account.IncubationDecision{{SleeveID: w.d.SleeveID, StrategyID: w.d.StrategyID}},
		Rebalance: allocation.RebalanceRequest{ID: fmt.Sprintf("trial-%d-allocation", day), At: at, Balance: &reading,
			Sleeves: []allocation.Sleeve{{ID: w.d.SleeveID, StrategyID: w.d.StrategyID, GateID: w.d.GateID, Stage: "forward_only", ModelDriven: true, Risk: "1", Minimum: w.g.Decision.Minimum}},
			Targets: []allocation.SleeveTarget{{SleeveID: w.d.SleeveID, Decision: target}}, Limits: map[string]string{symbol: limit}, Fees: map[string]string{symbol: "1"}},
		Quotes: map[string]account.IncubationQuote{symbol: {Symbol: symbol, Bid: off(-1), Ask: off(1), BidQuantity: "100", AskQuantity: "100", SourceSHA256: workerplan.Hash(day), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}},
	}
	id := fmt.Sprintf("trial-%d", day)
	w.apply(account.BookCommand{ID: id, Kind: "incubation_plan", At: at, Incubation: &plan})
	marks := map[string]string{symbol: price}
	snap, err := account.SnapshotCapped(w.b, marks, at)
	if err != nil {
		w.t.Fatal(day, err)
	}
	held := snap.Positions[symbol] != "" && snap.Positions[symbol] != "0.000000000"
	if held == invested {
		return
	}
	w.apply(account.BookCommand{ID: plan.Rebalance.ID, Kind: "rebalance", At: at, Rebalance: &plan.Rebalance, Marks: marks})
	if snap, err = account.SnapshotCapped(w.b, marks, at); err != nil || len(snap.Distribution.Orders) != 1 {
		w.t.Fatal(day, snap.Distribution, err)
	}
	o := snap.Distribution.Orders[0]
	order := account.BookOrder{ID: o.ID, Symbol: o.Symbol, Quantity: o.Quantity, Limit: o.Limit, Side: o.Side, Fee: o.Fee, At: o.At, AllocationID: o.AllocationID, SleeveID: o.SleeveID, StrategyID: o.StrategyID, ReduceOnly: o.ReduceOnly}
	w.apply(account.BookCommand{ID: id + "-reserve", Kind: "portfolio_reserve", At: o.At, Order: &order, Marks: marks})
	w.apply(account.BookCommand{ID: id + "-bind", Kind: "bind", At: o.At, OrderID: o.ID, VenueOrderID: id + "-venue"})
	f := account.BookFill{ID: id + "-fill", OrderID: o.ID, VenueOrderID: id + "-venue", Symbol: o.Symbol, Quantity: o.Quantity, Price: price, Fee: "0.001", Side: o.Side, At: o.At.Add(time.Second)}
	sum := sha256.Sum256(venueFill(w.t, f))
	f.SourceSHA256 = hex.EncodeToString(sum[:])
	model, err := account.ModelIncubationFill(w.b, f)
	if err != nil {
		w.t.Fatal(day, err)
	}
	w.apply(account.BookCommand{ID: f.ID, Kind: "fill", At: f.At, Fill: &f, ModelFill: model, Marks: marks})
}

// collect runs days cycles. Each trade enters at 100 the day before it exits
// at its price; the benchmark index never moves.
func (w *trialWindow) collect(days int, exits map[int]string) {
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

func (w *trialWindow) assess(at time.Time) forward.Assessment {
	w.t.Helper()
	a, err := w.m.AssessForward(context.Background(), w.trial.PlanID, func() time.Time { return at })
	if err != nil {
		w.t.Fatal(a.Status, a.Reason, err)
	}
	w.reload()
	return a
}

// promotedCycle runs one trial-collect cycle through the incubation runner
// at decided, with the promoted sleeves sized by their forward volatility.
func (w *trialWindow) promotedCycle(decided time.Time, posts *int) IncubationResult {
	w.t.Helper()
	ctx := context.Background()
	promoted, err := PromotedSleeves(w.b)
	if err != nil {
		w.t.Fatal(err)
	}
	active, err := account.ActiveSleeves(w.b)
	if err != nil {
		w.t.Fatal(err)
	}
	risk := map[string]string{}
	for sleeve, q := range promoted {
		active[sleeve], risk[sleeve] = true, TrialRisk(q)
	}
	trials := TrialsInCycle(w.trials, "trial-book", active, decided)
	execution := decided.Add(time.Second)
	cal := trialTestCalendar(w.t, decided, 40)
	data := TrialCycleData{Calendar: cal, Bars: map[string][]storage.DailyBar{}, Quotes: map[string]account.IncubationQuote{}, Limits: map[string]string{}, Fees: map[string]string{}, Risk: risk, Benchmark: trialTestBenchmark(w.t, execution)}
	symbols := TrialSymbols(trials)
	for _, s := range symbols {
		data.Bars[s] = trialTestBars(s, cal.Sessions[:len(cal.Sessions)-1])
		data.Quotes[s] = account.IncubationQuote{Symbol: s, Bid: "99.99", Ask: "100.01", BidQuantity: "10000", AskQuantity: "10000", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: execution, ReceivedAt: execution}
		data.Limits[s], data.Fees[s] = "101", "1"
	}
	reading, err := allocation.NewAccountBalance("paper-fixture", "100000", strings.Repeat("f", 64), execution.Add(-10*time.Second), execution.Add(-5*time.Second))
	if err != nil {
		w.t.Fatal(err)
	}
	data.Balance = &reading
	in, err := AssembleTrialCycle("trial-book", trials, data, decided, execution)
	if err != nil {
		w.t.Fatal(err)
	}
	req, err := IncubationRequestFromInput(in)
	if err != nil {
		w.t.Fatal(err)
	}
	b := w.broker()
	r := IncubationRunner{Store: w.m, Broker: b, BookID: "trial-book", now: func() time.Time { return execution }}
	r.Safety = startIncubationTestSafetyWithPolicy(w.t, r, execution.Add(-time.Second), IncubationSafetyPolicy{Symbols: symbols, MaximumHolding: 90 * 24 * time.Hour, Fees: data.Fees})
	out, err := r.Run(ctx, req)
	if err != nil {
		w.t.Fatal(err)
	}
	if posts != nil {
		*posts = b.posts
	}
	w.venue = b
	w.reload()
	return out
}

// TestForwardTrialPassPromotesToAQualifiedSleeve runs a trial's whole window,
// assesses it at the outcome deadline, and trades the promoted sleeve in the
// next cycle on the qualified share.
func TestForwardTrialPassPromotesToAQualifiedSleeve(t *testing.T) {
	ctx := context.Background()
	w := newTrialWindow(t)
	exits := map[int]string{}
	for day := 3; day < 100; day += 7 {
		exits[day] = "104"
	}
	w.collect(130, exits)

	early := w.assess(w.d.OutcomeDeadline.Add(-time.Hour))
	if early.Status != "unavailable" || early.Reason != "outcome_window_not_closed" {
		t.Fatal(early.Status, early.Reason)
	}
	a := w.assess(w.d.OutcomeDeadline)
	if a.Status != "passed" || !a.QualificationCredit || a.Policy != forward.AssessmentPolicyForwardOnly || a.Reason != "forward_only_alpha_passed" {
		t.Fatal(a.Status, a.Reason, a.Sessions, a.IndependentDecisions, a.AlphaT, a.CriticalT)
	}
	// The programme is every recorded trial, and the bar is the gate's
	// family-wise rule at 5% split three ways.
	ids := []string{}
	for _, trial := range w.trials {
		ids = append(ids, trial.ID)
	}
	slices.Sort(ids)
	if a.TrialID != w.trial.ID || a.ProgrammeRule != forward.ProgrammeRule || a.ProgrammeTotal != 3 || !slices.Equal(a.Programme, ids) || a.CriticalT != fmt.Sprintf("%.6f", forward.CriticalTAt(0.05, 3)) || !strings.HasPrefix(a.Level, "0.016666") {
		t.Fatal(a.TrialID, a.ProgrammeRule, a.ProgrammeTotal, a.Programme, a.CriticalT, a.Level)
	}
	if a.Sessions != 130 || len(a.Daily) != 130 || a.Volatility == "" || a.IndependentDecisions != len(exits) {
		t.Fatal(a.Sessions, len(a.Daily), a.Volatility, a.IndependentDecisions)
	}
	outcomes, err := w.m.ForwardTrialOutcomes(ctx)
	if err != nil || len(outcomes) != 1 {
		t.Fatal(outcomes, err)
	}
	o := outcomes[0]
	if o.TrialID != w.trial.ID || o.Status != "passed" || o.SetID != w.trial.SetID || o.Number != w.trial.Number || o.Attempt != w.trial.Attempt || o.Assessment.SHA256 != a.SHA256 {
		t.Fatal(o)
	}
	again := w.assess(w.d.OutcomeDeadline.Add(time.Hour))
	if again.SHA256 != a.SHA256 {
		t.Fatal("a retry reassessed the trial")
	}
	if outcomes, _ = w.m.ForwardTrialOutcomes(ctx); len(outcomes) != 1 {
		t.Fatal("a retry recorded a second outcome", len(outcomes))
	}

	records, err := account.SleeveRecords(w.b)
	record := records[w.trial.SleeveID]
	if err != nil || record.Attribution == nil || len(record.Attribution.Orders) != record.Orders || record.Attribution.Realized == "" || record.Attribution.Unrealized != "0.000000000" {
		t.Fatalf("closed trial attribution: %v, %v", record.Attribution, err)
	}
	for _, row := range record.Attribution.Orders {
		if row.Order.StrategyID != w.trial.StrategyID || len(row.Fills) == 0 || row.Fills[0].OrderID != row.Order.ID {
			t.Fatal(row)
		}
	}

	roster, err := account.PortfolioRoster(w.b)
	if err != nil {
		t.Fatal(err)
	}
	owner := roster[w.trial.SleeveID]
	if owner.Stage != "qualified" || owner.ModelDriven {
		t.Fatal("a forward-only pass must leave the model-driven cap", owner)
	}
	promoted, err := PromotedSleeves(w.b)
	if err != nil || len(promoted) != 1 || promoted[w.trial.SleeveID] == nil {
		t.Fatal(promoted, err)
	}
	if s := TrialStandings(w.b)[w.trial.SleeveID]; s.Status != "passed" || s.Promotion != "promoted" || s.ProgrammeTotal != 3 || s.CriticalT != a.CriticalT || s.NetReturn != a.NetReturn || s.BenchmarkReturn != a.BenchmarkReturn {
		t.Fatal(s)
	}

	// The next cycle sizes the promoted sleeve from the qualified share: one
	// qualified sleeve takes its 20% cap of the balance, not 1%.
	var posts int
	out := w.promotedCycle(w.d.OutcomeDeadline.Add(24*time.Hour), &posts)
	if len(out.Plan.Rebalance.Sleeves) != 1 || out.Plan.Rebalance.Sleeves[0].Stage != "qualified" || out.Plan.Rebalance.Sleeves[0].ModelDriven || out.Plan.Benchmark == nil {
		t.Fatal(out.Plan.Rebalance.Sleeves, out.Plan.Benchmark != nil)
	}
	// Sizing reads the lower of the balance reading and the ledger, which
	// the window's fees and cost penalties left a little under 100,000.
	budget, _ := new(big.Rat).SetString(out.Distribution.Sleeves[0].Budget)
	if len(out.Distribution.Sleeves) != 1 || budget == nil || budget.Cmp(big.NewRat(19900, 1)) < 0 || budget.Cmp(big.NewRat(20000, 1)) > 0 || posts != 1 {
		t.Fatal(out.Distribution.Sleeves, posts)
	}

	// A promoted sleeve no longer takes a running trial's place.
	run, _, err := AdmitForwardTrials(ctx, w.m, "trial-book", w.d.OutcomeDeadline.Add(72*time.Hour), strings.Repeat("c", 64), func() time.Time { return w.d.OutcomeDeadline.Add(48 * time.Hour) })
	if err != nil || run.Running != 0 {
		t.Fatal(run.Running, err)
	}
	active, _ := account.ActiveSleeves(w.b)
	if !active[w.trial.SleeveID] {
		t.Fatal("the promoted sleeve should hold its open order")
	}

	// The overseer covers the promoted sleeve. Its frozen comparison is the
	// forward window, and a large loss demotes it, which ends the promotion.
	execution := w.d.OutcomeDeadline.Add(24*time.Hour + time.Second)
	var order account.BookOrder
	for _, e := range w.b.Events {
		if e.Kind == "portfolio_reserve" && e.Order != nil && e.At.After(w.d.OutcomeDeadline) {
			order = *e.Order
		}
	}
	w.venue.fill(t, order.ID, "promoted-fill", order.Quantity, "100", "0", execution.Add(2*time.Second), true)
	if _, err = (cappedbook.Client{Store: w.m, Broker: w.venue, BookID: "trial-book"}).SyncState(ctx, execution.Add(3*time.Second), map[string]string{"LEE": "100"}); err != nil {
		t.Fatal(err)
	}
	w.reload()
	if !SizedQualified(w.b, w.trial.SleeveID) {
		t.Fatal("the qualified cycle did not size the sleeve as qualified")
	}
	decl := TrialReviewDeclaration(w.trial, a)
	if len(decl.Backtest) != 130 || decl.BacktestSourceSHA256 != a.SHA256 || decl.BacktestUnavailable != "" || decl.Benchmark != "spy" {
		t.Fatal(len(decl.Backtest), decl.BacktestSourceSHA256, decl.BacktestUnavailable)
	}
	w.apply(account.BookCommand{ID: "review-declare-" + decl.ID, Kind: "review_declare", At: execution.Add(10 * time.Second), ReviewDeclaration: &decl})
	if !ReviewDeclared(w.b, w.trial.SleeveID) {
		t.Fatal("review comparison not frozen")
	}
	spy := trialTestBars("SPY", trialTestCalendar(t, execution, 40).Sessions[:40])
	reviews := StrategyReviewService{Store: w.m}
	review := func(at time.Time, price string) account.StrategyReview {
		t.Helper()
		quote := func(symbol, price string) account.IncubationQuote {
			return account.IncubationQuote{Symbol: symbol, Bid: price, Ask: price, BidQuantity: "100", AskQuantity: "100", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: at.Add(-time.Second), ReceivedAt: at.Add(-time.Second)}
		}
		in, _, err := TrialReview(w.trial.SleeveID, "SPY", map[string]account.IncubationQuote{"LEE": quote("LEE", price), "SPY": quote("SPY", "400")}, spy, nil, LastReview(w.b, w.trial.SleeveID), at)
		if err != nil {
			t.Fatal(err)
		}
		r, err := reviews.Review(ctx, "trial-book", TrialReviewID(w.trial.SleeveID, at), in)
		if err != nil {
			t.Fatal(err)
		}
		w.reload()
		return r
	}
	first := review(execution.Add(time.Minute), "100")
	if !slices.Contains(first.Reasons, "initial_attribution_baseline") || first.BacktestMean == "" || first.Budget == "" {
		t.Fatal(first.Action, first.Reasons, first.BacktestMean, first.Budget)
	}
	second := review(execution.Add(24*time.Hour), "1")
	if second.Action != "demote" && second.Action != "retire" || second.BenchmarkReturn != "0.000000000000" {
		t.Fatal(second.Action, second.Reasons, second.Drawdown, second.BenchmarkReturn)
	}
	if promoted, _ = PromotedSleeves(w.b); len(promoted) != 0 {
		t.Fatal("a demoted sleeve stays promoted")
	}
	if s := TrialStandings(w.b)[w.trial.SleeveID]; s.Promotion != "demoted" && s.Promotion != "retired" || s.Review == "" {
		t.Fatal(s)
	}
	if !account.ReviewExitRequired(w.b, w.trial.SleeveID, w.trial.StrategyID, execution.Add(25*time.Hour)) {
		t.Fatal("a demoted sleeve must exit")
	}
}

// The same window on PostgreSQL: the outcome row, the programme read inside
// the assessment's transaction, and the grant's recheck when the qualified
// plan is retained.
func TestPostgresContractsForwardTrialPassPromotesToAQualifiedSleeve(t *testing.T) {
	TestForwardTrialPassPromotesToAQualifiedSleeve(t)
}

// A window that never trades is a result once it has its sessions: the rule
// had every chance. One that has too few sessions is an operational abort.
func TestForwardTrialWithoutTradesFails(t *testing.T) {
	w := newTrialWindow(t)
	w.collect(130, nil)
	a := w.assess(w.d.OutcomeDeadline)
	if a.Status != "failed" || a.Reason != "no_forward_trades" || a.QualificationCredit || a.Sessions != 130 || a.ProgrammeTotal != 3 {
		t.Fatal(a.Status, a.Reason, a.Sessions, a.ProgrammeTotal)
	}
	outcomes, err := w.m.ForwardTrialOutcomes(context.Background())
	if err != nil || len(outcomes) != 1 || outcomes[0].Status != "failed" || outcomes[0].TrialID != w.trial.ID {
		t.Fatal(outcomes, err)
	}
	if promoted, _ := PromotedSleeves(w.b); len(promoted) != 0 {
		t.Fatal("a failed trial was promoted")
	}

	short := newTrialWindow(t)
	short.collect(20, map[int]string{3: "104", 8: "104"})
	if a = short.assess(short.d.OutcomeDeadline); a.Status != "aborted_operational" || a.Reason != "too_few_forward_sessions" {
		t.Fatal(a.Status, a.Reason)
	}
}

// Losing trades fail the trial with its reason kept for the feedback step.
func TestForwardTrialLossFails(t *testing.T) {
	w := newTrialWindow(t)
	exits := map[int]string{}
	for day := 3; day < 100; day += 7 {
		exits[day] = "97"
	}
	w.collect(130, exits)
	a := w.assess(w.d.OutcomeDeadline)
	if a.Status != "failed" || a.Reason != "net_forward_alpha_not_above_zero" {
		t.Fatal(a.Status, a.Reason)
	}
	roster, _ := account.PortfolioRoster(w.b)
	if roster[w.trial.SleeveID].Stage == "qualified" {
		t.Fatal("a failed trial was promoted")
	}
}

func TestTrialRiskHasAFloor(t *testing.T) {
	if TrialRisk(&forward.Assessment{Volatility: "0.000001"}) != MinTrialRisk || TrialRisk(nil) != MinTrialRisk || TrialRisk(&forward.Assessment{Volatility: "0.020000000000"}) != "0.020000000000" {
		t.Fatal("risk floor")
	}
}

func TestDueTrialAssessmentsSkipsConcludedTrials(t *testing.T) {
	at := time.Date(2027, 10, 1, 15, 0, 0, 0, time.UTC)
	trials := []forwardtrial.Trial{
		{ID: "ft-a", BookID: "book", OutcomeDeadline: at.Add(-time.Hour)},
		{ID: "ft-b", BookID: "book", OutcomeDeadline: at.Add(time.Hour)},
		{ID: "ft-c", BookID: "book", OutcomeDeadline: at.Add(-2 * time.Hour)},
		{ID: "ft-d", BookID: "other", OutcomeDeadline: at.Add(-time.Hour)},
	}
	due := DueTrialAssessments(trials, []forwardtrial.Outcome{{TrialID: "ft-a"}}, "book", at)
	if len(due) != 1 || due[0].ID != "ft-c" {
		t.Fatal(due)
	}
}

// trade records one day's cycle that targets weights over the trial's stocks,
// all at one price, and when rebalance is set, fills every order it sizes.
func (w *trialWindow) trade(day int, price string, weights map[string]string, rebalance bool) {
	w.t.Helper()
	when := w.d.WindowStart.AddDate(0, 0, day)
	at := when.Add(time.Second)
	mid, _ := new(big.Rat).SetString(price)
	off := func(n int64) string { return new(big.Rat).Add(mid, big.NewRat(n, 100)).FloatString(2) }
	target := allocation.TargetDecision{}
	limits, fees, marks, quotes := map[string]string{}, map[string]string{}, map[string]string{}, map[string]account.IncubationQuote{}
	for _, symbol := range w.trial.Symbols {
		limits[symbol], fees[symbol], marks[symbol] = off(-100), "1", price
		if weight := weights[symbol]; weight != "" {
			target.Targets = append(target.Targets, allocation.WeightTarget{Asset: symbol, Weight: weight})
			limits[symbol] = off(100)
		}
		quotes[symbol] = account.IncubationQuote{Symbol: symbol, Bid: off(-1), Ask: off(1), BidQuantity: "100", AskQuantity: "100", SourceSHA256: workerplan.Hash(fmt.Sprint(day, symbol)), EvidenceClass: "prospective_market_unqualified", OccurredAt: at, ReceivedAt: at}
	}
	bench, err := admit.Benchmark()
	if err != nil {
		w.t.Fatal(err)
	}
	obs, err := NewBenchmarkObservation(bench.StrategyID, "1.2", "contract fixture", at, at)
	if err != nil {
		w.t.Fatal(err)
	}
	reading, err := allocation.NewAccountBalance("paper-fixture", "100000", strings.Repeat("f", 64), when.Add(-time.Second), when.Add(-time.Second))
	if err != nil {
		w.t.Fatal(err)
	}
	cost, err := executioncost.FromDeclaration(w.g.Declaration.BaseCost, true)
	if err != nil {
		w.t.Fatal(err)
	}
	plan := account.IncubationPlan{
		Benchmark: &obs, ForwardDeclarations: map[string]string{w.d.SleeveID: w.d.ID}, InputSHA256: strings.Repeat("c", 64), DecidedAt: when,
		Costs:     map[string]executioncost.Model{w.d.SleeveID: cost},
		Decisions: []account.IncubationDecision{{SleeveID: w.d.SleeveID, StrategyID: w.d.StrategyID}},
		Rebalance: allocation.RebalanceRequest{ID: fmt.Sprintf("trial-%d-allocation", day), At: at, Balance: &reading,
			Sleeves: []allocation.Sleeve{{ID: w.d.SleeveID, StrategyID: w.d.StrategyID, GateID: w.d.GateID, Stage: "forward_only", ModelDriven: true, Risk: "1", Minimum: w.g.Decision.Minimum}},
			Targets: []allocation.SleeveTarget{{SleeveID: w.d.SleeveID, Decision: target}}, Limits: limits, Fees: fees},
		Quotes: quotes,
	}
	id := fmt.Sprintf("trial-%d", day)
	w.apply(account.BookCommand{ID: id, Kind: "incubation_plan", At: at, Incubation: &plan})
	if !rebalance {
		return
	}
	w.apply(account.BookCommand{ID: plan.Rebalance.ID, Kind: "rebalance", At: at, Rebalance: &plan.Rebalance, Marks: marks})
	snap, err := account.SnapshotCapped(w.b, marks, at)
	if err != nil || len(snap.Distribution.Orders) == 0 {
		w.t.Fatal(day, snap.Distribution, err)
	}
	for i, o := range snap.Distribution.Orders {
		oid := fmt.Sprintf("%s-%d", id, i)
		order := account.BookOrder{ID: o.ID, Symbol: o.Symbol, Quantity: o.Quantity, Limit: o.Limit, Side: o.Side, Fee: o.Fee, At: o.At, AllocationID: o.AllocationID, SleeveID: o.SleeveID, StrategyID: o.StrategyID, ReduceOnly: o.ReduceOnly}
		w.apply(account.BookCommand{ID: oid + "-reserve", Kind: "portfolio_reserve", At: o.At, Order: &order, Marks: marks})
		w.apply(account.BookCommand{ID: oid + "-bind", Kind: "bind", At: o.At, OrderID: o.ID, VenueOrderID: oid + "-venue"})
		f := account.BookFill{ID: oid + "-fill", OrderID: o.ID, VenueOrderID: oid + "-venue", Symbol: o.Symbol, Quantity: o.Quantity, Price: price, Fee: "0.001", Side: o.Side, At: o.At.Add(time.Second)}
		sum := sha256.Sum256(venueFill(w.t, f))
		f.SourceSHA256 = hex.EncodeToString(sum[:])
		model, err := account.ModelIncubationFill(w.b, f)
		if err != nil {
			w.t.Fatal(day, err)
		}
		w.apply(account.BookCommand{ID: f.ID, Kind: "fill", At: f.At, Fill: &f, ModelFill: model, Marks: marks})
	}
}

// A trial's decisions are the days its rule bought a stock it did not hold.
// A rule that buys once and holds to the end made one decision, and fails.
func TestForwardTrialBoughtOnceAndHeldMakesOneDecision(t *testing.T) {
	w := newTrialWindow(t)
	for day := range 130 {
		price := new(big.Rat).Add(big.NewRat(100, 1), big.NewRat(int64(day), 10)).FloatString(2)
		w.cycle(day, price, "1.2", day < 120)
	}
	a := w.assess(w.d.OutcomeDeadline)
	if a.Status != "failed" || a.Reason != "too_few_forward_trades" || a.IndependentDecisions != 1 {
		t.Fatal(a.Status, a.Reason, a.IndependentDecisions)
	}
}

// A rule that swaps one stock for another while it still holds the first
// never goes to cash, and still made two decisions.
func TestForwardTrialSwapWithoutGoingToCashMakesTwoDecisions(t *testing.T) {
	w := newTrialWindow(t)
	for _, trial := range w.trials {
		if len(trial.Symbols) == 2 {
			w.trial = trial
		}
	}
	rec, err := w.m.ForwardDeclaration(context.Background(), w.trial.DeclarationID)
	if err != nil {
		t.Fatal(err)
	}
	w.d = rec.Declaration
	if w.g, err = w.m.StrategyGate(context.Background(), w.trial.GateID); err != nil {
		t.Fatal(err)
	}
	first, second := w.trial.Symbols[0], w.trial.Symbols[1]
	weights := map[string]string{}
	for day := range 130 {
		change := true
		switch day {
		case 0:
			weights = map[string]string{first: "0.5"}
		case 5:
			weights = map[string]string{first: "0.5", second: "0.5"}
		case 10:
			weights = map[string]string{second: "0.5"}
		case 20:
			weights = map[string]string{}
		default:
			change = false
		}
		w.trade(day, "100", weights, change)
	}
	a := w.assess(w.d.OutcomeDeadline)
	if a.IndependentDecisions != 2 || a.Reason == "too_few_forward_trades" {
		t.Fatal(a.Status, a.Reason, a.IndependentDecisions)
	}
}
