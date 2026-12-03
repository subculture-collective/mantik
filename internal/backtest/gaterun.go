package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// GateSource serves retained adjusted bars by their availability clocks. Bars
// are adjusted once, with the actions known at the declared read clock; within
// any visible history that changes price levels, not returns. Membership is the
// declared assets with a completed bar before the read; it is not a historical
// tradability record.
type GateSource struct {
	Series map[string][]marketdata.AdjustedBar
	// Applied holds each asset's actions as adjusted at the declaration clock.
	// The engine marks holdings at raw prices, so it needs them to split held
	// shares and credit dividends.
	Applied   map[string][]marketdata.CorporateAction
	Symbols   map[string]string
	Members   []string
	Reference time.Time
}

func (s GateSource) AdjustedBars(_ context.Context, asset string, at time.Time) (marketdata.Series, error) {
	bars, ok := s.Series[asset]
	if !ok {
		return marketdata.Series{}, errors.New("gate source has no bars for asset")
	}
	out := marketdata.Series{AssetID: asset, AsOf: at, Bars: []marketdata.AdjustedBar{}, Applied: []marketdata.CorporateAction{}}
	for _, b := range bars {
		if !b.Raw.AvailableAt.After(at) {
			out.Bars = append(out.Bars, b)
		}
	}
	// As in marketdata.Adjust, a read lists only the actions known at its clock
	// whose ex-date has arrived in New York.
	today := at.In(gateZone).Format(time.DateOnly)
	for _, c := range s.Applied[asset] {
		if !c.KnownAt.After(at) && c.ExDate <= today {
			out.Applied = append(out.Applied, c)
		}
	}
	return out, nil
}

var gateZone = func() *time.Location {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return zone
}()

// add stores one asset's series adjusted at the declaration clock.
func (s *GateSource) add(symbol string, series marketdata.Series) {
	s.Series[series.AssetID] = series.Bars
	s.Applied[series.AssetID] = series.Applied
	s.Symbols[series.AssetID] = symbol
}

func (s GateSource) StockUniverse(_ context.Context, at time.Time) (marketdata.UniverseReport, error) {
	u := marketdata.UniverseReport{AsOf: at, ReferenceObservedAt: s.Reference, PossiblySurvivorBiased: true, Members: []marketdata.UniverseMember{}}
	for _, asset := range s.Members {
		bars := s.Series[asset]
		for i := len(bars) - 1; i >= 0; i-- {
			b := bars[i]
			if b.Raw.AvailableAt.Before(at) && b.Date < at.Format(time.DateOnly) {
				u.Members = append(u.Members, marketdata.UniverseMember{AssetID: asset, Symbol: s.Symbols[asset], LastSession: b.Date, Close: b.Close, Sessions: i + 1})
				break
			}
		}
	}
	return u, nil
}

// GateReferences builds the zero-rate cash scenario and the close-to-close
// benchmark returns on the declared bars. The first session's return is zero.
func GateReferences(bars []marketdata.AdjustedBar, benchmark, digest string) (cash, spy strategygate.Reference, err error) {
	cash = strategygate.Reference{Name: "zero-rate-cash-scenario", DataSHA256: digest}
	spy = strategygate.Reference{Name: benchmark, DataSHA256: digest}
	for i, b := range bars {
		cash.Returns = append(cash.Returns, strategygate.ReferenceReturn{Date: b.Date, Return: "0"})
		ret := "0"
		if i > 0 {
			var now, before float64
			if _, err = fmt.Sscan(b.Close, &now); err != nil {
				return cash, spy, err
			}
			if _, err = fmt.Sscan(bars[i-1].Close, &before); err != nil {
				return cash, spy, err
			}
			ret = fmt.Sprintf("%.12f", now/before-1)
		}
		spy.Returns = append(spy.Returns, strategygate.ReferenceReturn{Date: b.Date, Return: ret})
	}
	return cash, spy, nil
}

