// Package strategy defines the one interface every trading strategy uses. A
// strategy reads a point-in-time view at its decision time and returns target
// weights. It never places orders, reads the clock or uses the network: code
// outside the strategy turns targets into orders.
package strategy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/options"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategyidentity"
)

// KindDailyBars is daily bars adjusted for splits and dividends, read as of
// the decision time.
const KindDailyBars = "daily_bars_adjusted"

// KindOptionChains supplies indicative option chains for the view's underlyings.
const KindOptionChains = "option_chains_indicative"

// KindStockUniverse supplies screened membership known at the decision time.
const KindStockUniverse = "stock_universe"

// KindCashRates supplies the run's dated cash-rate series as known at the
// decision time: the series and availability rule the run declares, applied
// by marketdata.ApplyCashRateRule, holding only rates whose clocks are not
// after the decision.
const KindCashRates = "cash_rates_dated"

// KindEarningsDates supplies scheduled earnings dates known at the decision
// time (#259): each date's KnownAt clock must not be after the decision.
const KindEarningsDates = "earnings_dates"

// KindNewsEvents supplies retained news recordings known at the decision
// time (#264): each event's AvailableAt clock must not be after it.
const KindNewsEvents = "news_events"

// KindFilingEvents supplies retained issuer-document filings known at the
// decision time (#264): each event's AvailableAt clock must not be after it.
const KindFilingEvents = "filing_events"

// KindRTDSM returns the data kind that supplies one accepted RTDSM series
// (storage.RTDSMSeries): the series' latest monthly vintage known at the
// decision time under marketdata.RTDSMMonthlyVintage. It reports false for any
// other series.
func KindRTDSM(series string) (string, bool) {
	if _, ok := storage.RTDSMSeries[series]; !ok {
		return "", false
	}
	return "rtdsm_vintage_" + strings.ToLower(series), true
}

const (
	// MaxStateBytes bounds the state a strategy carries between decisions.
	MaxStateBytes = 64 << 10
	// MaxAssets bounds one view.
	MaxAssets = 1000
)

