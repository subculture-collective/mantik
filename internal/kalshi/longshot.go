package kalshi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// LongshotRecipeName names the longshot fade.
const LongshotRecipeName = "kalshi-longshot"

// LongshotParameters are kalshi-longshot-v1's parameters. A market's
// longshot side is the side whose ask is at or below ThresholdMicros; the
// recipe buys the other side, the favourite, only within CloseWindow before
// close and only when $1 less the favourite's price and fee bound leaves at
// least MinimumMarginMicros. Execution is "maker" (a post-only bid) or
// "taker" (the best ask). Categories are the series categories in scope.
type LongshotParameters struct {
	ThresholdMicros     int64         `json:"threshold_micros"`
	CloseWindow         time.Duration `json:"close_window_ns"`
	MinimumMarginMicros int64         `json:"minimum_margin_micros"`
	Execution           string        `json:"execution"`
	MaxContracts        int64         `json:"max_contracts"`
	MaxMarketsPerEvent  int           `json:"max_markets_per_event"`
	Lifetime            time.Duration `json:"lifetime_ns"`
	Categories          []string      `json:"categories"`
}

// DefaultLongshotParameters are the issue's defaults: a 10-cent threshold,
// 24 hours before close, maker first, a 2-cent margin after the fee bound and
// one market per event, in the owner's categories (weather, economics and
// financial index ranges).
func DefaultLongshotParameters() LongshotParameters {
	return LongshotParameters{ThresholdMicros: 100000, CloseWindow: 24 * time.Hour, MinimumMarginMicros: 20000, Execution: "maker", MaxContracts: 10, MaxMarketsPerEvent: 1, Lifetime: 15 * time.Minute, Categories: []string{"Climate and Weather", "Economics", "Financials"}}
}

func (p LongshotParameters) validate() error {
	if p.ThresholdMicros <= 0 || p.ThresholdMicros >= dollarMicros/2 || p.MinimumMarginMicros <= 0 || p.MinimumMarginMicros >= dollarMicros/2 {
		return errors.New("longshot needs a threshold and margin below 50 cents")
	}
	if p.CloseWindow <= 0 || p.CloseWindow > 7*24*time.Hour || p.Lifetime <= 0 || p.Lifetime > time.Hour {
		return errors.New("longshot needs a close window within a week and a lifetime within an hour")
	}
	if p.Execution != "maker" && p.Execution != "taker" {
		return errors.New("longshot execution must be maker or taker")
	}
	if p.MaxContracts < 1 || p.MaxContracts > 10000 || p.MaxMarketsPerEvent < 1 || p.MaxMarketsPerEvent > 100 {
		return errors.New("longshot needs bounded contracts and markets per event")
	}
	if len(p.Categories) == 0 || !slices.IsSorted(p.Categories) || len(slices.Compact(slices.Clone(p.Categories))) != len(p.Categories) || slices.Contains(p.Categories, "") {
		return errors.New("longshot categories must be sorted, distinct and non-empty")
	}
	return nil
}

// LongshotRecipe is kalshi-longshot-v1: it fades longshots near close by
// buying the favourite's side, fee-aware. It reads markets, books, events and
// the sleeve from the snapshot and no forecasts.
type LongshotRecipe struct {
	spec     RecipeSpec
	identity string
	params   LongshotParameters
}

// DefaultLongshotSafety caps a $1,000 trial sleeve: $10 per market and event,
// $50 for the sleeve, 15-minute stale-data limits, no forecasts and a $25
// daily loss brake.
func DefaultLongshotSafety() SafetyConditions {
	return SafetyConditions{MaxMarketMicros: 10 * dollarMicros, MaxEventMicros: 10 * dollarMicros, MaxSleeveMicros: 50 * dollarMicros, MaxMarketAge: 15 * time.Minute, MaxBookAge: 15 * time.Minute, DailyLossBrakeMicros: 25 * dollarMicros}
}

// DefaultLongshotRecipe is kalshi-longshot-v1 with the default parameters
// and safety conditions over the series collected today.
func DefaultLongshotRecipe() (*LongshotRecipe, error) {
	series := WeatherSeries(WeatherModelVersion)
	return NewLongshotRecipe(DefaultLongshotParameters(), RecipeScope{Series: series}, DefaultLongshotSafety(), ProspectiveKalshiEventEvaluation())
}

