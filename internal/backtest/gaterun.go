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
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/options"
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
	Earnings   []marketdata.EarningDate
	Delistings []marketdata.Delisting
	// News and Filings are the gate input's retained event sets (#264).
	News    []marketdata.NewsEvent
	Filings []marketdata.FilingEvent
	// OptionRecords is the gate input's retained indicative option dataset
	// (#258): contract references and daily bars with availability clocks.
	// OptionAssumptions names the pricing model scenario the gate declares.
	OptionRecords     []alpacarecord.OptionRecord
	OptionAssumptions options.Assumptions
	OptionRateText    string
	OptionYieldText   string
}

// EarningsDates returns the gate's earnings dates for one asset known at the
// decision time.
func (s GateSource) EarningsDates(_ context.Context, asset string, at time.Time) ([]marketdata.EarningDate, error) {
	return marketdata.EarningsKnownAt(s.Earnings, asset, at), nil
}

// NewsEvents returns the gate's news events known at the decision time.
func (s GateSource) NewsEvents(_ context.Context, at time.Time) ([]marketdata.NewsEvent, error) {
	return marketdata.NewsKnownAt(s.News, at), nil
}

// FilingEvents returns the gate's filing events known at the decision time.
func (s GateSource) FilingEvents(_ context.Context, at time.Time) ([]marketdata.FilingEvent, error) {
	return marketdata.FilingsKnownAt(s.Filings, at), nil
}

// DelistingsKnown returns the gate's delisting facts known at the decision time.
func (s GateSource) DelistingsKnown(at time.Time) []marketdata.Delisting {
	return marketdata.DelistingsKnownAt(s.Delistings, at)
}

// gateOptionStore adapts the gate's retained option records to
// options.Store, mirroring storage.OptionChainAsOf: availability-filtered,
// latest revision per (symbol, kind), bars by market date first.
type gateOptionStore struct{ records []alpacarecord.OptionRecord }

func (s gateOptionStore) OptionChainAsOf(_ context.Context, underlying string, at time.Time) ([]alpacarecord.OptionRecord, error) {
	latest := map[string]alpacarecord.OptionRecord{}
	for _, r := range s.records {
		if r.Underlying != underlying || r.AvailableAt.After(at) || (r.Kind != "contract" && r.Kind != "bar") {
			continue
		}
		key := r.Symbol + "/" + r.Kind
		old, ok := latest[key]
		if !ok || newerGateOptionRecord(r, old) {
			latest[key] = r
		}
	}
	out := make([]alpacarecord.OptionRecord, 0, len(latest))
	for _, r := range latest {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b alpacarecord.OptionRecord) int {
		return strings.Compare(a.Symbol+"/"+a.Kind, b.Symbol+"/"+b.Kind)
	})
	return out, nil
}

func newerGateOptionRecord(a, b alpacarecord.OptionRecord) bool {
	if a.Kind == "bar" && !a.OccurredAt.Equal(b.OccurredAt) {
		return a.OccurredAt.After(b.OccurredAt)
	}
	if !a.AvailableAt.Equal(b.AvailableAt) {
		return a.AvailableAt.After(b.AvailableAt)
	}
	return a.Key > b.Key
}

