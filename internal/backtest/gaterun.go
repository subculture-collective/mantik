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
	// Macro holds each declared RTDSM series' vintages in vintage order, as
	// read at the declaration clock under marketdata.RTDSMMonthlyVintage.
	Macro map[string][]marketdata.RTDSMVintage
	// Cash is the gate's cash-rate series with its rule applied: the one the
	// engine pays on idle cash and the data digest covers.
	Cash marketdata.CashRates
	// Earnings is the gate input's retained scheduled earnings dates (#259),
	// known-at filtered per decision. Nil keeps every gate unchanged.
	Earnings []marketdata.EarningDate
}

// EarningsDates returns the gate's earnings dates for one asset known at the
// decision time.
func (s GateSource) EarningsDates(_ context.Context, asset string, at time.Time) ([]marketdata.EarningDate, error) {
	return marketdata.EarningsKnownAt(s.Earnings, asset, at), nil
}

// CashRates returns the gate's cash-rate series holding only the rates known
// at the decision time.
func (s GateSource) CashRates(_ context.Context, at time.Time) (marketdata.CashRates, error) {
	if s.Cash.Series == "" {
		return marketdata.CashRates{}, errors.New("gate source has no cash-rate series")
	}
	out := marketdata.CashRates{Series: s.Cash.Series, Rule: s.Cash.Rule, Rates: []marketdata.CashRate{}}
	for _, r := range s.Cash.Rates {
		if !r.KnownAt.After(at) {
			out.Rates = append(out.Rates, r)
		}
	}
	return out, nil
}

// MacroVintage returns the series' vintage known at the decision time under
// marketdata.RTDSMMonthlyVintage. It refuses when the gate did not read that
// vintage; it never serves an older one.
func (s GateSource) MacroVintage(_ context.Context, series string, at time.Time) (marketdata.RTDSMVintage, error) {
	want, err := marketdata.RTDSMVintageKnownAt(at)
	if err != nil {
		return marketdata.RTDSMVintage{}, err
	}
	for _, v := range s.Macro[series] {
		if v.Vintage == want {
			v.Observations = slices.Clone(v.Observations)
			return v, nil
		}
	}
	return marketdata.RTDSMVintage{}, fmt.Errorf("gate source has no %s vintage %s", series, want)
}

// RTDSMReader reads one retained RTDSM vintage as of a clock, such as the
// retained backfill store.
type RTDSMReader interface {
	RTDSMVintage(ctx context.Context, series, vintage string, asOf time.Time) ([]storage.RTDSMValue, error)
}