// NewLongshotRecipe builds kalshi-longshot-v1. It reads no forecasts, so its
// safety conditions must declare a zero forecast age.
func NewLongshotRecipe(params LongshotParameters, scope RecipeScope, safety SafetyConditions, evaluation RecipeEvaluation) (*LongshotRecipe, error) {
	if err := params.validate(); err != nil {
		return nil, err
	}
	if safety.MaxForecastAge != 0 {
		return nil, errors.New("longshot reads no forecasts; declare a zero forecast age")
	}
	params.Categories = slices.Clone(params.Categories)
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	spec := RecipeSpec{Name: LongshotRecipeName, Version: 1, Parameters: raw, Scope: scope, Safety: safety, Evaluation: evaluation}
	identity, err := RecipeIdentity(spec)
	if err != nil {
		return nil, err
	}
	return &LongshotRecipe{spec, identity, params}, nil
}

// Spec returns a copy of the recipe's declaration.
func (r *LongshotRecipe) Spec() RecipeSpec {
	s := r.spec
	s.Parameters = slices.Clone(s.Parameters)
	s.Scope.Series = slices.Clone(s.Scope.Series)
	s.Evaluation.Diagnostics = slices.Clone(s.Evaluation.Diagnostics)
	return s
}

// IntentID derives an order identifier from the recipe identity, market,
// book and clock, so a repeated run asks for the same order.
func (r *LongshotRecipe) IntentID(ticker, bookSHA256 string, at time.Time) string {
	return "kls1-" + simHash(r.identity + "\n" + ticker + "\n" + bookSHA256 + "\n" + at.UTC().Format(time.RFC3339Nano))[:32]
}