var (
	ErrInvalidSpec     = strategyidentity.ErrInvalidSpec
	ErrFutureData      = errors.New("view data is later than the decision time")
	ErrInvalidDecision = errors.New("invalid strategy decision")

	assetPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{0,63}$`)
	weightText   = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)
)

// Strategy is one version of a strategy. Decide must depend only on the view:
// the same view gives the same decision.
type Strategy interface {
	Spec() Spec
	Decide(View) (Decision, error)
}

// Spec is the canonical strategy version, shared with declaration storage.
type Spec = strategyidentity.Spec

// Position is a holding in the strategy's sleeve, in shares as exact decimal
// text. Negative is short.
type Position struct {
	Asset    string `json:"asset"`
	Quantity string `json:"quantity"`
}

// Fill is one of the strategy's executed fills.
type Fill struct {
	Asset    string    `json:"asset"`
	Time     time.Time `json:"time"`
	Quantity string    `json:"quantity"`
	Price    string    `json:"price"`
}

// Book is the strategy's own record at the decision time, kept by the engine.
type Book struct {
	Positions []Position
	Fills     []Fill
	State     []byte
}

// View is everything a strategy may see at its decision time. Its fields are
// unexported and its methods return copies, so a strategy cannot change it.
type View struct {
	at             time.Time
	assets         []string
	bars           map[string][]marketdata.AdjustedBar
	chains         map[string]options.Chain
	macro          map[string]marketdata.RTDSMVintage
	cash           *marketdata.CashRates
	earnings       map[string][]marketdata.EarningDate
	news           []marketdata.NewsEvent
	filings        []marketdata.FilingEvent
	universe       []string
	universeReport *marketdata.UniverseReport
	positions      []Position
	fills          []Fill
	state          []byte
}

// At is the decision time. It is the time the view was built for, not the
// wall clock.
func (v View) At() time.Time { return v.at }

// Assets lists the assets in the view, sorted.
func (v View) Assets() []string { return slices.Clone(v.assets) }

// Universe lists eligible configured asset IDs from the point-in-time source.
// It is empty unless the strategy declares KindStockUniverse.
func (v View) Universe() []string { return slices.Clone(v.universe) }

// UniverseReport returns the original report, including reference clocks and screening metadata.
func (v View) UniverseReport() *marketdata.UniverseReport {
	if v.universeReport == nil {
		return nil
	}
	r := *v.universeReport
	r.Members = slices.Clone(r.Members)
	return &r
}

// Bars returns an asset's adjusted daily bars as of the decision time, oldest
// first. It is empty unless the spec declares KindDailyBars.
func (v View) Bars(asset string) []marketdata.AdjustedBar { return slices.Clone(v.bars[asset]) }

// RecentBars returns at most count latest adjusted bars without copying the
// entire retained history. A nonpositive count returns no bars.
func (v View) RecentBars(asset string, count int) []marketdata.AdjustedBar {
	if count <= 0 {
		return nil
	}
	bars := v.bars[asset]
	return slices.Clone(bars[max(0, len(bars)-count):])
}

// OptionChain returns the underlying asset's indicative chain and whether it
// was declared and loaded. Its entries are copied; estimates expose their status.
func (v View) OptionChain(asset string) (options.Chain, bool) {
	c, ok := v.chains[asset]
	c.Entries = slices.Clone(c.Entries)
	return c, ok
}

// MacroVintage returns a declared RTDSM series' vintage known at the decision
// time and whether one was loaded. None is loaded when the series is not
// declared or the rule knows no vintage of it yet. Observations are copied.
func (v View) MacroVintage(series string) (marketdata.RTDSMVintage, bool) {
	m, ok := v.macro[series]
	m.Observations = slices.Clone(m.Observations)
	return m, ok
}

// Earnings returns an asset's scheduled earnings dates known at the
// decision time, in date order. Empty unless the spec declares
// KindEarningsDates.
func (v View) Earnings(asset string) []marketdata.EarningDate {
	return slices.Clone(v.earnings[asset])
}

// NewsEvents returns retained news events known at the decision time, in
// causal order. Empty unless the spec declares KindNewsEvents.
func (v View) NewsEvents() []marketdata.NewsEvent {
	return slices.Clone(v.news)
}

// FilingEvents returns retained filing events known at the decision time,
// in causal order. Empty unless the spec declares KindFilingEvents.
func (v View) FilingEvents() []marketdata.FilingEvent {
	return slices.Clone(v.filings)
}

// CashRates returns the run's cash-rate series as known at the decision time
// and whether it was loaded. It is loaded only when the spec declares
// KindCashRates. Rates are in date order and copied.
func (v View) CashRates() (marketdata.CashRates, bool) {
	if v.cash == nil {
		return marketdata.CashRates{}, false
	}
	c := *v.cash
	c.Rates = slices.Clone(c.Rates)
	return c, true
}

func (v View) Positions() []Position { return slices.Clone(v.positions) }
func (v View) Fills() []Fill         { return slices.Clone(v.fills) }

// State is the state the strategy returned from its previous decision.
func (v View) State() []byte { return slices.Clone(v.state) }

// BarSource reads an asset's adjusted bars as of a clock, such as a closure
// over marketdata.Read with that asset's corporate actions.
type BarSource interface {
	AdjustedBars(ctx context.Context, assetID string, asOf time.Time) (marketdata.Series, error)
}

// ChainSource is the additional capability a source must implement when a spec
// declares KindOptionChains. The source binds stable asset IDs to underlying
// symbols and calls options.Read with explicit same-session spot and assumptions.
type ChainSource interface {
	OptionChain(ctx context.Context, assetID string, asOf time.Time) (options.Chain, error)
}

// MacroSource is the additional capability a source must implement when a
// spec declares an RTDSM kind (KindRTDSM). It returns the series' latest
// vintage known at the decision time under marketdata.RTDSMMonthlyVintage, as
// marketdata.ReadRTDSMVintage reads it from what was retained by the run's read
// clock, and refuses rather than falling back to an older vintage.
type MacroSource interface {
	MacroVintage(ctx context.Context, series string, at time.Time) (marketdata.RTDSMVintage, error)
}

// CashRateSource is the additional capability a source must implement when a
// spec declares KindCashRates. It returns the run's declared cash-rate
// series, with its availability rule applied (marketdata.ApplyCashRateRule),
// holding only the rates known at the decision time. It is the series the run
// pays on idle cash.
type CashRateSource interface {
	CashRates(ctx context.Context, at time.Time) (marketdata.CashRates, error)
}

// EarningsSource is the additional capability a source must implement when
// a spec declares KindEarningsDates. It returns the asset's scheduled
// earnings dates known at the decision time (marketdata.EarningsKnownAt
// over the retained set).
type EarningsSource interface {
	EarningsDates(ctx context.Context, assetID string, at time.Time) ([]marketdata.EarningDate, error)
}

// NewsSource is the additional capability a source must implement when a
// spec declares KindNewsEvents. It returns retained news events known at
// the decision time (marketdata.NewsKnownAt over the retained set).
type NewsSource interface {
	NewsEvents(ctx context.Context, at time.Time) ([]marketdata.NewsEvent, error)
}

// FilingSource is the additional capability a source must implement when a
// spec declares KindFilingEvents. It returns retained filing events known
// at the decision time (marketdata.FilingsKnownAt over the retained set).
type FilingSource interface {
	FilingEvents(ctx context.Context, at time.Time) ([]marketdata.FilingEvent, error)
}

// UniverseSource supplies the screened universe at the decision clock. Sources
// must use known reference observations; backdated current listings are refused.
type UniverseSource interface {
	StockUniverse(ctx context.Context, asOf time.Time) (marketdata.UniverseReport, error)
}

// Build reads the view for one decision. It loads only the data kinds the
// spec declares, and fails with ErrFutureData if the source returns a bar
// available after at, or the book holds a fill after at.
func Build(ctx context.Context, spec Spec, src BarSource, at time.Time, assets []string, book Book) (View, error) {
	if err := spec.Validate(); err != nil {
		return View{}, err
	}
	if at.IsZero() {
		return View{}, errors.New("view requires a decision time")
	}
	assets = slices.Clone(assets)
	slices.Sort(assets)
	if len(assets) > MaxAssets || slices.ContainsFunc(assets, func(a string) bool { return !assetPattern.MatchString(a) }) || len(slices.Compact(slices.Clone(assets))) != len(assets) {
		return View{}, errors.New("view requires distinct valid assets")
	}
	if len(book.State) > MaxStateBytes {
		return View{}, errors.New("strategy state is too large")
	}
	v := View{at: at.UTC(), assets: assets, bars: map[string][]marketdata.AdjustedBar{}, chains: map[string]options.Chain{}, macro: map[string]marketdata.RTDSMVintage{}, earnings: map[string][]marketdata.EarningDate{}, state: slices.Clone(book.State)}
	for _, f := range book.Fills {
		if f.Time.After(at) {
			return View{}, fmt.Errorf("%w: fill at %s", ErrFutureData, f.Time.Format(time.RFC3339Nano))
		}
	}
	v.fills = slices.Clone(book.Fills)
	v.positions = slices.Clone(book.Positions)
	if slices.Contains(spec.Data, KindStockUniverse) {
		u, ok := src.(UniverseSource)
		if !ok {
			return View{}, errors.New("stock universe requires a universe-capable source")
		}
		r, err := u.StockUniverse(ctx, at)
		if err != nil {
			return View{}, fmt.Errorf("stock universe: %w", err)
		}
		if !r.AsOf.Equal(at) || r.ReferenceObservedAt.IsZero() || r.ReferenceObservedAt.After(at) {
			return View{}, fmt.Errorf("%w: universe reference/clock", ErrFutureData)
		}
		seen := map[string]bool{}
		for _, m := range r.Members {
			if !assetPattern.MatchString(m.AssetID) || seen[m.AssetID] || m.LastSession >= at.UTC().Format(time.DateOnly) {
				return View{}, errors.New("invalid universe member")
			}
			if _, err := time.Parse(time.DateOnly, m.LastSession); err != nil {
				return View{}, err
			}
			seen[m.AssetID] = true
			if _, ok := slices.BinarySearch(assets, m.AssetID); ok {
				v.universe = append(v.universe, m.AssetID)
			}
		}
		slices.Sort(v.universe)
		r.Members = slices.Clone(r.Members)
		v.universeReport = &r
	}
	if slices.Contains(spec.Data, KindDailyBars) {
		if src == nil {
			return View{}, errors.New("daily bars require a source")
		}
		for _, a := range assets {
			s, err := src.AdjustedBars(ctx, a, at)
			if err != nil {
				return View{}, fmt.Errorf("bars for %s: %w", a, err)
			}
			if s.AssetID != a || !s.AsOf.Equal(at) {
				return View{}, fmt.Errorf("bars for %s were not read as of the decision time", a)
			}
			for _, b := range s.Bars {
				if b.Raw.AvailableAt.After(at) {
					return View{}, fmt.Errorf("%w: %s bar %s", ErrFutureData, a, b.Date)
				}
			}
			for _, c := range s.Applied {
				if c.KnownAt.After(at) {
					return View{}, fmt.Errorf("%w: %s action %s", ErrFutureData, a, c.SourceID)
				}
			}
			// The source may reuse its slice, so the view keeps its own copy.
			v.bars[a] = slices.Clone(s.Bars)
		}
	}
	if slices.Contains(spec.Data, KindOptionChains) {
		chains, ok := src.(ChainSource)
		if !ok {
			return View{}, errors.New("option chains require a chain-capable source")
		}
		for _, asset := range assets {
			c, err := chains.OptionChain(ctx, asset, at)
			if err != nil {
				return View{}, fmt.Errorf("chain for %s: %w", asset, err)
			}
			if err := c.Validate(at, asset); err != nil {
				return View{}, fmt.Errorf("%w: chain for %s: %v", ErrFutureData, asset, err)
			}
			c.Entries = slices.Clone(c.Entries)
			v.chains[asset] = c
		}
	}
	if err := v.loadMacro(ctx, spec, src); err != nil {
		return View{}, err
	}
	if err := v.loadCash(ctx, spec, src); err != nil {
		return View{}, err
	}
	if err := v.loadEarnings(ctx, spec, src); err != nil {
		return View{}, err
	}
	if err := v.loadNews(ctx, spec, src); err != nil {
		return View{}, err
	}
	if err := v.loadFilings(ctx, spec, src); err != nil {
		return View{}, err
	}
	return v, nil
}

// loadEarnings reads each asset's scheduled earnings dates known at the
// decision time when the spec declares KindEarningsDates. A date known
// after the decision time, without a clock or source, out of order or
// duplicated fails the build: no look-ahead, no invented schedule.
func (v *View) loadEarnings(ctx context.Context, spec Spec, src BarSource) error {
	if !slices.Contains(spec.Data, KindEarningsDates) {
		return nil
	}
	earnings, ok := src.(EarningsSource)
	if !ok {
		return errors.New("earnings dates require an earnings-capable source")
	}
	for _, asset := range v.assets {
		dates, err := earnings.EarningsDates(ctx, asset, v.at)
		if err != nil {
			return fmt.Errorf("earnings dates for %s: %w", asset, err)
		}
		for i, d := range dates {
			if d.AssetID != asset || d.SourceID == "" || d.KnownAt.IsZero() {
				return fmt.Errorf("earnings date for %s is unbound", asset)
			}
			if d.KnownAt.After(v.at) {
				return fmt.Errorf("%w: %s earnings date %s known at %s", ErrFutureData, asset, d.Date, d.KnownAt.Format(time.RFC3339))
			}
			if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
				return fmt.Errorf("earnings date for %s has invalid date %q", asset, d.Date)
			}
			if i > 0 && d.Date <= dates[i-1].Date {
				return fmt.Errorf("earnings dates for %s are not in strictly increasing date order", asset)
			}
		}
		v.earnings[asset] = slices.Clone(dates)
	}
	return nil
}

// loadNews reads retained news events known at the decision time when the
// spec declares KindNewsEvents. Events available after the decision,
// without identity or hash, or out of causal order fail the build.
func (v *View) loadNews(ctx context.Context, spec Spec, src BarSource) error {
	if !slices.Contains(spec.Data, KindNewsEvents) {
		return nil
	}
	news, ok := src.(NewsSource)
	if !ok {
		return errors.New("news events require a news-capable source")
	}
	events, err := news.NewsEvents(ctx, v.at)
	if err != nil {
		return fmt.Errorf("news events: %w", err)
	}
	for i, e := range events {
		if e.SourceID == "" || e.ArticleID == "" || e.AvailableAt.IsZero() || e.ReceivedAt.IsZero() || e.OriginalSHA256 == "" {
			return errors.New("news event is unbound")
		}
		if e.AvailableAt.After(v.at) {
			return fmt.Errorf("%w: %s news %s available at %s", ErrFutureData, e.SourceID, e.ArticleID, e.AvailableAt.Format(time.RFC3339))
		}
		if i > 0 && newsBefore(e, events[i-1]) {
			return errors.New("news events are not in causal order")
		}
	}
	v.news = slices.Clone(events)
	return nil
}

func newsBefore(a, b marketdata.NewsEvent) bool {
	if !a.AvailableAt.Equal(b.AvailableAt) {
		return a.AvailableAt.Before(b.AvailableAt)
	}
	if a.SourceID != b.SourceID {
		return a.SourceID < b.SourceID
	}
	if a.ArticleID != b.ArticleID {
		return a.ArticleID < b.ArticleID
	}
	return a.Revision < b.Revision
}

// loadFilings reads retained filing events known at the decision time when
// the spec declares KindFilingEvents, with the same PIT refusal as news.
func (v *View) loadFilings(ctx context.Context, spec Spec, src BarSource) error {
	if !slices.Contains(spec.Data, KindFilingEvents) {
		return nil
	}
	filings, ok := src.(FilingSource)
	if !ok {
		return errors.New("filing events require a filing-capable source")
	}
	events, err := filings.FilingEvents(ctx, v.at)
	if err != nil {
		return fmt.Errorf("filing events: %w", err)
	}
	for i, e := range events {
		if e.DocumentID == "" || e.AvailableAt.IsZero() || e.ReceivedAt.IsZero() || e.OriginalSHA256 == "" {
			return errors.New("filing event is unbound")
		}
		if e.AvailableAt.After(v.at) {
			return fmt.Errorf("%w: %s filing available at %s", ErrFutureData, e.DocumentID, e.AvailableAt.Format(time.RFC3339))
		}
		if i > 0 && filingBefore(e, events[i-1]) {
			return errors.New("filing events are not in causal order")
		}
	}
	v.filings = slices.Clone(events)
	return nil
}

func filingBefore(a, b marketdata.FilingEvent) bool {
	if !a.AvailableAt.Equal(b.AvailableAt) {
		return a.AvailableAt.Before(b.AvailableAt)
	}
	return a.DocumentID < b.DocumentID
}

// loadCash reads the run's cash-rate series when the spec declares
// KindCashRates. It refuses a rate whose clock is after the decision time,
// or one without a clock, and rates out of date order.
func (v *View) loadCash(ctx context.Context, spec Spec, src BarSource) error {
	if !slices.Contains(spec.Data, KindCashRates) {
		return nil
	}
	cash, ok := src.(CashRateSource)
	if !ok {
		return errors.New("cash rates require a cash-rate-capable source")
	}
	c, err := cash.CashRates(ctx, v.at)
	if err != nil {
		return fmt.Errorf("cash rates: %w", err)
	}
	if c.Series == "" || c.Rule == "" {
		return errors.New("cash rates name no series or rule")
	}
	for i, r := range c.Rates {
		if r.KnownAt.IsZero() || r.KnownAt.After(v.at) {
			return fmt.Errorf("%w: %s rate %s", ErrFutureData, c.Series, r.Date)
		}
		if i > 0 && r.Date <= c.Rates[i-1].Date {
			return fmt.Errorf("%s rates are not in date order", c.Series)
		}
	}
	c.Rates = slices.Clone(c.Rates)
	v.cash = &c
	return nil
}

// loadMacro reads, for each declared RTDSM series, the one vintage known at
// the decision time. Before the rule knows any vintage of a series the view
// holds none, so the strategy sees missing values, as it does before a bar.
func (v *View) loadMacro(ctx context.Context, spec Spec, src BarSource) error {
	for _, series := range slices.Sorted(maps.Keys(storage.RTDSMSeries)) {
		kind, _ := KindRTDSM(series)
		if !slices.Contains(spec.Data, kind) {
			continue
		}
		want, err := marketdata.RTDSMVintageKnownAt(v.at)
		if err != nil || want < storage.RTDSMSeries[series] {
			continue
		}
		macro, ok := src.(MacroSource)
		if !ok {
			return errors.New("RTDSM vintages require a macro-capable source")
		}
		m, err := macro.MacroVintage(ctx, series, v.at)
		if err != nil {
			return fmt.Errorf("%s vintage: %w", series, err)
		}
		clock, err := marketdata.RTDSMVintageClock(want)
		if err != nil {
			return err
		}
		if m.KnownAt.After(v.at) {
			return fmt.Errorf("%w: %s vintage %s", ErrFutureData, series, m.Vintage)
		}
		if m.Series != series || m.Rule != marketdata.RTDSMMonthlyVintage || m.Vintage != want || !m.KnownAt.Equal(clock) || m.ResponseSHA256 == "" {
			return fmt.Errorf("%s vintage is not the one known at the decision time", series)
		}
		for i, o := range m.Observations {
			if o.Month >= m.Vintage || i > 0 && o.Month <= m.Observations[i-1].Month {
				return fmt.Errorf("%s vintage %s is not one ordered vintage", series, m.Vintage)
			}
		}
		m.Observations = slices.Clone(m.Observations)
		v.macro[series] = m
	}
	return nil
}

// Target is the weight of the strategy's sleeve to hold in one asset, as exact
// decimal text from -1 to 1. Negative is short. The capital distributor turns
// weights into quantities and the engine turns those into orders.
type Target struct {
	Asset  string `json:"asset"`
	Weight string `json:"weight"`
}

// Decision is a strategy's output: the complete set of targets, where an
// asset left out is held at zero, and the state for its next decision.
type Decision struct {
	Targets []Target `json:"targets"`
	State   []byte   `json:"state,omitempty"`
	// KeepPositions issues no replacement targets on this decision. It avoids
	// daily rebalancing between a strategy's scheduled rebalances.
	KeepPositions bool `json:"keep_positions,omitempty"`
}

// Decide asks the strategy for a decision and checks it: every target names a
// view asset at most once, and the absolute weights sum to at most 1. Targets
// come back sorted by asset. A panic in the strategy becomes an error.
func Decide(s Strategy, v View) (d Decision, err error) {
	return DecideBounded(s, v, nil)
}

// DecideBounded is Decide with an explicit absolute-weight bound: each
// weight and their absolute sum must lie within bound (nil means the legacy
// 1). Callers that declare a leverage ceiling pass the account-rules outer
// bound here and enforce the ceiling itself at fill/admission (#257).
func DecideBounded(s Strategy, v View, bound *big.Rat) (d Decision, err error) {
	if bound == nil {
		bound = big.NewRat(1, 1)
	}
	defer func() {
		if r := recover(); r != nil {
			d, err = Decision{}, fmt.Errorf("%w: strategy panicked: %v", ErrInvalidDecision, r)
		}
	}()
	d, err = s.Decide(v)
	if err != nil {
		return Decision{}, err
	}
	if len(d.State) > MaxStateBytes {
		return Decision{}, fmt.Errorf("%w: state is too large", ErrInvalidDecision)
	}
	if d.KeepPositions && len(d.Targets) > 0 {
		return Decision{}, fmt.Errorf("%w: hold cannot include targets", ErrInvalidDecision)
	}
	d.Targets = slices.Clone(d.Targets)
	slices.SortFunc(d.Targets, func(a, b Target) int { return cmp.Compare(a.Asset, b.Asset) })
	gross := new(big.Rat)
	for i, t := range d.Targets {
		w, ok := new(big.Rat).SetString(t.Weight)
		if !ok || !weightText.MatchString(t.Weight) || w.Cmp(new(big.Rat).Neg(bound)) < 0 || w.Cmp(bound) > 0 {
			return Decision{}, fmt.Errorf("%w: weight %q for %s", ErrInvalidDecision, t.Weight, t.Asset)
		}
		if _, ok := slices.BinarySearch(v.assets, t.Asset); !ok || i > 0 && d.Targets[i-1].Asset == t.Asset {
			return Decision{}, fmt.Errorf("%w: target %s is not a distinct view asset", ErrInvalidDecision, t.Asset)
		}
		gross.Add(gross, w.Abs(w))
	}
	if gross.Cmp(bound) > 0 {
		return Decision{}, fmt.Errorf("%w: absolute weights sum above %s", ErrInvalidDecision, bound.FloatString(4))
	}
	return d, nil
}
