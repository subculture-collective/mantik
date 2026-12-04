package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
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

// GateReferences builds the cash and close-to-close benchmark returns on the
// declared bars. The first session's return is zero. With rates, each later
// session's cash return is the accrual the engine credits to idle cash, from
// the rate known at the previous session's decision time. Without rates it is
// the zero-rate scenario, kept only for synthetic accounting fixtures.
func GateReferences(bars []marketdata.AdjustedBar, benchmark, digest string, rates *marketdata.CashRates) (cash, spy strategygate.Reference, err error) {
	cash = strategygate.Reference{Name: "zero-rate-cash-scenario", DataSHA256: digest}
	spy = strategygate.Reference{Name: benchmark, DataSHA256: digest}
	accrued := make([]*big.Rat, len(bars))
	if rates != nil {
		cash.Name = "dated-" + rates.Series + "-cash"
		dates := make([]string, len(bars))
		for i, b := range bars {
			dates[i] = b.Date
		}
		if accrued, err = rates.SessionReturns(dates, engine.DecisionClock); err != nil {
			return cash, spy, err
		}
	}
	for i, b := range bars {
		c := "0"
		if accrued[i] != nil && accrued[i].Sign() != 0 {
			c = accrued[i].FloatString(12)
		}
		cash.Returns = append(cash.Returns, strategygate.ReferenceReturn{Date: b.Date, Return: c})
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
// Rates, when set, pays idle cash the same accrual as the cash reference.
func RunGateTrials(ctx context.Context, store GateStore, d strategygate.Declaration, src strategy.BarSource, rates *marketdata.CashRates, candidates []Candidate, evidenceClass string) (Experiment, error) {
	var base, stress engine.CostModel
	if json.Unmarshal(d.BaseCost, &base) != nil || json.Unmarshal(d.StressCost, &stress) != nil {
		return Experiment{}, strategygate.ErrInvalid
	}
	assets := slices.Clone(d.Assets)
	slices.Sort(assets)
	cfg := engine.Config{Source: src, Assets: assets, InitialCash: d.Balance, Account: account.Type(d.Account), Cost: base, Unlevered: d.Unlevered, CashRates: rates}
	return WalkForward(ctx, store, cfg, d.Calendar, Design{d.Train, d.Test, d.Purge, d.Embargo}, stress, candidates, engine.Trial{ID: d.ExperimentID, Family: d.Family, DataSHA256: d.DataSHA256, EvidenceClass: evidenceClass})
}

// WalkForwardGate is a reviewed gate declaration over retained backfill bars.
// Coverage, availability and corporate actions are not inputs: they are
// computed from the retained bars and provider pages.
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
	Calendar        []string  `json:"calendar"`
	// DailyReturnBound is the largest one-day return magnitude a trial may
	// record before it fails the integrity check, for example "0.25".
	DailyReturnBound string                 `json:"daily_return_bound"`
	Train            int                    `json:"train"`
	Test             int                    `json:"test"`
	Purge            int                    `json:"purge"`
	Embargo          int                    `json:"embargo"`
	BaseCost         engine.CostModel       `json:"base_cost"`
	StressCost       engine.CostModel       `json:"stress_cost"`
	Candidates       []WalkForwardCandidate `json:"candidates"`
	// Policy is backtest-gate-v1 (the default when empty) or backtest-gate-v2.
	Policy string `json:"policy,omitempty"`
	// CashSeries names the retained cash-rate series, such as DTB3, read at
	// AsOf under its reviewed rule.
	CashSeries string `json:"cash_series"`
}

// WalkForwardCandidate is exactly one library or expression recipe.
type WalkForwardCandidate struct {
	Name       string                   `json:"name"`
	Library    *library.Config          `json:"library,omitempty"`
	Expression *strategyspec.Definition `json:"expression,omitempty"`
	Minimum    TradeabilityPlan         `json:"minimum"`
}

// GateEvidence is the computed source review recorded beside the declaration.
// Measurement is also frozen in the declaration.
type GateEvidence struct {
	PublicationRule string                   `json:"publication_rule"`
	AsOf            time.Time                `json:"as_of"`
	DataSHA256      string                   `json:"data_sha256"`
	Coverage        marketdata.Coverage      `json:"coverage"`
	RuleClocks      int                      `json:"rule_clocks"`
	ReceiptClocks   int                      `json:"receipt_clocks"`
	Measurement     strategygate.Measurement `json:"measurement"`
	CashSeries      string                   `json:"cash_series"`
	CashRule        string                   `json:"cash_rule"`
	CashRates       int                      `json:"cash_rates"`
	CashRuleClocks  int                      `json:"cash_rule_clocks"`
}

// PreparedGate is ready for DeclareGate and RunGateTrials.
type PreparedGate struct {
	Declaration strategygate.Declaration
	Candidates  []Candidate
	Source      GateSource
	Cash        marketdata.CashRates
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

// cashLead is how far before the first session a gate keeps cash rates: the
// first accrual reads the rate known at the first session's decision time.
const cashLead = 31

// PrepareWalkForwardGate checks bar coverage on the retained bars read at
// AsOf, takes the corporate actions from the retained provider pages read at
// AsOf (GateActions), applies the publication rules to the bars and the cash
// rates, runs the benchmark self-check (TrackBenchmark) and builds the
// declaration. It refuses rather than declaring when any computed check fails,
// so nothing is registered. The retained rows are not changed; the rules
// produce labeled derived views.
func PrepareWalkForwardGate(ctx context.Context, g WalkForwardGate, retained map[string][]storage.DailyBar, pages []alpacarecord.CorporateActionSnapshot, rates []storage.CashRate) (PreparedGate, error) {
	var out PreparedGate
	if g.AsOf.IsZero() || g.AsOf.After(time.Now()) || g.BenchmarkAsset == "" || len(g.Calendar) == 0 || len(g.Candidates) < 3 || g.DailyReturnBound == "" {
		return out, errors.New("walk-forward gate requires a past read clock, benchmark asset, calendar, daily return bound, base and two neighbours")
	}
	if _, err := marketdata.PublicationClock(g.PublicationRule, g.Calendar[0]); err != nil {
		return out, err
	}
	cashRule, ok := marketdata.FREDSeries[g.CashSeries]
	if !ok {
		return out, errors.New("walk-forward gate requires a retained cash-rate series with a reviewed rule")
	}
	first, last := g.Calendar[0], g.Calendar[len(g.Calendar)-1]
	start, _ := time.Parse(time.DateOnly, first)
	lead := start.AddDate(0, 0, -cashLead).Format(time.DateOnly)
	window := []storage.CashRate{}
	for _, r := range rates {
		if r.Date >= lead && r.Date <= last {
			window = append(window, r)
		}
	}
	cash, cashFromRule, err := marketdata.ApplyCashRateRule(cashRule, g.CashSeries, window)
	if err != nil {
		return out, err
	}
	out.Cash = cash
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
	symbols := map[string][]string{}
	for asset, bars := range inRange {
		for _, b := range bars {
			if !slices.Contains(symbols[asset], b.Symbol) {
				symbols[asset] = append(symbols[asset], b.Symbol)
			}
		}
	}
	actions, actionCoverage, err := GateActions(g.Calendar, symbols, pages, g.AsOf)
	if err != nil {
		return out, err
	}
	if !actionCoverage.Complete {
		return out, actionCoverageError(actionCoverage)
	}
	raw, err := json.Marshal(struct {
		Rule     string
		AsOf     time.Time
		Calendar []string
		Bars     map[string][]storage.DailyBar
		Actions  map[string][]marketdata.CorporateAction
		Cash     marketdata.CashRates
	}{g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, actions, out.Cash})
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	out.Evidence = GateEvidence{PublicationRule: g.PublicationRule, AsOf: g.AsOf.UTC(), DataSHA256: digest, Coverage: coverage, Measurement: strategygate.Measurement{Actions: actionCoverage}, CashSeries: g.CashSeries, CashRule: cashRule, CashRates: len(out.Cash.Rates), CashRuleClocks: cashFromRule}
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
	cashRef, spy, err := GateReferences(out.Source.Series[g.BenchmarkAsset], "retained-"+out.Source.Symbols[g.BenchmarkAsset]+"-adjusted-close", digest, &out.Cash)
	if err != nil {
		return out, err
	}
	tracking, err := TrackBenchmark(ctx, out.Source, g.BenchmarkAsset, g.Calendar, g.Balance, account.Type(g.Account), g.BaseCost, spy)
	if err != nil {
		return out, err
	}
	out.Evidence.Measurement.Benchmark = tracking
	if !tracking.Passed {
		return out, fmt.Errorf("benchmark self-check failed: buy-and-hold of %s grew %s against reference %s from %s to %s; gap %s exceeds cost share %s plus slack %s", tracking.Asset, tracking.RunGrowth, tracking.ReferenceGrowth, tracking.From, tracking.To, tracking.Gap, tracking.CostShare, tracking.Slack)
	}
	measurement := out.Evidence.Measurement
	baseCost, err := json.Marshal(g.BaseCost)
	if err != nil {
		return out, err
	}
	stressCost, err := json.Marshal(g.StressCost)
	if err != nil {
		return out, err
	}
	d := strategygate.Declaration{SettlementCalendar: "us-equity-t1-v1", EngineVersion: engine.Version, Account: g.Account, BaseCost: baseCost, StressCost: stressCost, Unlevered: g.Unlevered, Assets: slices.Sorted(slices.Values(g.Assets)), ID: g.ID, Family: g.Family, ExperimentID: g.ExperimentID, BaseCandidate: g.BaseCandidate, Balance: g.Balance, Policy: walkForwardPolicy(g.Policy), Benchmark: g.Benchmark, Calendar: slices.Clone(g.Calendar), Train: g.Train, Test: g.Test, Purge: g.Purge, Embargo: g.Embargo, Cash: cashRef, SPY: spy, DataSHA256: digest, PublicationRule: g.PublicationRule, Coverage: coverage.Bars == coverage.Sessions*coverage.Assets && actionCoverage.Complete, Availability: true, DailyReturnBound: g.DailyReturnBound, Measurement: &measurement}
	for _, c := range g.Candidates {
		if (c.Library == nil) == (c.Expression == nil) {
			return out, fmt.Errorf("candidate %s needs exactly one library or expression recipe", c.Name)
		}
		var newStrategy func() (strategy.Strategy, error)
		if c.Library != nil {
			cfg := *c.Library
			newStrategy = func() (strategy.Strategy, error) { return library.New(cfg) }
		} else {
			// The work budget follows the declared universe, not the maximum.
			def, n := *c.Expression, len(g.Assets)
			newStrategy = func() (strategy.Strategy, error) { return strategyspec.CompileFor(def, n) }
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
	out.Declaration = d
	return out, nil
}

// actionCoverageError names the first uncovered session or refused record of
// each incomplete asset.
func actionCoverageError(c strategygate.ActionCoverage) error {
	problems := []string{}
	for _, a := range c.Assets {
		if len(a.Uncovered) > 0 {
			problems = append(problems, fmt.Sprintf("%s has no complete retained action page for %s", a.Asset, a.Uncovered[0]))
		}
		for _, r := range a.Refused {
			problems = append(problems, fmt.Sprintf("%s action %s (%s, ex-date %s) refused: %s", a.Asset, r.SourceID, r.Kind, r.ExDate, r.Reason))
		}
	}
	return fmt.Errorf("action coverage incomplete: %s", strings.Join(problems[:min(len(problems), 10)], "; "))
}
