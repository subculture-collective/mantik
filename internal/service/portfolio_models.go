package service

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const PortfolioDailyPullbackStrategyVersion = "stock-daily-model-v1"

var ErrPortfolioModelUnavailable = errors.New("portfolio model unavailable")

// PortfolioModelConfig contains the complete fixed policy. It has no learned
// parameters: walk-forward history qualifies a template, but cannot tune it.
type PortfolioModelConfig struct {
	Mode                string
	MaxHistorySessions  int
	MinHistorySessions  int
	MinEvaluationTrades int
	PriceFloorMicros    int64
	MinPullbackBPS      int64
	MaxPullbackBPS      int64
	StopBPS             int64
	TargetBPS           int64
	FeeBPS              int64
	SpreadBPS           int64
	MaxHoldingSessions  int
	IntradayHolding     time.Duration
	MaxDrawdownBPS      int64
}

// DefaultPortfolioModelConfig is deliberately conservative. The caller must
// still approve capital, quantity, timing, and all execution safeguards.
func DefaultPortfolioModelConfig() PortfolioModelConfig {
	return PortfolioModelConfig{
		Mode:               "mean_reversion",
		MaxHistorySessions: 252, MinHistorySessions: 80, MinEvaluationTrades: 12,
		PriceFloorMicros: 5_000_000, MinPullbackBPS: 25, MaxPullbackBPS: 150,
		StopBPS: 125, TargetBPS: 190, FeeBPS: 2, SpreadBPS: 5,
		MaxHoldingSessions: 3, MaxDrawdownBPS: 1_000,
	}
}

func (c PortfolioModelConfig) valid() bool {
	return (c.Mode == "mean_reversion" || c.Mode == "momentum") &&
		c.MaxHistorySessions <= 1000 && c.MaxHistorySessions >= c.MinHistorySessions && c.MinHistorySessions >= 20 &&
		c.MinEvaluationTrades >= 4 && c.MinEvaluationTrades <= c.MaxHistorySessions &&
		c.PriceFloorMicros > 0 && c.MinPullbackBPS > 0 && c.MinPullbackBPS <= c.MaxPullbackBPS &&
		c.MaxPullbackBPS < 5_000 && c.StopBPS > 0 && c.StopBPS < 5_000 &&
		c.TargetBPS > 0 && c.TargetBPS < 10_000 && c.FeeBPS >= 0 && c.FeeBPS < 1_000 &&
		c.SpreadBPS >= 0 && c.SpreadBPS < 1_000 && c.MaxHoldingSessions >= 0 && c.MaxHoldingSessions <= 20 &&
		c.IntradayHolding >= 0 && c.IntradayHolding < 24*time.Hour &&
		((c.MaxHoldingSessions > 0 && c.IntradayHolding == 0) || (c.MaxHoldingSessions == 0 && c.IntradayHolding > 0)) &&
		c.MaxDrawdownBPS > 0 && c.MaxDrawdownBPS < 10_000
}

func ValidatePortfolioModelConfig(config PortfolioModelConfig) error {
	if !config.valid() {
		return fmt.Errorf("%w: invalid configuration", ErrPortfolioModelUnavailable)
	}
	return nil
}

// PortfolioDailyModelInput is a bounded, per-asset point-in-time data set.
// The runtime should obtain at most MaxHistorySessions plus the holding buffer
// with DailyBarsAsOf; this package deliberately has no database dependency.
type PortfolioDailyModelInput struct {
	AssetID, Symbol string
	Bars            []storage.DailyBar
	AsOf            time.Time
}

type PortfolioModelEvaluation struct {
	FoldCount      int     `json:"fold_count"`
	FoldNetBPS     []int64 `json:"fold_net_bps"`
	Trades         int     `json:"trades"`
	Wins           int     `json:"wins"`
	MeanNetBPS     int64   `json:"mean_net_bps"`
	MaxDrawdownBPS int64   `json:"max_drawdown_bps"`
	Eligible       bool    `json:"eligible"`
}