// GateCandidate binds one compiled strategy factory to its frozen minimum plan.
// The plan's StrategyID is filled from the compiled strategy when empty.
func GateCandidate(name string, newStrategy func() (strategy.Strategy, error), plan TradeabilityPlan) (Candidate, strategygate.Variant, error) {
	s, err := newStrategy()
	if err != nil {
		return Candidate{}, strategygate.Variant{}, err
	}
	sid, err := s.Spec().ID()
	if err != nil {
		return Candidate{}, strategygate.Variant{}, err
	}
	if plan.StrategyID == "" {
		plan.StrategyID = sid
	}
	if plan.StrategyID != sid {
		return Candidate{}, strategygate.Variant{}, fmt.Errorf("candidate %s minimum plan names another strategy", name)
	}
	spec, err := json.Marshal(s.Spec())
	if err != nil {
		return Candidate{}, strategygate.Variant{}, err
	}
	frozen, err := json.Marshal(plan)
	if err != nil {
		return Candidate{}, strategygate.Variant{}, err
	}
	return Candidate{Name: name, Spec: s.Spec(), Minimum: &plan, New: newStrategy}, strategygate.Variant{Name: name, Spec: spec, Minimum: frozen}, nil
}

// RunGateTrials registers every walk-forward attempt of an already declared
// gate in its family, using the declaration's assets, capital and costs. Failed
// attempts stay retained for EvaluateGate to report.
func RunGateTrials(ctx context.Context, store GateStore, d strategygate.Declaration, src strategy.BarSource, candidates []Candidate, evidenceClass string) (Experiment, error) {
	var base, stress engine.CostModel
	if json.Unmarshal(d.BaseCost, &base) != nil || json.Unmarshal(d.StressCost, &stress) != nil {
		return Experiment{}, strategygate.ErrInvalid
	}
	assets := slices.Clone(d.Assets)
	slices.Sort(assets)
	cfg := engine.Config{Source: src, Assets: assets, InitialCash: d.Balance, Account: account.Type(d.Account), Cost: base, Unlevered: d.Unlevered}
	return WalkForward(ctx, store, cfg, d.Calendar, Design{d.Train, d.Test, d.Purge, d.Embargo}, stress, candidates, engine.Trial{ID: d.ExperimentID, Family: d.Family, DataSHA256: d.DataSHA256, EvidenceClass: evidenceClass})
}

// WalkForwardGate is a reviewed gate declaration over retained backfill bars.
// Coverage and availability are not inputs: they are computed from the bars
// and from the retained corporate-action responses.
type WalkForwardGate struct {
	ID              string    `json:"id"`
	Family          string    `json:"family"`
	ExperimentID    string    `json:"experiment_id"`
	BaseCandidate   string    `json:"base_candidate"`
	Account         string    `json:"account"`
	Balance         string    `json:"balance"`
	Benchmark       string    `json:"benchmark"`
	BenchmarkAsset  string    `json:"benchmark_asset"`
	Unlevered       bool      `json:"unlevered"`
	Assets          []string  `json:"assets"`
	AsOf            time.Time `json:"as_of"`
	PublicationRule string    `json:"publication_rule"`
	// ActionProcessLagDays bounds, in either direction, the distance between
	// an action's ex-date and the process date Alpaca filters by.
	ActionProcessLagDays int `json:"action_process_lag_days"`
	// ActionExclusions are owner-reviewed provider records to leave out, each
	// with its reason.
	ActionExclusions []marketdata.ActionExclusion `json:"action_exclusions,omitempty"`
	// MaxDailyReturn bounds every trial's one-day return as an integrity check.
	MaxDailyReturn string                 `json:"max_daily_return"`
	Calendar       []string               `json:"calendar"`
	Train          int                    `json:"train"`
	Test           int                    `json:"test"`
	Purge          int                    `json:"purge"`
	Embargo        int                    `json:"embargo"`
	BaseCost       engine.CostModel       `json:"base_cost"`
	StressCost     engine.CostModel       `json:"stress_cost"`
	Candidates     []WalkForwardCandidate `json:"candidates"`
	// Policy is backtest-gate-v1 (the default when empty) or backtest-gate-v2.
	Policy string `json:"policy,omitempty"`
}

// WalkForwardCandidate is exactly one library or expression recipe.
type WalkForwardCandidate struct {
	Name       string                   `json:"name"`
	Library    *library.Config          `json:"library,omitempty"`
	Expression *strategyspec.Definition `json:"expression,omitempty"`
	Minimum    TradeabilityPlan         `json:"minimum"`
}

// GateEvidence is the computed source review recorded beside the declaration.
type GateEvidence struct {
	PublicationRule string              `json:"publication_rule"`
	AsOf            time.Time           `json:"as_of"`
	DataSHA256      string              `json:"data_sha256"`
	Coverage        marketdata.Coverage `json:"coverage"`
	RuleClocks      int                 `json:"rule_clocks"`
	ReceiptClocks   int                 `json:"receipt_clocks"`
	// Actions is each gate asset's computed corporate-action coverage.
	Actions        []marketdata.ActionCoverage `json:"actions"`
	BenchmarkCheck BenchmarkCheck              `json:"benchmark_check"`
}