// OptionChain builds the asset's indicative chain as of the decision time
// from the gate's retained records (#258). The spot is the latest retained
// bar available by `at`, at its raw close: strikes are raw, and the adjusted
// close carries splits from after `at`. Assumptions are the gate's declared
// model scenario. A gate without records or
// assumptions refuses rather than inventing either.
func (s GateSource) OptionChain(ctx context.Context, asset string, at time.Time) (options.Chain, error) {
	if len(s.OptionRecords) == 0 || s.OptionAssumptions.MaxAge <= 0 {
		return options.Chain{}, errors.New("gate source has no retained option dataset")
	}
	known := false
	for _, r := range s.OptionRecords {
		if !r.AvailableAt.After(at) {
			known = true
			break
		}
	}
	if !known {
		return options.Chain{}, fmt.Errorf("gate option dataset first available after %s", at.Format(time.RFC3339))
	}
	symbol := s.Symbols[asset]
	if symbol == "" {
		return options.Chain{}, fmt.Errorf("gate source has no symbol for asset %s", asset)
	}
	var spotBar *marketdata.AdjustedBar
	for i := range s.Series[asset] {
		b := &s.Series[asset][i]
		if b.Raw.AvailableAt.After(at) {
			continue
		}
		if spotBar == nil || b.Date > spotBar.Date {
			spotBar = b
		}
	}
	if spotBar == nil {
		return options.Chain{}, fmt.Errorf("gate source has no bar for %s available at %s", asset, at.Format(time.RFC3339))
	}
	price, err := strconv.ParseFloat(spotBar.Raw.Close, 64)
	if err != nil || !(price > 0) {
		return options.Chain{}, fmt.Errorf("gate source spot close for %s is invalid", asset)
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return options.Chain{}, err
	}
	day, err := time.Parse(time.DateOnly, spotBar.Date)
	if err != nil {
		return options.Chain{}, fmt.Errorf("gate source spot date for %s is invalid", asset)
	}
	// The spot is that session's New York close; its clocks are the bar's,
	// so a bar published after the close still reads at the close with
	// availability at publication (options.Spot semantics).
	spot := options.Spot{
		AssetID: asset, Underlying: symbol, Date: spotBar.Date, Price: price,
		At:         time.Date(day.Year(), day.Month(), day.Day(), 16, 0, 0, 0, zone),
		ObservedAt: spotBar.Raw.ObservedAt, AvailableAt: spotBar.Raw.AvailableAt,
	}
	return options.Read(ctx, gateOptionStore{s.OptionRecords}, spot, at, s.OptionAssumptions)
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
	out := marketdata.Series{AssetID: asset, AsOf: at, Applied: []marketdata.CorporateAction{}}
	// A bar that is not available yet is usually the first of many, so the
	// visible history is a prefix and needs no copy.
	n := 0
	for n < len(bars) && !bars[n].Raw.AvailableAt.After(at) {
		n++
	}
	out.Bars = bars[:n:n]
	for _, b := range bars[n:] {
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
	cfg := engine.Config{Source: src, Assets: assets, InitialCash: d.Balance, Account: account.Type(d.Account), Cost: base, Unlevered: d.Unlevered, CashRates: rates, BorrowRates: d.BorrowRates, FinancingRate: d.FinancingRate, MaxGrossLeverage: d.MaxGrossLeverage}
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
	// Delistings optionally retains exchange-removal facts (#261). Terminal
	// returns are not applied, so preparation refuses an asset that leaves
	// before the last session.
	Delistings []marketdata.Delisting `json:"delistings,omitempty"`
	// NewsEvents and FilingEvents optionally retain event sets the gate's
	// strategies may read (#264), validated for identity and causal clocks
	// at preparation and bound into the data digest when present.
	NewsEvents   []marketdata.NewsEvent   `json:"news_events,omitempty"`
	FilingEvents []marketdata.FilingEvent `json:"filing_events,omitempty"`
	// OptionRecords optionally retains the indicative option dataset the
	// gate's strategies read (#258): contract references and daily bars with
	// availability clocks, for underlyings among the declared assets.
	OptionRecords []alpacarecord.OptionRecord `json:"option_records,omitempty"`
	// OptionRate and OptionYield declare the chain-pricing scenario as
	// decimal text; OptionMaxAgeSeconds bounds spot staleness.
	OptionRate          string `json:"option_rate,omitempty"`
	OptionYield         string `json:"option_yield,omitempty"`
	OptionMaxAgeSeconds int64  `json:"option_max_age_seconds,omitempty"`
	// Shorting economics (#262): borrow rates per asset, financing rate and
	// gross leverage ceiling, carried into the declaration and every run.
	// Validated against the declared assets at preparation; cash books
	// refuse short economics entirely.
	BorrowRates      map[string]string `json:"borrow_rates,omitempty"`
	FinancingRate    string            `json:"financing_rate,omitempty"`
	MaxGrossLeverage string            `json:"max_gross_leverage,omitempty"`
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
	// DelistedObserved/Unavailable count mid-window leavers by terminal
	// return availability (#261). Preparation now refuses such a gate, so
	// only earlier evidence carries them.
	DelistedObserved    int `json:"delisted_observed,omitempty"`
	DelistedUnavailable int `json:"delisted_unavailable,omitempty"`
	// Shorting names whether shorting economics were declared (#262).
	Shorting bool `json:"shorting,omitempty"`
	// NewsEvents and FilingEvents count retained event records (#264).
	NewsEvents   int `json:"news_events,omitempty"`
	FilingEvents int `json:"filing_events,omitempty"`
	// OptionRecords counts retained indicative option records (#258);
	// omitted when none were supplied. OptionModel names the pricing model
	// version chains are read under.
	OptionRecords int    `json:"option_records,omitempty"`
	OptionModel   string `json:"option_model,omitempty"`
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

// validateGateOptions checks the retained indicative option dataset (#258):
// records name declared underlyings, carry ordered availability clocks and
// no duplicates per (symbol, kind, key); the pricing scenario (rate, yield,
// max spot age) is fully declared whenever records are present. Gates
// without records keep the zero assumptions and never serve chains.
func validateGateOptions(g WalkForwardGate, retained map[string][]storage.DailyBar) (options.Assumptions, error) {
	if len(g.OptionRecords) == 0 {
		if g.OptionRate != "" || g.OptionYield != "" || g.OptionMaxAgeSeconds != 0 {
			return options.Assumptions{}, errors.New("walk-forward gate option scenario without an option dataset")
		}
		return options.Assumptions{}, nil
	}
	assets := map[string]bool{}
	for _, a := range g.GateAssets() {
		assets[a] = true
	}
	// Records name underlyings by symbol; a symbol qualifies when a gate
	// asset's retained bars carry it.
	symbols := map[string]bool{}
	for assetID, bars := range retained {
		if assets[assetID] && len(bars) > 0 {
			symbols[bars[len(bars)-1].Symbol] = true
		}
	}
	seen := map[string]bool{}
	for _, r := range g.OptionRecords {
		if !symbols[r.Underlying] || r.Symbol == "" || r.Key == "" || r.OccurredAt.IsZero() || r.ObservedAt.IsZero() || r.AvailableAt.Before(r.ObservedAt) || len(r.Data) == 0 {
			return options.Assumptions{}, errors.New("walk-forward gate option record is unbound")
		}
		key := r.Underlying + "/" + r.Symbol + "/" + r.Kind + "/" + r.Key
		if seen[key] {
			return options.Assumptions{}, errors.New("walk-forward gate option records duplicate a symbol/kind/key")
		}
		seen[key] = true
	}
	rate, err := strconv.ParseFloat(g.OptionRate, 64)
	yieldRate, err2 := strconv.ParseFloat(g.OptionYield, 64)
	if err != nil || err2 != nil || g.OptionMaxAgeSeconds <= 0 {
		return options.Assumptions{}, errors.New("walk-forward gate option scenario needs a rate, yield and positive max age")
	}
	return options.Assumptions{Rate: rate, Yield: yieldRate, MaxAge: time.Duration(g.OptionMaxAgeSeconds) * time.Second}, nil
}

// gateCanShort reports whether a gate's book and any of its candidates may
// hold a short: a margin book that is not unlevered, and an expression that is
// not long-only or the trend recipe, the only library recipe that shorts.
func gateCanShort(g WalkForwardGate) bool {
	if g.Account != "margin" || g.Unlevered {
		return false
	}
	return slices.ContainsFunc(g.Candidates, func(c WalkForwardCandidate) bool {
		lib := c.Library
		if c.Expression != nil && c.Expression.Library != nil {
			lib = c.Expression.Library
		}
		if lib != nil {
			return lib.Kind == library.Trend
		}
		return c.Expression != nil && !c.Expression.LongOnly
	})
}

// validateGateShorting checks declared shorting economics (#262): cash
// books refuse borrow/financing/leverage terms, borrow rates name declared
// assets, and every rate/ceiling parses as a non-negative decimal. When
// borrow rates are declared the gate runs in terms mode downstream. Without
// them the engine charges shorts nothing, so a gate that can short must
// declare a borrow rate for every asset and a financing rate.
func validateGateShorting(g WalkForwardGate) error {
	if gateCanShort(g) {
		for _, a := range g.Assets {
			if g.BorrowRates[a] == "" {
				return fmt.Errorf("walk-forward gate can short on margin but declares no borrow rate for %s", a)
			}
		}
		if g.FinancingRate == "" {
			return errors.New("walk-forward gate can short on margin but declares no financing rate")
		}
	}
	declared := len(g.BorrowRates) > 0 || g.FinancingRate != "" || g.MaxGrossLeverage != ""
	if !declared {
		return nil
	}
	if g.Account == "cash" {
		return errors.New("walk-forward gate cash account refuses shorting economics")
	}
	if g.Account != "margin" {
		return errors.New("walk-forward gate account must be cash or margin")
	}
	assets := map[string]bool{}
	for _, a := range g.Assets {
		assets[a] = true
	}
	for asset, rateText := range g.BorrowRates {
		rate, err := strconv.ParseFloat(rateText, 64)
		if !assets[asset] || err != nil || rate < 0 {
			return errors.New("walk-forward gate borrow rate names an undeclared asset or is invalid")
		}
	}
	if g.FinancingRate != "" {
		if rate, err := strconv.ParseFloat(g.FinancingRate, 64); err != nil || rate < 0 {
			return errors.New("walk-forward gate financing rate is invalid")
		}
	}
	if g.MaxGrossLeverage != "" {
		ceiling, err := strconv.ParseFloat(g.MaxGrossLeverage, 64)
		if err != nil || ceiling <= 0 {
			return errors.New("walk-forward gate gross leverage ceiling is invalid")
		}
	}
	return nil
}

// validateGateEvents checks retained news/filing event sets (#264):
// identity and hashes present, causal clocks ordered, strictly increasing
// per set (same identity+revision duplicates refused).
func validateGateEvents(g WalkForwardGate) error {
	seenNews := map[string]bool{}
	for i, e := range g.NewsEvents {
		if e.SourceID == "" || e.ArticleID == "" || e.AvailableAt.IsZero() || e.ReceivedAt.IsZero() || e.OriginalSHA256 == "" {
			return errors.New("walk-forward gate news event is unbound")
		}
		key := e.SourceID + "/" + e.ArticleID + "/" + string(rune(e.Revision))
		if seenNews[key] {
			return errors.New("walk-forward gate news events duplicate an article revision")
		}
		seenNews[key] = true
		if i > 0 {
			prev := g.NewsEvents[i-1]
			if e.AvailableAt.Before(prev.AvailableAt) || e.AvailableAt.Equal(prev.AvailableAt) && (e.SourceID < prev.SourceID || e.SourceID == prev.SourceID && e.ArticleID < prev.ArticleID) {
				return errors.New("walk-forward gate news events are not in causal order")
			}
		}
	}
	seenFilings := map[string]bool{}
	for i, e := range g.FilingEvents {
		if e.DocumentID == "" || e.AvailableAt.IsZero() || e.ReceivedAt.IsZero() || e.OriginalSHA256 == "" {
			return errors.New("walk-forward gate filing event is unbound")
		}
		if seenFilings[e.DocumentID] {
			return errors.New("walk-forward gate filing events duplicate a document")
		}
		seenFilings[e.DocumentID] = true
		if i > 0 {
			prev := g.FilingEvents[i-1]
			if e.AvailableAt.Before(prev.AvailableAt) || e.AvailableAt.Equal(prev.AvailableAt) && e.DocumentID < prev.DocumentID {
				return errors.New("walk-forward gate filing events are not in causal order")
			}
		}
	}
	return nil
}

// validateGateDelistings checks retained removal facts (#261): declared
// gate assets only, valid facts, one per asset. The engine does not apply
// terminal returns, and the missing sessions would fail the gate's coverage
// check only after its trials ran, so an asset that leaves before the last
// session is refused.
func validateGateDelistings(g WalkForwardGate) error {
	assets := map[string]bool{}
	for _, a := range g.GateAssets() {
		assets[a] = true
	}
	for _, d := range g.Delistings {
		if err := d.Validate(); err != nil {
			return err
		}
		if !assets[d.AssetID] {
			return errors.New("walk-forward gate delisting names an undeclared asset")
		}
		if last := g.Calendar[len(g.Calendar)-1]; d.LeaveDate < last {
			return fmt.Errorf("asset %s leaves on %s, before the gate's last session %s: terminal returns are not applied yet", d.AssetID, d.LeaveDate, last)
		}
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
		if err := ValidBenchmark(g.Pooled.Benchmark); err != nil {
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
	if err := validateGateDelistings(g); err != nil {
		return out, err
	}
	if err := validateGateShorting(g); err != nil {
		return out, err
	}
	if err := validateGateEvents(g); err != nil {
		return out, err
	}
	optionAssumptions, err := validateGateOptions(g, retained)
	if err != nil {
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
	var coverage marketdata.Coverage
	if len(g.Delistings) > 0 {
		coverage, err = marketdata.CheckCoverageWithDelistings(g.Calendar, g.GateAssets(), inRange, g.Delistings)
	} else {
		coverage, err = marketdata.CheckCoverage(g.Calendar, g.GateAssets(), inRange)
	}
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
			Source     string
			Rule       string
			AsOf       time.Time
			Calendar   []string
			Bars       map[string][]storage.DailyBar
			Actions    map[string][]marketdata.CorporateAction
			Cash       marketdata.CashRates
			Macro      map[string][]marketdata.RTDSMVintage `json:",omitempty"`
			Earnings   []marketdata.EarningDate             `json:",omitempty"`
			Delistings []marketdata.Delisting               `json:",omitempty"`
			News       []marketdata.NewsEvent               `json:",omitempty"`
			Filings    []marketdata.FilingEvent             `json:",omitempty"`
			Options    []alpacarecord.OptionRecord          `json:",omitempty"`
		}{BarSourceTiingo, g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, actions, out.Cash, vintages, g.EarningsDates, g.Delistings, g.NewsEvents, g.FilingEvents, g.OptionRecords})
	} else {
		raw, err = json.Marshal(struct {
			Rule       string
			AsOf       time.Time
			Calendar   []string
			Bars       map[string][]storage.DailyBar
			Actions    map[string][]marketdata.CorporateAction
			Cash       marketdata.CashRates
			Macro      map[string][]marketdata.RTDSMVintage `json:",omitempty"`
			Earnings   []marketdata.EarningDate             `json:",omitempty"`
			Delistings []marketdata.Delisting               `json:",omitempty"`
			News       []marketdata.NewsEvent               `json:",omitempty"`
			Filings    []marketdata.FilingEvent             `json:",omitempty"`
			Options    []alpacarecord.OptionRecord          `json:",omitempty"`
		}{g.PublicationRule, g.AsOf.UTC(), g.Calendar, inRange, actions, out.Cash, vintages, g.EarningsDates, g.Delistings, g.NewsEvents, g.FilingEvents, g.OptionRecords})
	}
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	out.Evidence = GateEvidence{PublicationRule: g.PublicationRule, AsOf: g.AsOf.UTC(), DataSHA256: digest, Coverage: coverage, Measurement: strategygate.Measurement{Actions: actionCoverage}, CashSeries: g.CashSeries, CashRule: cashRule, CashRates: len(out.Cash.Rates), CashRuleClocks: cashFromRule, EarningsDates: len(g.EarningsDates), DelistedObserved: coverage.DelistedObserved, DelistedUnavailable: coverage.DelistedUnavailable, OptionRecords: len(g.OptionRecords), OptionModel: options.ModelVersion, Shorting: len(g.BorrowRates) > 0 || g.FinancingRate != "" || g.MaxGrossLeverage != "", NewsEvents: len(g.NewsEvents), FilingEvents: len(g.FilingEvents),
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
	out.Source = GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}, Members: slices.Sorted(slices.Values(g.Assets)), Reference: start.Add(-time.Hour), Macro: vintages, Cash: out.Cash, Earnings: slices.Clone(g.EarningsDates), News: slices.Clone(g.NewsEvents), Filings: slices.Clone(g.FilingEvents), Delistings: slices.Clone(g.Delistings), OptionRecords: slices.Clone(g.OptionRecords), OptionAssumptions: optionAssumptions, OptionRateText: g.OptionRate, OptionYieldText: g.OptionYield}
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
	d := strategygate.Declaration{SettlementCalendar: "us-equity-t1-v1", EngineVersion: engine.Version, Account: g.Account, BaseCost: baseCost, StressCost: stressCost, Unlevered: g.Unlevered, Assets: slices.Sorted(slices.Values(g.Assets)), ID: g.ID, Family: g.Family, ExperimentID: g.ExperimentID, BaseCandidate: g.BaseCandidate, Balance: g.Balance, Policy: walkForwardPolicy(g.Policy), Benchmark: g.Benchmark, Calendar: slices.Clone(g.Calendar), Train: g.Train, Test: g.Test, Purge: g.Purge, Embargo: g.Embargo, Cash: cashRef, SPY: spy, DataSHA256: digest, PublicationRule: g.PublicationRule, Coverage: coverage.Bars == coverage.Sessions*coverage.Assets && actionCoverage.Complete, Availability: true, DailyReturnBound: g.DailyReturnBound, Measurement: &measurement, BorrowRates: g.BorrowRates, FinancingRate: g.FinancingRate, MaxGrossLeverage: g.MaxGrossLeverage}
	if pooled {
		p := g.Pooled
		d.Benchmark = "declared"
		d.Pooled = &strategygate.PooledAlpha{Warmup: p.Warmup, Lag: p.Lag, K: p.K, Benchmark: p.Benchmark, Power: DeclaredPower(len(g.Calendar)-p.Warmup, p.K)}
	}
	var basePlan *TradeabilityPlan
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
		if slices.Contains(candidate.Spec.Data, strategy.KindOptionChains) {
			for _, a := range g.Assets {
				if !slices.ContainsFunc(g.OptionRecords, func(r alpacarecord.OptionRecord) bool {
					return r.Underlying == out.Source.Symbols[a] && !r.AvailableAt.After(engine.DecisionClock(decideFrom))
				}) {
					return out, fmt.Errorf("candidate %s reads option chains, but the gate has no option record for %s known by its first decision on %s", c.Name, a, decideFrom)
				}
			}
		}
		if c.Name == g.BaseCandidate {
			d.Spec, basePlan = variant.Spec, candidate.Minimum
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
	if pooled {
		// Evaluation makes the same check, after the runs are spent.
		minimum, err := Tradeability(*basePlan)
		if err != nil {
			return out, err
		}
		if !incubationFits(d.Balance, minimum.MinimumBalance) {
			return out, fmt.Errorf("base candidate's minimum plan needs %s, more than the incubation budget of 5%% of %s", minimum.MinimumBalance, d.Balance)
		}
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