// PortfolioStockModel is a reusable, evidence-bound proposal template. It
// does not carry funding or order authority.
type PortfolioStockModel struct {
	StressBPS                      int64 `json:",omitempty"`
	StrategyID, StrategyVersion    string
	AssetID, Symbol                string
	SourceSHA256, ModelSHA256      string
	AsOf, ReferenceAvailableAt     time.Time
	ReferenceDate                  string
	ReferenceCloseMicros           int64
	MinEntryMicros, MaxEntryMicros int64
	StopMicros, TargetMicros       int64
	MaxHolding                     time.Duration
	AssessmentLimit                string
	Config                         PortfolioModelConfig
	Evaluation                     PortfolioModelEvaluation
}

// PortfolioModelQuote is fresh executable stock evidence supplied by the
// runtime. Prices are USD millionths and identify the retained quote record.
type PortfolioModelQuote struct {
	Symbol                  string
	BidMicros, AskMicros    int64
	BidSize, AskSize        int64
	ObservedAt, AvailableAt time.Time
	SHA256                  string
}

// PortfolioModelOpportunity is a fresh, quote-bound result. Eligible does
// not grant capital or order authority.
type PortfolioModelOpportunity struct {
	Eligible                              bool
	Reason                                string
	Model                                 PortfolioStockModel
	Quote                                 PortfolioModelQuote
	EntryMicros, StopMicros, TargetMicros int64
	ExitBy                                time.Time
}

type modelBar struct {
	date                   time.Time
	available              time.Time
	open, high, low, close int64
}

// TrainPortfolioStockModel qualifies one fixed rule using only bars which were
// available by input.AsOf. Historical trades are evaluated in chronological
// walk-forward folds; no later bar can influence an earlier signal.
func TrainPortfolioStockModel(input PortfolioDailyModelInput, config PortfolioModelConfig) (PortfolioStockModel, error) {
	if ValidatePortfolioModelConfig(config) != nil || input.AssetID == "" || input.Symbol == "" || input.AsOf.IsZero() {
		return PortfolioStockModel{}, fmt.Errorf("%w: invalid model request", ErrPortfolioModelUnavailable)
	}
	asOf := input.AsOf.UTC()
	bars, err := portfolioModelBars(input, asOf)
	if err != nil {
		return PortfolioStockModel{}, err
	}
	if len(bars) > config.MaxHistorySessions {
		bars = bars[len(bars)-config.MaxHistorySessions:]
	}
	if len(bars) < config.MinHistorySessions {
		return PortfolioStockModel{}, fmt.Errorf("%w: only %d retained sessions", ErrPortfolioModelUnavailable, len(bars))
	}
	ref := bars[len(bars)-1]
	minEntry, maxEntry, ok := portfolioModelEntryBand(ref.close, config)
	if !ok {
		return PortfolioStockModel{}, fmt.Errorf("%w: entry range overflow", ErrPortfolioModelUnavailable)
	}
	if !ok || minEntry < config.PriceFloorMicros || minEntry > maxEntry {
		return PortfolioStockModel{}, fmt.Errorf("%w: price below floor", ErrPortfolioModelUnavailable)
	}
	returns := historicalModelReturns(bars, config)
	eval := evaluateModelReturns(returns, config)
	stop, ok := bpsPrice(maxEntry, -config.StopBPS)
	if !ok {
		return PortfolioStockModel{}, fmt.Errorf("%w: stop overflow", ErrPortfolioModelUnavailable)
	}
	target, ok := bpsPrice(maxEntry, config.TargetBPS)
	if !ok {
		return PortfolioStockModel{}, fmt.Errorf("%w: target overflow", ErrPortfolioModelUnavailable)
	}
	model := PortfolioStockModel{StressBPS: stockStressBPS(bars),
		StrategyID: portfolioModelStrategyID(config), StrategyVersion: PortfolioDailyPullbackStrategyVersion,
		AssetID: input.AssetID, Symbol: input.Symbol, AsOf: asOf, ReferenceAvailableAt: ref.available,
		ReferenceDate:        ref.date.Format(time.DateOnly),
		ReferenceCloseMicros: ref.close, MinEntryMicros: minEntry, MaxEntryMicros: maxEntry,
		StopMicros: stop, TargetMicros: target, MaxHolding: config.holding(),
		Config: config, Evaluation: eval,
	}
	if config.IntradayHolding > 0 {
		model.AssessmentLimit = "daily bars replay intraday time exits at the session close"
	}
	model.SourceSHA256 = workerplan.Hash(struct {
		AssetID string
		AsOf    time.Time
		Bars    []portfolioModelHashBar
	}{input.AssetID, asOf, portfolioModelHashBars(bars)})
	model.ModelSHA256 = portfolioModelHash(model)
	return model, nil
}