// PreparedGate is ready for DeclareGate and RunGateTrials.
type PreparedGate struct {
	Declaration strategygate.Declaration
	Candidates  []Candidate
	Source      GateSource
	Evidence    GateEvidence
}

// GateAssets lists every asset the gate reads: the declared assets and the
// benchmark asset, sorted and distinct.
func (g WalkForwardGate) GateAssets() []string {
	out := append(slices.Clone(g.Assets), g.BenchmarkAsset)
	slices.Sort(out)
	return slices.Compact(out)
}

// walkForwardPolicy keeps inputs without a policy on backtest-gate-v1.
func walkForwardPolicy(p string) string {
	if p == "" {
		return strategygate.PolicyV1
	}
	return p
}

// PrepareWalkForwardGate checks coverage on the retained bars read at AsOf and
// applies the publication rule. It derives every gate asset's splits and cash
// dividends from the retained Alpaca snapshots available at AsOf, with their
// computed coverage, and checks that the engine holding the benchmark asset
// tracks the benchmark reference. It refuses rather than declaring when any
// computed check fails, so nothing is registered. The retained bars are not
// changed; the rule produces a labeled derived view.
func PrepareWalkForwardGate(ctx context.Context, g WalkForwardGate, retained map[string][]storage.DailyBar, snapshots []alpacarecord.CorporateActionSnapshot) (PreparedGate, error) {
	var out PreparedGate
	if g.AsOf.IsZero() || g.AsOf.After(time.Now()) || g.BenchmarkAsset == "" || len(g.Calendar) == 0 || g.MaxDailyReturn == "" || len(g.Candidates) < 3 {
		return out, errors.New("walk-forward gate requires a past read clock, benchmark asset, calendar, one-day return bound, base and two neighbours")
	}
	if _, err := marketdata.PublicationClock(g.PublicationRule, g.Calendar[0]); err != nil {
		return out, err
	}
	first, last := g.Calendar[0], g.Calendar[len(g.Calendar)-1]
	inRange := map[string][]storage.DailyBar{}
	for _, asset := range g.GateAssets() {
		bars := []storage.DailyBar{}
		for _, b := range retained[asset] {
			if b.Date >= first && b.Date <= last {
				bars = append(bars, b)
			}
		}
		inRange[asset] = bars
	}
	coverage, err := marketdata.CheckCoverage(g.Calendar, g.GateAssets(), inRange)
	if err != nil {
		return out, err
	}
	// Actions come from retained provider responses, never from the input.
	actions := map[string][]marketdata.CorporateAction{}
	covered, problems := true, []string{}
	evidence := []marketdata.ActionCoverage{}
	excluded := []strategygate.ExcludedAction{}
	for _, asset := range g.GateAssets() {
		symbol := inRange[asset][0].Symbol
		for _, b := range inRange[asset] {
			if b.Symbol != symbol {
				return out, fmt.Errorf("asset %s trades as %s and %s within the calendar; action coverage needs one ticker", asset, symbol, b.Symbol)
			}
		}
		c, derived := marketdata.CalendarActions(asset, symbol, first, last, g.ActionProcessLagDays, g.AsOf, snapshots, g.ActionExclusions)
		covered = covered && c.Covered()
		for _, reason := range c.Reasons {
			problems = append(problems, symbol+" "+reason)
		}
		for _, x := range c.Excluded {
			excluded = append(excluded, strategygate.ExcludedAction{AssetID: x.AssetID, SourceID: x.SourceID, Reason: x.Reason})
		}
		evidence = append(evidence, c)
		actions[asset] = derived
	}
	for _, x := range g.ActionExclusions {
		if !slices.Contains(g.GateAssets(), x.AssetID) {
			covered, problems = false, append(problems, x.AssetID+" exclusion_for_undeclared_asset:"+x.SourceID)
		}
	}
	if !covered {
		return out, fmt.Errorf("corporate-action coverage failed with %d problems: %s", len(problems), strings.Join(problems[:min(len(problems), 10)], "; "))
	}
	raw, err := json.Marshal(struct {
		Rule           string
		AsOf           time.Time
		Calendar       []string
		Bars           map[string][]storage.DailyBar
		ActionCoverage string
		LagDays        int
		Actions        map[string][]marketdata.CorporateAction
		Excluded       []strategygate.ExcludedAction
	}{g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, marketdata.ActionCoverageMethod, g.ActionProcessLagDays, actions, excluded})
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	out.Evidence = GateEvidence{PublicationRule: g.PublicationRule, AsOf: g.AsOf.UTC(), DataSHA256: digest, Coverage: coverage, Actions: evidence}
	start, _ := time.Parse(time.DateOnly, first)
	out.Source = GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}, Members: slices.Sorted(slices.Values(g.Assets)), Reference: start.Add(-time.Hour)}
	for asset, bars := range inRange {
		derived, rewritten, err := marketdata.ApplyPublicationRule(g.PublicationRule, bars)
		if err != nil {
			return out, err
		}
		out.Evidence.RuleClocks += rewritten
		out.Evidence.ReceiptClocks += len(derived) - rewritten
		series, err := marketdata.Adjust(asset, derived, actions[asset], g.AsOf)
		if err != nil {
			return out, err
		}
		out.Source.add(bars[len(bars)-1].Symbol, series)
	}
	cash, spy, err := GateReferences(out.Source.Series[g.BenchmarkAsset], "retained-"+out.Source.Symbols[g.BenchmarkAsset]+"-adjusted-close", digest)
	if err != nil {
		return out, err
	}
	baseCost, err := json.Marshal(g.BaseCost)
	if err != nil {
		return out, err
	}
	stressCost, err := json.Marshal(g.StressCost)
	if err != nil {
		return out, err
	}
	d := strategygate.Declaration{SettlementCalendar: "us-equity-t1-v1", EngineVersion: engine.Version, Account: g.Account, BaseCost: baseCost, StressCost: stressCost, Unlevered: g.Unlevered, Assets: slices.Sorted(slices.Values(g.Assets)), ID: g.ID, Family: g.Family, ExperimentID: g.ExperimentID, BaseCandidate: g.BaseCandidate, Balance: g.Balance, Policy: walkForwardPolicy(g.Policy), Benchmark: g.Benchmark, Calendar: slices.Clone(g.Calendar), Train: g.Train, Test: g.Test, Purge: g.Purge, Embargo: g.Embargo, Cash: cash, SPY: spy, DataSHA256: digest, PublicationRule: g.PublicationRule, Coverage: covered, Availability: true, ActionCoverage: marketdata.ActionCoverageMethod, ExcludedActions: excluded, MaxDailyReturn: g.MaxDailyReturn}
	for _, c := range g.Candidates {
		if (c.Library == nil) == (c.Expression == nil) {
			return out, fmt.Errorf("candidate %s needs exactly one library or expression recipe", c.Name)
		}
		var newStrategy func() (strategy.Strategy, error)
		if c.Library != nil {
			cfg := *c.Library
			newStrategy = func() (strategy.Strategy, error) { return library.New(cfg) }
		} else {
			def := *c.Expression
			newStrategy = func() (strategy.Strategy, error) { return strategyspec.Compile(def) }
		}
		candidate, variant, err := GateCandidate(c.Name, newStrategy, c.Minimum)
		if err != nil {
			return out, err
		}
		if c.Name == g.BaseCandidate {
			d.Spec = variant.Spec
			if d.StrategyID, err = candidate.Spec.ID(); err != nil {
				return out, err
			}
		}
		out.Candidates = append(out.Candidates, candidate)
		d.Candidates = append(d.Candidates, variant)
	}
	if err = validateGateDeclaration(d); err != nil {
		return out, err
	}
	check, err := checkBenchmark(ctx, out.Source, g.BenchmarkAsset, spy, g.Account, g.Balance, g.BaseCost)
	out.Evidence.BenchmarkCheck = check
	if err != nil {
		return out, err
	}
	if !check.Passed {
		return out, fmt.Errorf("benchmark self-check failed: the engine holding %s differs from its reference by up to %s bps a session (on %s; tolerance %s) and %s bps over the calendar (tolerance %s)", out.Source.Symbols[g.BenchmarkAsset], check.MaxDailyGapBPS, check.MaxDailyGapDate, check.DailyToleranceBPS, check.TrackingBPS, check.TrackingToleranceBPS)
	}
	out.Declaration = d
	return out, nil
}

