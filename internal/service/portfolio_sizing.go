package service

import (
	"errors"
	"maps"
	"math"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
)

// PortfolioSizing opts into stock-only, account-relative limits. The owner
// policy remains the upper bound. Reported buying power can only reduce
// capacity. The shared portfolio book remains cash-only.
//
// StockStrategies explicitly identifies strategies used only for stocks. A
// cross-venue strategy keeps its owner-supplied limit because a stock account
// observation cannot safely constrain Kalshi.
type PortfolioSizing struct {
	EquityBPS, CashBPS, StrategyBPS, InstrumentBPS int64
	StockGroup                                     string
	StockStrategies                                []string
}

var errPortfolioSizing = errors.New("invalid paper portfolio sizing evidence")

// SizedPortfolioPolicy applies current, reconciled Alpaca cash and equity to
// the stock side of an already valid policy. The review retains the reduced limits.
// The caller repeats the broker read before dispatch.
func SizedPortfolioPolicy(p portfolio.Policy, account alpaca.PaperAccountStatus, at time.Time, sizing PortfolioSizing) (portfolio.Policy, error) {
	if !sizing.valid() || account.AccountID == "" || account.Status != "ACTIVE" || account.Blocked ||
		account.ReadAt.IsZero() || account.ReadAt.After(at) || at.Sub(account.ReadAt) > p.Budget.MaxAge {
		return portfolio.Policy{}, errPortfolioSizing
	}
	equity, ok := paperMicros(account.Equity)
	if !ok || equity <= 0 {
		return portfolio.Policy{}, errPortfolioSizing
	}
	cash, ok := paperMicros(account.Cash)
	if !ok || cash < 0 {
		return portfolio.Policy{}, errPortfolioSizing
	}
	stockCap, ok := bps(equity, sizing.EquityBPS)
	if !ok {
		return portfolio.Policy{}, errPortfolioSizing
	}
	cashCap, ok := bps(cash, sizing.CashBPS)
	if !ok {
		return portfolio.Policy{}, errPortfolioSizing
	}
	capacity, ok := paperMicros(account.BuyingPower)
	if !ok || capacity <= 0 || account.TradeSuspended {
		return portfolio.Policy{}, errPortfolioSizing
	}
	nonMarginable, ok := paperMicros(account.NonMarginableBuyingPower)
	if !ok || nonMarginable <= 0 {
		return portfolio.Policy{}, errPortfolioSizing
	}
	if multiplier, ok := paperMicros(account.Multiplier); !ok || multiplier <= 0 {
		return portfolio.Policy{}, errPortfolioSizing
	}
	stockCap = min(stockCap, cashCap, cash, capacity, nonMarginable, p.Budget.StockLimitMicros)
	if account.EffectiveBuyingPower != nil {
		effective, ok := paperMicros(*account.EffectiveBuyingPower)
		if !ok || effective <= 0 {
			return portfolio.Policy{}, errPortfolioSizing
		}
		stockCap = min(stockCap, effective)
	}
	next := p
	next.Strategies = maps.Clone(p.Strategies)
	next.Instruments = maps.Clone(p.Instruments)
	next.Groups = maps.Clone(p.Groups)
	if next.Groups == nil {
		next.Groups = map[string]int64{}
	}
	if _, exists := next.Groups[sizing.StockGroup]; exists {
		return portfolio.Policy{}, errPortfolioSizing
	}
	next.Groups[sizing.StockGroup] = stockCap

	strategyCap, ok := bps(stockCap, sizing.StrategyBPS)
	if !ok {
		return portfolio.Policy{}, errPortfolioSizing
	}
	for _, id := range sizing.StockStrategies {
		limit, found := next.Strategies[id]
		if !found {
			return portfolio.Policy{}, errPortfolioSizing
		}
		next.Strategies[id] = min(limit, strategyCap)
	}
	instrumentCap, ok := bps(stockCap, sizing.InstrumentBPS)
	if !ok {
		return portfolio.Policy{}, errPortfolioSizing
	}
	for key, rule := range next.Instruments {
		if key.Venue == portfolio.Stocks {
			if rule.Groups == nil {
				return portfolio.Policy{}, errPortfolioSizing
			}
			rule.LimitMicros = min(rule.LimitMicros, instrumentCap)
			rule.Groups = append(slices.Clone(rule.Groups), sizing.StockGroup)
			next.Instruments[key] = rule
		}
	}
	return next, nil
}

func (p PortfolioSizing) valid() bool {
	if p.EquityBPS <= 0 || p.EquityBPS > 10_000 || p.CashBPS <= 0 || p.CashBPS > 10_000 ||
		p.StrategyBPS <= 0 || p.StrategyBPS > 10_000 || p.InstrumentBPS <= 0 || p.InstrumentBPS > 10_000 || p.StockGroup == "" ||
		!slices.IsSorted(p.StockStrategies) || len(slices.Compact(slices.Clone(p.StockStrategies))) != len(p.StockStrategies) {
		return false
	}
	for _, id := range p.StockStrategies {
		if id == "" {
			return false
		}
	}
	return true
}

func bps(value, rate int64) (int64, bool) {
	if value < 0 || rate < 0 || value > math.MaxInt64/max(rate, 1) {
		return 0, false
	}
	return value * rate / 10_000, true
}

func paperMicros(value string) (int64, bool) {
	if value == "" || len(value) > 32 || value[0] == '.' || value[len(value)-1] == '.' {
		return 0, false
	}
	for _, c := range value {
		if (c < '0' || c > '9') && c != '.' {
			return 0, false
		}
	}
	r, ok := new(big.Rat).SetString(value)
	if !ok || r.Sign() < 0 {
		return 0, false
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}