func (c PortfolioModelConfig) holding() time.Duration {
	if c.IntradayHolding > 0 {
		return c.IntradayHolding
	}
	// Calendar gaps are counted by the executable plan. This wall-clock
	// ceiling is a second bound if the session calendar becomes unavailable.
	return time.Duration(c.MaxHoldingSessions*2+4) * 24 * time.Hour
}

func portfolioModelStrategyID(config PortfolioModelConfig) string {
	if config.IntradayHolding > 0 {
		return "stock-" + config.Mode + "-intraday-v1"
	}
	return "stock-" + config.Mode + "-swing-v1"
}

func portfolioModelEntryBand(reference int64, config PortfolioModelConfig) (int64, int64, bool) {
	if config.Mode == "momentum" {
		low, okLow := bpsPrice(reference, config.MinPullbackBPS)
		high, okHigh := bpsPrice(reference, config.MaxPullbackBPS)
		return low, high, okLow && okHigh
	}
	low, okLow := bpsPrice(reference, -config.MaxPullbackBPS)
	high, okHigh := bpsPrice(reference, -config.MinPullbackBPS)
	return low, high, okLow && okHigh
}

// StrategyID returns the stable, policy-level identity. The runtime can use it
// to deduplicate standing registrations without treating an evidence hash as a
// strategy version.
func (c PortfolioModelConfig) StrategyID() string { return portfolioModelStrategyID(c) }

// VerifyPortfolioStockModel fails closed when the stored template no longer
// agrees with the fixed policy, bounded holding rule, or evidence hash.
func VerifyPortfolioStockModel(model PortfolioStockModel) error {
	referenceDay, referenceErr := time.Parse(time.DateOnly, model.ReferenceDate)
	if ValidatePortfolioModelConfig(model.Config) != nil || model.StrategyID != portfolioModelStrategyID(model.Config) ||
		model.StrategyVersion != PortfolioDailyPullbackStrategyVersion || model.AssetID == "" || model.Symbol == "" ||
		model.SourceSHA256 == "" || model.ModelSHA256 == "" || model.AsOf.IsZero() || referenceErr != nil || !referenceDay.Before(model.AsOf) ||
		model.ReferenceAvailableAt.IsZero() || model.ReferenceAvailableAt.After(model.AsOf) ||
		model.ReferenceCloseMicros < model.Config.PriceFloorMicros || model.MinEntryMicros <= 0 || model.MinEntryMicros > model.MaxEntryMicros ||
		model.StopMicros <= 0 || model.StopMicros >= model.MaxEntryMicros || model.TargetMicros <= model.MaxEntryMicros || model.MaxHolding != model.Config.holding() {
		return fmt.Errorf("%w: invalid model", ErrPortfolioModelUnavailable)
	}
	want := portfolioModelHash(model)
	if want != model.ModelSHA256 {
		return fmt.Errorf("%w: model hash mismatch", ErrPortfolioModelUnavailable)
	}
	return nil
}