// Decide returns one decision for every market in scope, sorted by ticker:
// an intent on the favourite's side, or an abstention with its reason.
// Prices come from the newest order book in the snapshot, never from a
// market's last trade.
func (r *LongshotRecipe) Decide(s RecipeSnapshot) ([]RecipeDecision, error) {
	p, safety := r.params, r.spec.Safety
	markets := map[string]storage.KalshiMarket{}
	for _, m := range s.Markets {
		if !r.spec.Scope.Contains(m.Ticker) {
			continue
		}
		if old, ok := markets[m.Ticker]; !ok || m.ObservedAt.After(old.ObservedAt) {
			markets[m.Ticker] = m
		}
	}
	books := map[string]storage.KalshiOrderBook{}
	for _, b := range s.Books {
		if old, ok := books[b.MarketTicker]; !ok || b.ObservedAt.After(old.ObservedAt) {
			books[b.MarketTicker] = b
		}
	}
	events := map[string]SnapshotEvent{}
	for _, e := range s.Events {
		if old, ok := events[e.Ticker]; !ok || e.ObservedAt.After(old.ObservedAt) {
			events[e.Ticker] = e
		}
	}
	eventOf := func(ticker string) string {
		for _, m := range s.Markets {
			if m.Ticker == ticker {
				return m.EventTicker
			}
		}
		if i := strings.LastIndex(ticker, "-"); i > 0 {
			return ticker[:i]
		}
		return ticker
	}
	// Exposure is pending reserves plus worst-case $1-per-contract inventory.
	marketExposure, eventExposure, eventMarkets := map[string]int64{}, map[string]int64{}, map[string]map[string]bool{}
	sleeveExposure := int64(0)
	add := func(ticker string, micros int64) {
		event := eventOf(ticker)
		marketExposure[ticker] += micros
		eventExposure[event] += micros
		sleeveExposure += micros
		if eventMarkets[event] == nil {
			eventMarkets[event] = map[string]bool{}
		}
		eventMarkets[event][ticker] = true
	}
	held, resting := map[string]bool{}, map[string]bool{}
	for key, q := range s.Sleeve.Positions {
		ticker, _, _ := strings.Cut(key, "/")
		if q > 0 {
			held[ticker] = true
			add(ticker, q*dollarMicros)
		}
	}
	for _, q := range s.Sleeve.Resting {
		resting[q.MarketTicker] = true
		add(q.MarketTicker, q.ReservedMicros)
	}
	free := s.Sleeve.CashMicros - s.Sleeve.pendingMicros()

	decisions := []RecipeDecision{}
	for _, ticker := range slices.Sorted(maps.Keys(markets)) {
		m := markets[ticker]
		abstain := func(reason string) { decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: reason}) }
		if slices.Contains(s.Sleeve.Settled, ticker) {
			abstain("market_settled")
			continue
		}
		if held[ticker] {
			abstain("position_held")
			continue
		}
		if resting[ticker] {
			abstain("intent_resting")
			continue
		}
		if simHash(m.Original) != m.SHA256 || simHash(m.SeriesOriginal) != m.SeriesSHA256 {
			abstain("market_source_invalid")
			continue
		}
		if !slices.Contains([]string{"active", "open"}, m.Status) {
			abstain("market_not_open")
			continue
		}
		if s.AsOf.Sub(m.ObservedAt) > safety.MaxMarketAge {
			abstain("stale_market")
			continue
		}
		inCategory, external := seriesTerms(m, p.Categories)
		if !inCategory {
			abstain("category_out_of_scope")
			continue
		}
		if !external {
			abstain("settled_by_judgement")
			continue
		}
		closeAt, err := time.Parse(time.RFC3339, m.CloseTime)
		if err != nil || !closeAt.After(s.AsOf) {
			abstain("market_closed")
			continue
		}
		if closeAt.Sub(s.AsOf) > p.CloseWindow {
			abstain("outside_close_window")
			continue
		}
		event, ok := events[m.EventTicker]
		if !ok {
			abstain("fee_evidence_unavailable")
			continue
		}
		multiplier, err := simulationFee(m, event.EventObservation, s.AsOf)
		if err != nil {
			abstain("fee_evidence_unavailable")
			continue
		}
		book, ok := books[ticker]
		if !ok || s.AsOf.Sub(book.ObservedAt) > safety.MaxBookAge || simHash(book.Original) != book.SHA256 {
			abstain("fresh_book_unavailable")
			continue
		}
		yes, no, err := bookBids(book)
		if err != nil {
			abstain("book_invalid")
			continue
		}
		if yes.price == 0 || no.price == 0 {
			abstain("one_sided_book")
			continue
		}
		// Buying one side takes the other side's bids: YES ask = $1 - best NO bid.
		favourite, favouriteBid, longshotBid := "", bidLevel{}, bidLevel{}
		switch {
		case dollarMicros-no.price <= p.ThresholdMicros:
			favourite, favouriteBid, longshotBid = "no", no, yes
		case dollarMicros-yes.price <= p.ThresholdMicros:
			favourite, favouriteBid, longshotBid = "yes", yes, no
		default:
			abstain("no_longshot")
			continue
		}
		ask := dollarMicros - longshotBid.price
		price, depth := ask, longshotBid.qty
		if p.Execution == "maker" {
			price = (favouriteBid.price/10000 + 1) * 10000
			if price >= ask {
				price = favouriteBid.price / 10000 * 10000
			}
			depth = p.MaxContracts
			if price <= 0 || price >= ask {
				abstain("no_maker_price")
				continue
			}
		}
		fee, err := takerFee(price, 1, multiplier)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ticker, err)
		}
		fee = (fee + 99) / 100 * 100
		cost := price + fee
		if dollarMicros-cost < p.MinimumMarginMicros {
			abstain("margin_after_fees")
			continue
		}
		eventTicker := m.EventTicker
		if !eventMarkets[eventTicker][ticker] && len(eventMarkets[eventTicker]) >= p.MaxMarketsPerEvent {
			abstain("event_market_cap")
			continue
		}
		room := min(safety.MaxMarketMicros-marketExposure[ticker], safety.MaxEventMicros-eventExposure[eventTicker], safety.MaxSleeveMicros-sleeveExposure)
		contracts := min(p.MaxContracts, depth, max(0, room)/dollarMicros)
		if contracts < 1 {
			abstain("exposure_cap")
			continue
		}
		contracts = min(contracts, max(0, free)/cost)
		if contracts < 1 {
			abstain("insufficient_cash")
			continue
		}
		expires := s.AsOf.Add(p.Lifetime)
		if expires.After(closeAt) {
			expires = closeAt
		}
		order := SimOrder{ID: r.IntentID(ticker, book.SHA256, s.AsOf), MarketTicker: ticker, Side: favourite, Action: "buy", Limit: big.NewRat(price, dollarMicros).FloatString(6), Contracts: contracts, At: s.AsOf}
		reserved := contracts * cost
		free -= reserved
		add(ticker, contracts*dollarMicros)
		decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: "longshot_faded_" + p.Execution, Intents: []RecipeIntent{{Order: order, PostOnly: p.Execution == "maker", ExpiresAt: expires, ReservedMicros: reserved, FeeBoundMicros: contracts * fee}}})
	}
	return decisions, nil
}

