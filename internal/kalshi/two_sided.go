package kalshi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// TwoSidedRecipeName names the two-sided weather maker.
const TwoSidedRecipeName = "kalshi-weather-two-sided"

const centMicros = 10000

// TwoSidedParameters are kalshi-weather-two-sided-v1's parameters. The
// recipe bids on YES at the calibrated probability less HalfSpreadMicros and
// on NO at its complement less HalfSpreadMicros, each after the fee bound.
// Held inventory moves both bids by SkewMicrosPerContract for each contract
// of net position: a net YES position lowers the YES bid and raises the NO
// bid, and a net NO position the reverse. MaxContracts is the size of each
// bid; MaxInventoryContracts caps the net position in one market, counting a
// bid as if it filled. Forecasts, markets and books older than MaximumAge
// are not used; a bid rests for Lifetime, cut to the market's close.
type TwoSidedParameters struct {
	ModelVersion          string        `json:"model_version"`
	MinimumBucketSettled  int           `json:"minimum_bucket_settled"`
	MinimumProbability    float64       `json:"minimum_probability"`
	HalfSpreadMicros      int64         `json:"half_spread_micros"`
	SkewMicrosPerContract int64         `json:"skew_micros_per_contract"`
	MaxContracts          int64         `json:"max_contracts"`
	MaxInventoryContracts int64         `json:"max_inventory_contracts"`
	MaximumAge            time.Duration `json:"maximum_age_ns"`
	Lifetime              time.Duration `json:"lifetime_ns"`
}

// DefaultTwoSidedParameters: the baseline forecast model, 20 settled
// outcomes in the forecast's calibration bucket (the maker policy's rule),
// no quote when the calibrated probability is below 10% or above 90%, a
// 3-cent half-spread, 0.2 cents of skew per contract held, 10 contracts a
// side, at most 20 contracts net per market, 15-minute data and 5-minute
// bids.
func DefaultTwoSidedParameters() TwoSidedParameters {
	return TwoSidedParameters{ModelVersion: WeatherModelVersion, MinimumBucketSettled: 20, MinimumProbability: .1, HalfSpreadMicros: 30000, SkewMicrosPerContract: 2000, MaxContracts: 10, MaxInventoryContracts: 20, MaximumAge: 15 * time.Minute, Lifetime: 5 * time.Minute}
}

func (p TwoSidedParameters) validate(safety SafetyConditions) error {
	switch {
	case p.ModelVersion == "":
		return errors.New("two-sided needs a forecast model version")
	case p.MinimumBucketSettled < 20 || p.MinimumBucketSettled > 100000:
		return errors.New("two-sided needs at least 20 settled outcomes per calibration bucket")
	case !finite(p.MinimumProbability) || p.MinimumProbability < .1 || p.MinimumProbability >= .5:
		return errors.New("two-sided minimum probability must be from 10% to below 50%")
	case p.HalfSpreadMicros < centMicros || p.HalfSpreadMicros > 250000:
		return errors.New("two-sided half-spread must be 1 to 25 cents")
	case p.SkewMicrosPerContract < 0 || p.SkewMicrosPerContract > 50000:
		return errors.New("two-sided skew must be 0 to 5 cents a contract")
	case p.MaxContracts < 1 || p.MaxContracts > 1000 || p.MaxInventoryContracts < p.MaxContracts || p.MaxInventoryContracts > 10000:
		return errors.New("two-sided needs bounded sizes with the inventory cap at least one bid")
	case p.MaximumAge <= 0 || p.MaximumAge > safety.MaxMarketAge || p.MaximumAge > safety.MaxBookAge || p.MaximumAge > safety.MaxForecastAge:
		return errors.New("two-sided accepts data staler than its safety conditions")
	case p.Lifetime <= 0 || p.Lifetime > time.Hour:
		return errors.New("two-sided needs a lifetime within an hour")
	}
	return nil
}

// TwoSidedRecipe is kalshi-weather-two-sided-v1: it quotes post-only bids on
// both sides of a weather market around the calibrated forecast. It reads
// forecasts, outcomes, markets, books, events and the sleeve from the
// snapshot only.
type TwoSidedRecipe struct {
	spec     RecipeSpec
	identity string
	params   TwoSidedParameters
}