// portfolioModelHash covers all decision-relevant template fields. The sole
// excluded field is the digest being computed.
func portfolioModelHash(model PortfolioStockModel) string {
	model.ModelSHA256 = ""
	return workerplan.Hash(model)
}

type portfolioModelHashBar struct {
	Date, AvailableAt      string
	Open, High, Low, Close int64
}

func portfolioModelHashBars(bars []modelBar) []portfolioModelHashBar {
	out := make([]portfolioModelHashBar, len(bars))
	for i, bar := range bars {
		out[i] = portfolioModelHashBar{bar.date.Format(time.DateOnly), bar.available.Format(time.RFC3339Nano), bar.open, bar.high, bar.low, bar.close}
	}
	return out
}

// EvaluatePortfolioStockModel applies one qualified template to a fresh quote.
func EvaluatePortfolioStockModel(model PortfolioStockModel, quote PortfolioModelQuote, at time.Time) PortfolioModelOpportunity {
	out := PortfolioModelOpportunity{Model: model, Quote: quote, Reason: "unavailable"}
	if VerifyPortfolioStockModel(model) != nil {
		out.Reason = "invalid_model"
		return out
	}
	if !model.Evaluation.Eligible {
		out.Reason = "historical_performance_unqualified"
		return out
	}
	at = at.UTC()
	if at.IsZero() || quote.Symbol != model.Symbol || quote.SHA256 == "" || quote.AvailableAt.IsZero() || quote.AvailableAt.After(at) || quote.ObservedAt.After(quote.AvailableAt) || quote.AskMicros <= 0 || quote.BidMicros <= 0 || quote.BidMicros > quote.AskMicros || quote.AskSize <= 0 {
		return out
	}
	if quote.AskMicros < model.MinEntryMicros || quote.AskMicros > model.MaxEntryMicros {
		out.Reason = "outside_entry_range"
		return out
	}
	if quote.AskMicros < model.Config.PriceFloorMicros {
		out.Reason = "price_below_floor"
		return out
	}
	stop, ok := bpsPrice(quote.AskMicros, -model.Config.StopBPS)
	if !ok {
		return out
	}
	target, ok := bpsPrice(quote.AskMicros, model.Config.TargetBPS)
	if !ok {
		return out
	}
	out.Eligible, out.Reason, out.EntryMicros, out.StopMicros, out.TargetMicros, out.ExitBy = true, "eligible", quote.AskMicros, stop, target, at.Add(model.MaxHolding)
	return out
}

func portfolioModelBars(input PortfolioDailyModelInput, asOf time.Time) ([]modelBar, error) {
	cutoff := asOf.Format(time.DateOnly)
	out := make([]modelBar, 0, len(input.Bars))
	seen := map[string]bool{}
	for _, raw := range input.Bars {
		if raw.AssetID != input.AssetID || raw.Symbol != input.Symbol || raw.Date >= cutoff || raw.AvailableAt.IsZero() || raw.AvailableAt.After(asOf) || seen[raw.Date] {
			return nil, fmt.Errorf("%w: non-point-in-time daily bar", ErrPortfolioModelUnavailable)
		}
		day, err := time.Parse(time.DateOnly, raw.Date)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid daily date", ErrPortfolioModelUnavailable)
		}
		o, okO := parsePriceMicros(raw.Open)
		h, okH := parsePriceMicros(raw.High)
		l, okL := parsePriceMicros(raw.Low)
		c, okC := parsePriceMicros(raw.Close)
		if !okO || !okH || !okL || !okC || l > min(o, c) || h < max(o, c) {
			return nil, fmt.Errorf("%w: invalid daily price", ErrPortfolioModelUnavailable)
		}
		seen[raw.Date] = true
		out = append(out, modelBar{day, raw.AvailableAt.UTC(), o, h, l, c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].date.Before(out[j].date) })
	return out, nil
}