type bidLevel struct{ price, qty int64 }

// BestBookBid returns the highest whole-contract bid for one outcome from a
// retained, authenticated Kalshi order book. It does not fetch or mutate data.
func BestBookBid(book storage.KalshiOrderBook, side string) (int64, bool, error) {
	if side != "yes" && side != "no" || simHash(book.Original) != book.SHA256 {
		return 0, false, errors.New("invalid retained book")
	}
	yes, no, err := bookBids(book)
	if err != nil {
		return 0, false, err
	}
	bid := yes
	if side == "no" {
		bid = no
	}
	return bid.price, bid.price > 0 && bid.qty > 0, nil
}

// bookBids returns the best YES and NO bids with at least one whole contract
// from the retained original book.
func bookBids(book storage.KalshiOrderBook) (bidLevel, bidLevel, error) {
	var raw struct {
		Book struct {
			Yes [][]string `json:"yes_dollars"`
			No  [][]string `json:"no_dollars"`
		} `json:"orderbook_fp"`
	}
	if json.Unmarshal([]byte(book.Original), &raw) != nil {
		return bidLevel{}, bidLevel{}, errors.New("invalid book")
	}
	best := func(rows [][]string) (bidLevel, error) {
		if len(rows) > 10000 {
			return bidLevel{}, errors.New("excessive depth")
		}
		bid := bidLevel{}
		for _, row := range rows {
			if len(row) != 2 {
				return bidLevel{}, errors.New("invalid level")
			}
			p, err := micros(row[0])
			q, qerr := numberRat(row[1])
			if err != nil || qerr != nil || p <= 0 || p >= dollarMicros || q.Cmp(big.NewRat(1000000, 1)) > 0 {
				return bidLevel{}, errors.New("invalid level")
			}
			whole := new(big.Int).Quo(q.Num(), q.Denom()).Int64()
			if whole >= 1 && p > bid.price {
				bid = bidLevel{p, whole}
			}
		}
		return bid, nil
	}
	yes, err := best(raw.Book.Yes)
	if err != nil {
		return bidLevel{}, bidLevel{}, err
	}
	no, err := best(raw.Book.No)
	return yes, no, err
}

// seriesTerms reports whether the market's series lists a category in scope
// and whether it settles on named external sources. A series with no
// settlement source, or one on Kalshi's own site, is settled by judgement.
func seriesTerms(m storage.KalshiMarket, categories []string) (inCategory, external bool) {
	var raw struct {
		Series struct {
			Category   string   `json:"category"`
			Categories []string `json:"categories"`
			Sources    []struct {
				Name string `json:"name"`
				URL  string `json:"url"`
			} `json:"settlement_sources"`
		} `json:"series"`
	}
	if json.Unmarshal([]byte(m.SeriesOriginal), &raw) != nil {
		return false, false
	}
	for _, c := range append([]string{raw.Series.Category}, raw.Series.Categories...) {
		if slices.Contains(categories, c) {
			inCategory = true
		}
	}
	externalURL := func(text string) bool {
		u, err := url.Parse(text)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return false
		}
		host := strings.ToLower(u.Hostname())
		return host != "kalshi.com" && !strings.HasSuffix(host, ".kalshi.com")
	}
	external = len(raw.Series.Sources) > 0 && externalURL(m.ResolutionURL)
	for _, src := range raw.Series.Sources {
		if src.Name == "" || !externalURL(src.URL) {
			external = false
		}
	}
	return inCategory, external
}