// BenchmarkCheckMethod runs the engine holding the benchmark asset and
// compares it with the benchmark reference series.
const BenchmarkCheckMethod = "engine-hold-vs-reference-v1"

// Self-check tolerances in basis points. After entry the engine stays fully
// invested, so a session's return can differ from the reference only by an
// unpaid dividend's receivable, the cost of reinvesting it and rounding. Over
// the calendar each dividend may add its pay-date reinvestment timing.
const (
	benchmarkDailyBPS    = 10
	benchmarkDividendBPS = 10
)

// BenchmarkCheck is the pre-declaration evidence that the engine's accounting
// of the benchmark asset, with its splits and dividends, tracks the reference.
type BenchmarkCheck struct {
	Method               string `json:"method"`
	EntryDate            string `json:"entry_date"`
	Sessions             int    `json:"sessions"`
	Dividends            int    `json:"dividends"`
	MaxDailyGapBPS       string `json:"max_daily_gap_bps"`
	MaxDailyGapDate      string `json:"max_daily_gap_date"`
	DailyToleranceBPS    string `json:"daily_tolerance_bps"`
	TrackingBPS          string `json:"tracking_bps"`
	TrackingToleranceBPS string `json:"tracking_tolerance_bps"`
	Passed               bool   `json:"passed"`
}