func historicalModelReturns(bars []modelBar, c PortfolioModelConfig) []int64 {
	returns := []int64{}
	horizon := c.MaxHoldingSessions - 1
	if c.IntradayHolding > 0 {
		horizon = 0
	}
	for i := 1; i+horizon < len(bars); i++ {
		previous := bars[i-1].close
		low, high, ok := portfolioModelEntryBand(previous, c)
		if !ok || low < c.PriceFloorMicros || bars[i].open < low || bars[i].open > high {
			continue
		}
		entry, ok := bpsPrice(bars[i].open, c.SpreadBPS+c.FeeBPS)
		if !ok {
			continue
		}
		stop, ok := bpsPrice(entry, -c.StopBPS)
		if !ok {
			continue
		}
		target, ok := bpsPrice(entry, c.TargetBPS)
		if !ok {
			continue
		}
		exit := int64(0)
		for j := i; j <= i+horizon; j++ {
			// A daily bar cannot establish intraday order. If both barriers trade,
			// use the protective stop rather than the favorable target.
			if bars[j].low <= stop {
				exit = min(stop, bars[j].open)
				break
			}
			if bars[j].high >= target {
				exit = target
				break
			}
			if j == i+horizon {
				exit = bars[j].close
			}
		}
		exit, ok = bpsPrice(exit, -(c.SpreadBPS + c.FeeBPS))
		if !ok {
			continue
		}
		if exit-entry > math.MaxInt64/10000 || exit-entry < math.MinInt64/10000 {
			return nil
		}
		returns = append(returns, (exit-entry)*10_000/entry)
	}
	return returns
}

func evaluateModelReturns(returns []int64, c PortfolioModelConfig) PortfolioModelEvaluation {
	e := PortfolioModelEvaluation{}
	if len(returns) == 0 {
		return e
	}
	// Four chronological held-out folds make the qualification result sensitive
	// to persistence, not just one favorable historical period.
	e.FoldCount = min(4, len(returns))
	starts := make([]int, e.FoldCount+1)
	for i := range starts {
		starts[i] = i * len(returns) / e.FoldCount
	}
	var sum, equity, peak, maxDD int64
	e.FoldNetBPS = make([]int64, 0, e.FoldCount)
	allPositive := true
	for fold := 0; fold < e.FoldCount; fold++ {
		var foldSum int64
		for _, r := range returns[starts[fold]:starts[fold+1]] {
			foldSum += r
		}
		foldMean := foldSum / int64(starts[fold+1]-starts[fold])
		e.FoldNetBPS = append(e.FoldNetBPS, foldMean)
		allPositive = allPositive && foldMean > 0
	}
	for _, r := range returns {
		sum += r
		if r > 0 {
			e.Wins++
		}
		e.Trades++
		equity += r
		peak = max(peak, equity)
		maxDD = max(maxDD, peak-equity)
	}
	if e.Trades > 0 {
		e.MeanNetBPS = sum / int64(e.Trades)
	}
	e.MaxDrawdownBPS = maxDD
	e.Eligible = e.Trades >= c.MinEvaluationTrades && e.Wins*2 > e.Trades && e.MeanNetBPS > 0 && allPositive && e.MaxDrawdownBPS <= c.MaxDrawdownBPS
	return e
}

func parsePriceMicros(text string) (int64, bool) {
	r, ok := new(big.Rat).SetString(text)
	if !ok || r.Sign() <= 0 {
		return 0, false
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	n, d := r.Num(), r.Denom()
	q := new(big.Int).Quo(n, d)
	if !q.IsInt64() || q.Int64() <= 0 {
		return 0, false
	}
	return q.Int64(), true
}

func bpsPrice(price, bps int64) (int64, bool) {
	if price <= 0 || bps <= -10_000 || bps >= 100_000 {
		return 0, false
	}
	if price > math.MaxInt64/(10_000+bps) {
		return 0, false
	}
	return price * (10_000 + bps) / 10_000, true
}