// DefaultTwoSidedSafety caps a $1,000 trial sleeve: $40 per market (20
// contracts held and a full bid on each side), $50 per event and sleeve (5%),
// 15-minute stale-data limits and a $25 daily loss brake.
func DefaultTwoSidedSafety() SafetyConditions {
	return SafetyConditions{MaxMarketMicros: 40 * dollarMicros, MaxEventMicros: 50 * dollarMicros, MaxSleeveMicros: 50 * dollarMicros, MaxMarketAge: 15 * time.Minute, MaxBookAge: 15 * time.Minute, MaxForecastAge: 15 * time.Minute, DailyLossBrakeMicros: 25 * dollarMicros}
}

// DefaultTwoSidedRecipe is kalshi-weather-two-sided-v1 over the supported
// daily-high series with the default parameters and safety conditions.
func DefaultTwoSidedRecipe() (*TwoSidedRecipe, error) {
	return NewTwoSidedRecipe(DefaultTwoSidedParameters(), RecipeScope{Series: WeatherSeries(WeatherModelVersion)}, DefaultTwoSidedSafety(), ProspectiveKalshiEventEvaluation())
}

// NewTwoSidedRecipe builds kalshi-weather-two-sided-v1.
func NewTwoSidedRecipe(params TwoSidedParameters, scope RecipeScope, safety SafetyConditions, evaluation RecipeEvaluation) (*TwoSidedRecipe, error) {
	if err := params.validate(safety); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	spec := RecipeSpec{Name: TwoSidedRecipeName, Version: 1, Parameters: raw, Scope: scope, Safety: safety, Evaluation: evaluation}
	identity, err := RecipeIdentity(spec)
	if err != nil {
		return nil, err
	}
	return &TwoSidedRecipe{spec, identity, params}, nil
}

// Spec returns a copy of the recipe's declaration.
func (r *TwoSidedRecipe) Spec() RecipeSpec {
	s := r.spec
	s.Parameters = slices.Clone(s.Parameters)
	s.Scope.Series = slices.Clone(s.Scope.Series)
	s.Evaluation.Diagnostics = slices.Clone(s.Evaluation.Diagnostics)
	return s
}

// IntentID derives a bid's identifier from the recipe identity, market,
// side, forecast and clock, so a repeated run asks for the same order.
func (r *TwoSidedRecipe) IntentID(ticker, side, predictionID string, at time.Time) string {
	return "kts1-" + simHash(r.identity + "\n" + ticker + "\n" + side + "\n" + predictionID + "\n" + at.UTC().Format(time.RFC3339Nano))[:32]
}

// twoSidedBid is one side's price for one contract: the limit and its fee
// bound, or why the side is not bid.
type twoSidedBid struct {
	side      string
	price     int64
	fee       int64
	contracts int64
	reason    string
}

func (b twoSidedBid) cost() int64 { return b.price + b.fee }

// twoSidedPrice is the highest whole-cent bid whose price and taker-fee
// bound (rounded up to $0.0001) stay at or below target and that stays below
// ask, the opposite side's best bid taken from $1. Zero means none.
func twoSidedPrice(target, ask int64, multiplier *big.Rat) (int64, int64, error) {
	price := min(target/centMicros*centMicros, (ask-1)/centMicros*centMicros, dollarMicros-centMicros)
	for ; price >= centMicros; price -= centMicros {
		fee, err := takerFee(price, 1, multiplier)
		if err != nil {
			return 0, 0, err
		}
		fee = (fee + 99) / 100 * 100
		if price+fee <= target {
			return price, fee, nil
		}
	}
	return 0, 0, nil
}