// gateMacroSeries lists the RTDSM series any candidate declares, sorted.
func gateMacroSeries(g WalkForwardGate) ([]string, error) {
	out := []string{}
	for _, c := range g.Candidates {
		if c.Expression == nil {
			continue
		}
		compiled, err := strategyspec.CompileFor(*c.Expression, max(1, len(g.Assets)))
		if err != nil {
			return nil, fmt.Errorf("candidate %s: %w", c.Name, err)
		}
		for series := range storage.RTDSMSeries {
			if kind, _ := strategy.KindRTDSM(series); slices.Contains(compiled.Spec().Data, kind) && !slices.Contains(out, series) {
				out = append(out, series)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// gateVintages reads, for each series, every vintage known at a decision
// clock from the first decision session to the last calendar session, as
// retained at asOf. It refuses a window whose first decision comes before the
// rule knows any vintage of a series, and any vintage not retained by asOf.
func gateVintages(ctx context.Context, rtdsm RTDSMReader, series []string, first, last string, asOf time.Time) (map[string][]marketdata.RTDSMVintage, []strategygate.MacroVintages, error) {
	if len(series) == 0 {
		return nil, nil, nil
	}
	if rtdsm == nil {
		return nil, nil, errors.New("candidates read RTDSM vintages, but the gate has no retained vintages")
	}
	from, errFrom := marketdata.RTDSMVintageKnownAt(engine.DecisionClock(first))
	to, errTo := marketdata.RTDSMVintageKnownAt(engine.DecisionClock(last))
	if err := errors.Join(errFrom, errTo); err != nil {
		return nil, nil, err
	}
	vintages := map[string][]marketdata.RTDSMVintage{}
	record := []strategygate.MacroVintages{}
	for _, s := range series {
		if from < storage.RTDSMSeries[s] {
			return nil, nil, fmt.Errorf("gate window starts on %s, before %s has a vintage known under %s", first, s, marketdata.RTDSMMonthlyVintage)
		}
		r := strategygate.MacroVintages{Series: s, Rule: marketdata.RTDSMMonthlyVintage, From: from, To: to, Responses: []string{}}
		month, _ := time.Parse("2006-01", from)
		for ; month.Format("2006-01") <= to; month = month.AddDate(0, 1, 0) {
			clock, err := marketdata.RTDSMVintageClock(month.Format("2006-01"))
			if err != nil {
				return nil, nil, err
			}
			v, err := marketdata.ReadRTDSMVintage(ctx, rtdsm, s, clock, asOf)
			if err != nil {
				return nil, nil, err
			}
			vintages[s] = append(vintages[s], v)
			if !slices.Contains(r.Responses, v.ResponseSHA256) {
				r.Responses = append(r.Responses, v.ResponseSHA256)
			}
		}
		r.Vintages = len(vintages[s])
		slices.Sort(r.Responses)
		record = append(record, r)
	}
	return vintages, record, nil
}

// gateCashObservations is the most cash-rate observations any candidate's
// decision reads, or zero when no candidate reads cash_rate.
func gateCashObservations(g WalkForwardGate) (int, error) {
	need := 0
	for _, c := range g.Candidates {
		if c.Expression == nil {
			continue
		}
		compiled, err := strategyspec.CompileFor(*c.Expression, max(1, len(g.Assets)))
		if err != nil {
			return 0, fmt.Errorf("candidate %s: %w", c.Name, err)
		}
		need = max(need, compiled.CashRateObservations())
	}
	return need, nil
}

// gateCashRates applies the cash rule to the retained rates dated from lead
// through last. When candidates read need observations, the window starts
// early enough that need rates are known at the first decision's clock, so
// every rate a decision can read is in the derived series and the data
// digest. It refuses when the retained series holds too few, or when no rate
// is known within marketdata.MaxCashRateAge of the last decision.
func gateCashRates(rule, series string, rates []storage.CashRate, lead, decideFrom, last string, need int) (marketdata.CashRates, int, error) {
	from, clock := lead, engine.DecisionClock(decideFrom)
	for {
		window := []storage.CashRate{}
		earlier := []string{}
		for _, r := range rates {
			switch {
			case r.Date > last:
			case r.Date >= from:
				window = append(window, r)
			default:
				earlier = append(earlier, r.Date)
			}
		}
		cash, fromRule, err := marketdata.ApplyCashRateRule(rule, series, window)
		if err != nil || need == 0 {
			return cash, fromRule, err
		}
		known := 0
		for _, r := range cash.Rates {
			if !r.KnownAt.After(clock) {
				known++
			}
		}
		if known >= need {
			if _, err := cash.KnownAt(engine.DecisionClock(last)); err != nil {
				return marketdata.CashRates{}, 0, err
			}
			return cash, fromRule, nil
		}
		if len(earlier) == 0 {
			return marketdata.CashRates{}, 0, fmt.Errorf("%w: the first decision, on %s, knows %d retained %s rates; candidates read %d", marketdata.ErrCashRate, decideFrom, known, series, need)
		}
		slices.Sort(earlier)
		from = earlier[max(0, len(earlier)-(need-known))]
	}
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
	if d.Policy == strategygate.PolicyV3 {
		if d.Pooled == nil {
			return Experiment{}, strategygate.ErrInvalid
		}
		return RunPooled(ctx, store, cfg, d.Calendar, d.Pooled.Warmup, stress, candidates, engine.Trial{ID: d.ExperimentID, Family: d.Family, DataSHA256: d.DataSHA256, EvidenceClass: evidenceClass})
	}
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
	// Policy is backtest-gate-v1 (the default when empty), backtest-gate-v2
	// or backtest-gate-v3. v3 needs Pooled, no BenchmarkAsset, Benchmark
	// "declared" and no fold design.
	Policy string `json:"policy,omitempty"`
	// Pooled holds the backtest-gate-v3 inputs.
	Pooled *PooledInput `json:"pooled,omitempty"`
	// CashSeries names the retained cash-rate series, such as the Board's
	// RIFSGFSM03_N.B or the earlier DTB3, read at AsOf under its reviewed rule.
	CashSeries string `json:"cash_series"`
	// EarningsDates optionally retains scheduled earnings dates the gate's
	// strategies may read (#259). Each names a declared asset, its
	// scheduled date and the clock it became known; the data digest covers
	// the set when present.
	EarningsDates []marketdata.EarningDate `json:"earnings_dates,omitempty"`
}

// PooledInput is the backtest-gate-v3 part of a walk-forward input. The power
// record is computed from it.
type PooledInput struct {
	Warmup    int                               `json:"warmup"`
	Lag       int                               `json:"lag"`
	K         int                               `json:"k"`
	Benchmark strategygate.BenchmarkDeclaration `json:"benchmark"`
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
	// BarSource and ActionSource name where the bars and corporate actions
	// came from, and PayDateRule the rule for dividends without a pay date.
	BarSource    string `json:"bar_source"`
	ActionSource string `json:"action_source"`
	PayDateRule  string `json:"pay_date_rule"`
	// SingleSource counts the gate's bars that no second close source
	// covers, with their first and last dates. Set for Tiingo bars only.
	SingleSource *SingleSource `json:"single_source,omitempty"`
	// EarningsDates counts the retained scheduled earnings dates in the
	// gate input (#259); omitted when none were supplied.
	EarningsDates int `json:"earnings_dates,omitempty"`
}

// SingleSource labels bars that only one source supplies.
type SingleSource struct {
	Bars   int    `json:"bars"`
	From   string `json:"from"`
	To     string `json:"to"`
	Before string `json:"before"`
}

// Gate bar and action sources recorded in the evidence.
const (
	BarSourceAlpaca    = "alpaca-sip-daily"
	BarSourceTiingo    = "tiingo-eod-daily"
	ActionSourceAlpaca = "alpaca-corporate-actions"
)

// PreparedGate is ready for DeclareGate and RunGateTrials.
type PreparedGate struct {
	Declaration strategygate.Declaration
	Candidates  []Candidate
	Source      GateSource
	Cash        marketdata.CashRates
	Evidence    GateEvidence
}

// GateAssets lists every asset the gate reads: the declared assets and the
// benchmark asset or v3 benchmark components, sorted and distinct.
func (g WalkForwardGate) GateAssets() []string {
	out := slices.Clone(g.Assets)
	if g.BenchmarkAsset != "" {
		out = append(out, g.BenchmarkAsset)
	}
	if g.Pooled != nil {
		for _, c := range g.Pooled.Benchmark.Components {
			out = append(out, c.Asset)
		}
	}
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
//
// When the publication rule is marketdata.TiingoEODDaily2015NY, the bars and
// actions come from tiingo, the retained Tiingo rows read at AsOf, instead of
// retained and the Alpaca action pages (TiingoGateActions); the pages then
// supply only each asset's pay lag. Otherwise tiingo is ignored, and the data
// digest is computed exactly as before.
//
// When a candidate reads a macro series, the vintages its decisions can see
// come from rtdsm read at AsOf (gateVintages), join the data digest and are
// named in the measurement. Otherwise rtdsm may be nil and the digest is
// unchanged.
//
// When a candidate reads cash_rate, the cash rates start early enough to
// serve its window at the first decision (gateCashRates). The strategies read
// the same derived series the engine pays, which the digest already covers.
// validateGateEarnings checks the retained scheduled earnings dates (#259):
// declared assets only, valid dates, known-at clocks and source IDs present,
// strictly increasing per asset.
func validateGateEarnings(g WalkForwardGate) error {
	assets := map[string]bool{}
	for _, a := range g.Assets {
		assets[a] = true
	}
	last := map[string]string{}
	for _, d := range g.EarningsDates {
		if !assets[d.AssetID] || d.SourceID == "" || d.KnownAt.IsZero() {
			return errors.New("walk-forward gate earnings dates must name a declared asset with a known-at clock and source")
		}
		if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
			return errors.New("walk-forward gate earnings date is invalid")
		}
		if prev, ok := last[d.AssetID]; ok && d.Date <= prev {
			return errors.New("walk-forward gate earnings dates must be strictly increasing per asset")
		}
		last[d.AssetID] = d.Date
	}
	return nil
}

func PrepareWalkForwardGate(ctx context.Context, g WalkForwardGate, retained map[string][]storage.DailyBar, pages []alpacarecord.CorporateActionSnapshot, rates []storage.CashRate, tiingo map[string][]storage.TiingoDaily, rtdsm RTDSMReader) (PreparedGate, error) {
	var out PreparedGate
	pooled := walkForwardPolicy(g.Policy) == strategygate.PolicyV3
	if pooled != (g.Pooled != nil) || pooled && (g.BenchmarkAsset != "" || g.Benchmark != "declared") {
		return out, errors.New("backtest-gate-v3 needs pooled inputs and a declared benchmark instead of a benchmark asset; other policies take neither")
	}
	if pooled {
		if err := validBenchmark(g.Pooled.Benchmark); err != nil {
			return out, err
		}
	}
	if g.AsOf.IsZero() || g.AsOf.After(time.Now()) || !pooled && g.BenchmarkAsset == "" || len(g.Calendar) == 0 || len(g.Candidates) < 3 || g.DailyReturnBound == "" {
		return out, errors.New("walk-forward gate requires a past read clock, benchmark asset, calendar, daily return bound, base and two neighbours")
	}
	if _, err := marketdata.PublicationClock(g.PublicationRule, g.Calendar[0]); err != nil {
		return out, err
	}
	if err := validateGateEarnings(g); err != nil {
		return out, err
	}
	cashRule, ok := marketdata.CashSeriesRules[g.CashSeries]
	if !ok {
		return out, errors.New("walk-forward gate requires a retained cash-rate series with a reviewed rule")
	}
	first, last := g.Calendar[0], g.Calendar[len(g.Calendar)-1]
	series, err := gateMacroSeries(g)
	if err != nil {
		return out, err
	}
	decideFrom := first
	if pooled && g.Pooled.Warmup > 0 && g.Pooled.Warmup < len(g.Calendar) {
		decideFrom = g.Calendar[g.Pooled.Warmup]
	}
	vintages, macroRecord, err := gateVintages(ctx, rtdsm, series, decideFrom, last, g.AsOf)
	if err != nil {
		return out, err
	}
	need, err := gateCashObservations(g)
	if err != nil {
		return out, err
	}
	start, _ := time.Parse(time.DateOnly, first)
	lead := start.AddDate(0, 0, -cashLead).Format(time.DateOnly)
	cash, cashFromRule, err := gateCashRates(cashRule, g.CashSeries, rates, lead, decideFrom, last, need)
	if err != nil {
		return out, err
	}
	out.Cash = cash
	useTiingo := g.PublicationRule == marketdata.TiingoEODDaily2015NY
	if useTiingo {
		retained = map[string][]storage.DailyBar{}
		for _, asset := range g.GateAssets() {
			retained[asset] = marketdata.TiingoBars(tiingo[asset])
		}
	}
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
	var actions map[string][]marketdata.CorporateAction
	var actionCoverage strategygate.ActionCoverage
	if useTiingo {
		window := map[string][]storage.TiingoDaily{}
		for _, asset := range g.GateAssets() {
			window[asset] = tiingo[asset]
		}
		actions, actionCoverage, err = TiingoGateActions(g.Calendar, window, symbols, pages, g.AsOf)
	} else {
		actions, actionCoverage, err = GateActions(g.Calendar, symbols, pages, g.AsOf)
	}
	if err != nil {
		return out, err
	}
	if !actionCoverage.Complete {
		return out, actionCoverageError(actionCoverage)
	}
	var raw []byte
	if useTiingo {
		// The source is part of the data identity. Single-source labels
		// follow from the dates, which the bars already carry.
		raw, err = json.Marshal(struct {
			Source   string
			Rule     string
			AsOf     time.Time
			Calendar []string
			Bars     map[string][]storage.DailyBar
			Actions  map[string][]marketdata.CorporateAction
			Cash     marketdata.CashRates
			Macro    map[string][]marketdata.RTDSMVintage `json:",omitempty"`
			Earnings []marketdata.EarningDate             `json:",omitempty"`
		}{BarSourceTiingo, g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, actions, out.Cash, vintages, g.EarningsDates})
	} else {
		raw, err = json.Marshal(struct {
			Rule     string
			AsOf     time.Time
			Calendar []string
			Bars     map[string][]storage.DailyBar
			Actions  map[string][]marketdata.CorporateAction
			Cash     marketdata.CashRates
			Macro    map[string][]marketdata.RTDSMVintage `json:",omitempty"`
			Earnings []marketdata.EarningDate             `json:",omitempty"`
		}{g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, actions, out.Cash, vintages, g.EarningsDates})
	}
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	out.Evidence = GateEvidence{PublicationRule: g.PublicationRule, AsOf: g.AsOf.UTC(), DataSHA256: digest, Coverage: coverage, Measurement: strategygate.Measurement{Actions: actionCoverage}, CashSeries: g.CashSeries, CashRule: cashRule, CashRates: len(out.Cash.Rates), CashRuleClocks: cashFromRule, EarningsDates: len(g.EarningsDates),
		BarSource: BarSourceAlpaca, ActionSource: ActionSourceAlpaca, PayDateRule: PayDateRuleMedianLag}
	if useTiingo {
		out.Evidence.BarSource, out.Evidence.ActionSource = BarSourceTiingo, ActionSourceTiingo
		single := &SingleSource{Before: storage.TiingoSecondSourceFrom}
		for _, d := range g.Calendar {
			if d >= storage.TiingoSecondSourceFrom {
				break
			}
			if single.From == "" {
				single.From = d
			}
			single.To = d
			single.Bars += len(g.GateAssets())
		}
		out.Evidence.SingleSource = single
	}
	if len(macroRecord) > 0 {
		out.Evidence.Measurement.Macro = macroRecord
	}
	out.Source = GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}, Members: slices.Sorted(slices.Values(g.Assets)), Reference: start.Add(-time.Hour), Macro: vintages, Cash: out.Cash, Earnings: slices.Clone(g.EarningsDates)}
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
	selfCheck := func(asset string) (strategygate.Reference, strategygate.Reference, strategygate.BenchmarkTracking, error) {
		cashRef, ref, err := GateReferences(out.Source.Series[asset], "retained-"+out.Source.Symbols[asset]+"-adjusted-close", digest, &out.Cash)
		if err != nil {
			return cashRef, ref, strategygate.BenchmarkTracking{}, err
		}
		tracking, err := TrackBenchmark(ctx, out.Source, asset, g.Calendar, g.Balance, account.Type(g.Account), g.BaseCost, ref)
		if err == nil && !tracking.Passed {
			err = fmt.Errorf("benchmark self-check failed: buy-and-hold of %s grew %s against reference %s from %s to %s; gap %s exceeds cost share %s plus slack %s", tracking.Asset, tracking.RunGrowth, tracking.ReferenceGrowth, tracking.From, tracking.To, tracking.Gap, tracking.CostShare, tracking.Slack)
		}
		return cashRef, ref, tracking, err
	}
	var cashRef, spy strategygate.Reference
	if pooled {
		// Every component is checked; the cash reference depends only on the
		// calendar, and the benchmark is built from the same adjusted bars.
		for _, c := range g.Pooled.Benchmark.Components {
			var tracking strategygate.BenchmarkTracking
			if cashRef, _, tracking, err = selfCheck(c.Asset); err != nil {
				return out, err
			}
			out.Evidence.Measurement.Components = append(out.Evidence.Measurement.Components, tracking)
		}
		returns, err := CompositeReturns(out.Source.Series, g.Calendar, g.Pooled.Benchmark)
		if err != nil {
			return out, err
		}
		spy = strategygate.Reference{Name: g.Pooled.Benchmark.Name, DataSHA256: digest, Returns: returns}
	} else {
		var tracking strategygate.BenchmarkTracking
		cashRef, spy, tracking, err = selfCheck(g.BenchmarkAsset)
		out.Evidence.Measurement.Benchmark = tracking
		if err != nil {
			return out, err
		}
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
	if pooled {
		p := g.Pooled
		d.Benchmark = "declared"
		d.Pooled = &strategygate.PooledAlpha{Warmup: p.Warmup, Lag: p.Lag, K: p.K, Benchmark: p.Benchmark, Power: DeclaredPower(len(g.Calendar)-p.Warmup, p.K)}
	}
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