// benchmarkHold targets the whole book in one asset at every decision, so
// dividends are reinvested once paid.
type benchmarkHold struct{ asset string }

func (b benchmarkHold) Spec() strategy.Spec {
	return strategy.Spec{Name: "benchmark-self-check", Version: "1", Params: map[string]string{"asset": b.asset}, Data: []string{strategy.KindDailyBars}}
}
func (b benchmarkHold) Decide(strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{{Asset: b.asset, Weight: "1"}}}, nil
}

// checkBenchmark runs the engine, unlevered at the declared balance, account
// and base cost, holding the benchmark asset over the whole source calendar.
// The first decision fills at the next open; that entry session carries the
// overnight gap and the entry cost, so the comparison starts after it.
func checkBenchmark(ctx context.Context, src GateSource, asset string, ref strategygate.Reference, kind, balance string, cost engine.CostModel) (BenchmarkCheck, error) {
	out := BenchmarkCheck{Method: BenchmarkCheckMethod, DailyToleranceBPS: strconv.Itoa(benchmarkDailyBPS)}
	bars := src.Series[asset]
	if len(bars) < 3 {
		return out, errors.New("benchmark self-check needs at least three sessions")
	}
	first, _ := time.Parse(time.DateOnly, bars[0].Date)
	last, _ := time.Parse(time.DateOnly, bars[len(bars)-1].Date)
	r, err := engine.Run(ctx, engine.Config{Strategy: benchmarkHold{asset}, Source: src, Assets: []string{asset}, Start: first, End: time.Date(last.Year(), last.Month(), last.Day(), 23, 59, 0, 0, newYork).UTC(), InitialCash: balance, Account: account.Type(kind), Cost: cost, Unlevered: true})
	if err != nil {
		return out, fmt.Errorf("benchmark self-check run: %w", err)
	}
	reference := map[string]float64{}
	for _, x := range ref.Returns {
		v, err := strconv.ParseFloat(x.Return, 64)
		if err != nil {
			return out, fmt.Errorf("benchmark reference return on %s: %w", x.Date, err)
		}
		reference[x.Date] = v
	}
	entry := slices.IndexFunc(r.Days, func(d engine.Day) bool { return len(d.Positions) > 0 })
	if entry < 0 || entry+1 >= len(r.Days) {
		return out, errors.New("benchmark self-check never held the asset for a full session")
	}
	out.EntryDate = r.Days[entry].Date
	growth, referenceGrowth, worst := 1.0, 1.0, -1.0
	for _, day := range r.Days[entry+1:] {
		got, err := strconv.ParseFloat(day.Return, 64)
		want, ok := reference[day.Date]
		if err != nil || !ok {
			return out, fmt.Errorf("benchmark self-check has no comparable return on %s", day.Date)
		}
		growth *= 1 + got
		referenceGrowth *= 1 + want
		if gap := math.Abs(got-want) * 1e4; gap > worst {
			worst, out.MaxDailyGapDate = gap, day.Date
		}
		out.Sessions++
	}
	for _, a := range src.Applied[asset] {
		if a.Kind == "cash_dividend" && a.ExDate > out.EntryDate {
			out.Dividends++
		}
	}
	tracking := (growth/referenceGrowth - 1) * 1e4
	tolerance := float64(benchmarkDividendBPS * (1 + out.Dividends))
	bps := func(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }
	out.MaxDailyGapBPS, out.TrackingBPS, out.TrackingToleranceBPS = bps(worst), bps(tracking), bps(tolerance)
	out.Passed = worst <= benchmarkDailyBPS && math.Abs(tracking) <= tolerance
	return out, nil
}