// Decide returns one decision for every market in scope with an open
// forecast of the recipe's model, sorted by ticker. A decision with bids
// has the reason "yes:<r>;no:<r>", where r is "quoted" or why that side is
// not bid; an abstention before either side is priced has one reason.
func (r *TwoSidedRecipe) Decide(s RecipeSnapshot) ([]RecipeDecision, error) {
	p, safety := r.params, r.spec.Safety
	latest := map[string]storage.KalshiWeatherPrediction{}
	for _, f := range s.Forecasts {
		if f.ModelVersion != p.ModelVersion || !f.CloseTime.After(s.AsOf) || !r.spec.Scope.Contains(f.MarketTicker) {
			continue
		}
		old, ok := latest[f.MarketTicker]
		if !ok || f.AsOf.After(old.AsOf) || f.AsOf.Equal(old.AsOf) && (f.RecordedAt.After(old.RecordedAt) || f.RecordedAt.Equal(old.RecordedAt) && f.ID > old.ID) {
			latest[f.MarketTicker] = f
		}
	}
	eventOf := func(ticker string) string {
		for _, m := range s.Markets {
			if m.Ticker == ticker && m.EventTicker != "" {
				return m.EventTicker
			}
		}
		if i := strings.LastIndex(ticker, "-"); i > 0 {
			return ticker[:i]
		}
		return ticker
	}
	// Exposure is pending reserves plus worst-case $1-per-contract inventory,
	// as the cycle counts it.
	marketExposure, eventExposure := map[string]int64{}, map[string]int64{}
	sleeveExposure := int64(0)
	add := func(ticker string, micros int64) {
		marketExposure[ticker] += micros
		eventExposure[eventOf(ticker)] += micros
		sleeveExposure += micros
	}
	for key, q := range s.Sleeve.Positions {
		if ticker, _, _ := strings.Cut(key, "/"); q > 0 {
			add(ticker, q*dollarMicros)
		}
	}
	resting := map[string]bool{}
	for _, q := range s.Sleeve.Resting {
		resting[q.MarketTicker+"/"+q.Side] = true
		add(q.MarketTicker, q.ReservedMicros)
	}
	free := s.Sleeve.CashMicros - s.Sleeve.pendingMicros()
	in := makerInputs{predictions: s.Forecasts, settlements: s.Outcomes, markets: s.Markets}

	decisions := []RecipeDecision{}
	for _, ticker := range slices.Sorted(maps.Keys(latest)) {
		abstain := func(reason string) { decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: reason}) }
		if slices.Contains(s.Sleeve.Settled, ticker) {
			abstain("market_settled")
			continue
		}
		if resting[ticker+"/yes"] && resting[ticker+"/no"] {
			abstain("quotes_resting")
			continue
		}
		var market *storage.KalshiMarket
		for i := range s.Markets {
			if s.Markets[i].Ticker == ticker {
				market = &s.Markets[i]
				break
			}
		}
		if market == nil {
			abstain("known_open_market_unavailable")
			continue
		}
		var event *SnapshotEvent
		for i := range s.Events {
			e := &s.Events[i]
			if e.Ticker == market.EventTicker && (event == nil || e.ObservedAt.After(event.ObservedAt)) {
				event = e
			}
		}
		if event == nil {
			abstain("fee_evidence_unavailable")
			continue
		}
		in.event = event.EventObservation
		in.books = nil
		for _, b := range s.Books {
			if b.MarketTicker == ticker {
				in.books = append(in.books, b)
			}
		}
		prediction := latest[ticker]
		w, reason, err := prepareWeatherQuote(in, ticker, prediction.ID, s.AsOf, p.MaximumAge, p.MinimumBucketSettled)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ticker, err)
		}
		if reason != "" {
			abstain(reason)
			continue
		}
		if w.probability < p.MinimumProbability || w.probability > 1-p.MinimumProbability {
			abstain("probability_out_of_range")
			continue
		}
		closeAt, err := time.Parse(time.RFC3339, w.market.CloseTime)
		if err != nil || !closeAt.After(s.AsOf) {
			abstain("market_closed")
			continue
		}

		// Net inventory: YES held less NO held. Skew moves the fair value
		// against it; neither side may pay more than its unskewed fair value.
		net := s.Sleeve.Positions[ticker+"/yes"] - s.Sleeve.Positions[ticker+"/no"]
		fairYes := int64(math.Round(w.probability * float64(dollarMicros)))
		skewed := fairYes - net*p.SkewMicrosPerContract
		yesAsk, noAsk := int64(dollarMicros), int64(dollarMicros)
		if w.no > 0 {
			yesAsk = dollarMicros - w.no
		}
		if w.yes > 0 {
			noAsk = dollarMicros - w.yes
		}
		bids := [2]twoSidedBid{
			{side: "yes", contracts: min(p.MaxContracts, p.MaxInventoryContracts-net)},
			{side: "no", contracts: min(p.MaxContracts, p.MaxInventoryContracts+net)},
		}
		targets := [2]int64{min(skewed-p.HalfSpreadMicros, fairYes), min(dollarMicros-skewed-p.HalfSpreadMicros, dollarMicros-fairYes)}
		asks := [2]int64{yesAsk, noAsk}
		for i := range bids {
			b := &bids[i]
			switch {
			case resting[ticker+"/"+b.side]:
				b.reason = "intent_resting"
			case b.contracts < 1:
				b.reason = "inventory_cap"
			}
			if b.reason != "" {
				b.contracts = 0
				continue
			}
			if b.price, b.fee, err = twoSidedPrice(targets[i], asks[i], w.multiplier); err != nil {
				return nil, fmt.Errorf("%s: %w", ticker, err)
			}
			if b.price == 0 {
				b.reason, b.contracts = "no_price_after_fees", 0
			}
		}
		// Trim to the caps and free cash, taking first from the side that
		// adds to inventory (the larger bid when flat).
		room := min(safety.MaxMarketMicros-marketExposure[ticker], safety.MaxEventMicros-eventExposure[eventOf(ticker)], safety.MaxSleeveMicros-sleeveExposure)
		trim := func(fits func() bool, reason string) {
			for !fits() {
				i := 0
				switch {
				case net < 0:
					i = 1
				case net == 0 && bids[1].contracts > bids[0].contracts:
					i = 1
				}
				if bids[i].contracts == 0 {
					i = 1 - i
				}
				bids[i].contracts--
				if bids[i].contracts == 0 {
					bids[i].reason = reason
				}
			}
		}
		trim(func() bool { return (bids[0].contracts+bids[1].contracts)*dollarMicros <= max(0, room) }, "exposure_cap")
		trim(func() bool { return bids[0].contracts*bids[0].cost()+bids[1].contracts*bids[1].cost() <= max(0, free) }, "insufficient_cash")

		expires := s.AsOf.Add(p.Lifetime)
		if expires.After(closeAt) {
			expires = closeAt
		}
		if expires.After(w.prediction.CloseTime) {
			expires = w.prediction.CloseTime
		}
		var intents []RecipeIntent
		reasons := make([]string, 2)
		for i, b := range bids {
			if b.contracts < 1 {
				reasons[i] = b.side + ":" + b.reason
				continue
			}
			reasons[i] = b.side + ":quoted"
			side := w.probability
			if b.side == "no" {
				side = 1 - side
			}
			order := SimOrder{ID: r.IntentID(ticker, b.side, w.prediction.ID, s.AsOf), MarketTicker: ticker, Side: b.side, Action: "buy", Limit: big.NewRat(b.price, dollarMicros).FloatString(6), Contracts: b.contracts, At: s.AsOf}
			q := MakerIntent{Order: order, PostOnly: true, Active: true, ExpiresAt: expires, PredictionID: w.prediction.ID, ModelVersion: w.prediction.ModelVersion, BookSHA256: w.book.SHA256, FeeSourceSHA256: w.market.SeriesSHA256 + "/" + w.event.SHA256, MarketSHA256: w.market.SHA256, EventSHA256: w.event.SHA256, CalibrationSHA256: w.calibrationSHA256, CalibrationAt: s.AsOf, CalibrationSamples: w.samples, CalibratedProbability: side, ReservedMicros: b.contracts * b.cost(), FeeBoundMicros: b.contracts * b.fee}
			intents = append(intents, RecipeIntent{Order: order, PostOnly: true, ExpiresAt: expires, ReservedMicros: q.ReservedMicros, FeeBoundMicros: q.FeeBoundMicros, Maker: &q})
			free -= q.ReservedMicros
			add(ticker, b.contracts*dollarMicros)
		}
		decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: strings.Join(reasons, ";"), Intents: intents})
	}
	return decisions, nil
}

// CalibrationNeed is the two-sided recipe's calibration rule.
func (r *TwoSidedRecipe) CalibrationNeed() CalibrationNeed {
	return CalibrationNeed{ModelVersion: r.params.ModelVersion, MinimumBucketSettled: r.params.MinimumBucketSettled, MinimumProbability: r.params.MinimumProbability}
}
