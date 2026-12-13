package kalshi

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// MarketEvents maps a market ticker to its event ticker from stored markets.
// A market not stored falls back to the ticker before its last hyphen, as
// the cycle's caps do.
func MarketEvents(markets []storage.KalshiMarket) func(string) string {
	all := map[string]storage.KalshiMarket{}
	for _, m := range markets {
		all[m.Ticker] = m
	}
	return func(ticker string) string { return eventOf(all, ticker) }
}

func eventOf(all map[string]storage.KalshiMarket, ticker string) string {
	if m, ok := all[ticker]; ok && m.EventTicker != "" {
		return m.EventTicker
	}
	if i := strings.LastIndex(ticker, "-"); i > 0 {
		return ticker[:i]
	}
	return ticker
}

// SleeveEvents reads a sleeve's per-event results for prospective-kalshi-
// event-v1. An event counts when the sleeve's first fill in it came at or
// after from and before until. A counted event whose filled markets have all
// settled is returned with its net result (payouts, $1 pairs returned by
// netting and sale proceeds, less purchase costs and fees) over the most the
// sleeve had at risk in it: the running peak of purchase costs and fees less
// sale proceeds, in fill order. An event with a market still unsettled is
// only counted in unsettled. brier holds the diagnostics over the settled
// markets of the returned events.
func (p *PaperBook) SleeveEvents(sleeve string, eventOf func(string) string, from, until time.Time) (events []forwardtrial.KalshiEventReturn, unsettled int, brier forwardtrial.KalshiBrier, err error) {
	s, ok := p.sleeves[sleeve]
	if !ok {
		return nil, 0, brier, errors.New("sleeve is not open")
	}
	b := s.book
	fills := slices.Clone(b.fills)
	slices.SortStableFunc(fills, func(x, y SimFill) int { return x.At.Compare(y.At) })
	byEvent := map[string][]SimFill{}
	for _, f := range fills {
		e := eventOf(f.MarketTicker)
		if len(byEvent[e]) == 0 && (f.At.Before(from) || !f.At.Before(until)) {
			continue
		}
		byEvent[e] = append(byEvent[e], f)
	}
	var marketSum, forecastSum, marketOnForecast float64
	events = []forwardtrial.KalshiEventReturn{}
	for _, name := range slices.Sorted(maps.Keys(byEvent)) {
		group := byEvent[name]
		markets := map[string]SimFill{} // first fill in each market
		for _, f := range group {
			if _, ok := markets[f.MarketTicker]; !ok {
				markets[f.MarketTicker] = f
			}
		}
		settled := true
		e := forwardtrial.KalshiEventReturn{Event: name, Markets: len(markets), Fills: len(group)}
		for ticker := range markets {
			at, ok := b.settledAt[ticker]
			if _, done := b.settlements[ticker]; !ok || !done {
				settled = false
				break
			}
			e.SettledAt = later(e.SettledAt, at)
			e.NetMicros += b.payouts[ticker] + b.netted[ticker]
		}
		if !settled {
			unsettled++
			continue
		}
		outlay := int64(0)
		for _, f := range group {
			value := f.Contracts * f.PriceMicros
			if f.Action == "buy" {
				value = -value
			}
			e.NetMicros += value - f.FeeMicros
			e.FeeMicros += f.FeeMicros
			outlay += f.FeeMicros - value
			e.AtRiskMicros = max(e.AtRiskMicros, outlay)
		}
		if e.AtRiskMicros <= 0 {
			continue
		}
		e.Return = float64(e.NetMicros) / float64(e.AtRiskMicros)
		events = append(events, e)
		for _, ticker := range slices.Sorted(maps.Keys(markets)) {
			f, yes := markets[ticker], 0.0
			if b.settlements[ticker] {
				yes = 1
			}
			implied := float64(f.PriceMicros) / float64(dollarMicros)
			if f.Side == "no" {
				implied = 1 - implied
			}
			brier.Markets++
			marketSum += (implied - yes) * (implied - yes)
			if q, ok := b.makers[f.OrderID]; ok && q.PredictionID != "" && q.CalibratedProbability > 0 {
				forecast := q.CalibratedProbability
				if f.Side == "no" {
					forecast = 1 - forecast
				}
				brier.ForecastMarkets++
				forecastSum += (forecast - yes) * (forecast - yes)
				marketOnForecast += (implied - yes) * (implied - yes)
			}
		}
	}
	if brier.Markets > 0 {
		v := marketSum / float64(brier.Markets)
		brier.Market = &v
	}
	if brier.ForecastMarkets > 0 {
		v, w := forecastSum/float64(brier.ForecastMarkets), marketOnForecast/float64(brier.ForecastMarkets)
		brier.Forecast, brier.MarketOnForecast = &v, &w
	}
	return events, unsettled, brier, nil
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
