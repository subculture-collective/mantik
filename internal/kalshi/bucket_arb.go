package kalshi

import (
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// BucketArbRecipeName names the mutually exclusive bucket arbitrage.
const BucketArbRecipeName = "kalshi-bucket-arb"

// maxBucketSets bounds how many sets one opportunity is measured at: 10,000
// sets of $1 legs exceed the whole $10,000 paper book.
const maxBucketSets = 10000

// BucketArbParameters are kalshi-bucket-arb-v1's parameters. MarginMicros is
// the profit each set must keep after the taker-fee bound; LifetimeNS is how
// long the legs' taker intents stay valid.
type BucketArbParameters struct {
	MarginMicros int64         `json:"margin_micros"`
	Lifetime     time.Duration `json:"lifetime_ns"`
}

func (p BucketArbParameters) valid() bool {
	return p.MarginMicros > 0 && p.MarginMicros < dollarMicros && p.Lifetime > 0 && p.Lifetime <= time.Hour
}

// BucketArbRecipe buys every leg of a mutually exclusive event when one
// snapshot's books sell the whole set for less than its payout by the margin:
// every YES for less than $1, or every NO for less than n − 1 dollars.
type BucketArbRecipe struct {
	spec     RecipeSpec
	identity string
	params   BucketArbParameters
}

// DefaultBucketArbSafety allows $50 per market and $200 per event and sleeve,
// with markets at most 15 minutes and books at most a minute old. It reads no
// forecasts.
func DefaultBucketArbSafety() SafetyConditions {
	return SafetyConditions{MaxMarketMicros: 50 * dollarMicros, MaxEventMicros: 200 * dollarMicros, MaxSleeveMicros: 200 * dollarMicros, MaxMarketAge: 15 * time.Minute, MaxBookAge: time.Minute, DailyLossBrakeMicros: 25 * dollarMicros}
}

// DefaultBucketArbRecipe is kalshi-bucket-arb-v1 over the daily-high series
// with a 2-cent margin per set and one-minute intents.
func DefaultBucketArbRecipe() (*BucketArbRecipe, error) {
	series := slices.Sorted(maps.Keys(weatherSites))
	return NewBucketArbRecipe(BucketArbParameters{MarginMicros: 20000, Lifetime: time.Minute}, RecipeScope{Series: series}, DefaultBucketArbSafety(), ProspectiveKalshiEventEvaluation())
}

// NewBucketArbRecipe builds kalshi-bucket-arb-v1. It refuses invalid
// parameters and a spec without safety conditions or an approved evaluation.
func NewBucketArbRecipe(params BucketArbParameters, scope RecipeScope, safety SafetyConditions, evaluation RecipeEvaluation) (*BucketArbRecipe, error) {
	if !params.valid() {
		return nil, errors.New("bucket arbitrage needs a margin below $1 and a lifetime within an hour")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	spec := RecipeSpec{Name: BucketArbRecipeName, Version: 1, Parameters: raw, Scope: scope, Safety: safety, Evaluation: evaluation}
	identity, err := RecipeIdentity(spec)
	if err != nil {
		return nil, err
	}
	return &BucketArbRecipe{spec, identity, params}, nil
}

// Spec returns a copy of the recipe's declaration.
func (r *BucketArbRecipe) Spec() RecipeSpec {
	s := r.spec
	s.Parameters = slices.Clone(s.Parameters)
	s.Scope.Series = slices.Clone(s.Scope.Series)
	s.Evaluation.Diagnostics = slices.Clone(s.Evaluation.Diagnostics)
	return s
}

// IntentID derives a leg's identifier from the recipe identity, event, side,
// market and clock, so a repeated run asks for the same orders.
func (r *BucketArbRecipe) IntentID(event, side, ticker string, at time.Time) string {
	return "kba1-" + simHash(r.identity + "\n" + event + "\n" + side + "\n" + ticker + "\n" + at.UTC().Format(time.RFC3339Nano))[:32]
}

// BucketOpportunity is one mispriced set seen in a snapshot: the whole set
// cost less than its payout after the taker-fee bound. Sets is the most sets
// the visible depth sells at a positive edge (up to 10,000), with its cost,
// fees, payout and edge. TakenSets is what the recipe bought; Reason is
// "taken" or why it bought none. Legs describe the taken sets, or Sets when
// nothing was taken.
type BucketOpportunity struct {
	RecipeIdentity, RecipeLabel, EventTicker, Side, Reason string
	AsOf                                                   time.Time
	Sets, TakenSets                                        int64
	CostMicros, FeeMicros, PayoutMicros, EdgeMicros        int64
	MarginMicros                                           int64
	Legs                                                   []BucketLeg
}

// BucketLeg is one market's part of a set: contracts, the worst price
// walked, and its cost and fees in microdollars, read from the named book.
type BucketLeg struct {
	MarketTicker string `json:"market_ticker"`
	BookSHA256   string `json:"book_sha256"`
	Contracts    int64  `json:"contracts"`
	LimitMicros  int64  `json:"limit_micros"`
	CostMicros   int64  `json:"cost_micros"`
	FeeMicros    int64  `json:"fee_micros"`
}

// StorageRecord returns the opportunity as an append-only log row.
func (o BucketOpportunity) StorageRecord() (storage.KalshiOpportunity, error) {
	legs, err := json.Marshal(o.Legs)
	if err != nil {
		return storage.KalshiOpportunity{}, err
	}
	v := storage.KalshiOpportunity{ID: storage.KalshiOpportunityID(o.RecipeIdentity, o.EventTicker, o.Side, o.AsOf), RecipeIdentity: o.RecipeIdentity, RecipeLabel: o.RecipeLabel, EventTicker: o.EventTicker, Side: o.Side, Reason: o.Reason, Markets: len(o.Legs), AsOf: o.AsOf, Sets: o.Sets, TakenSets: o.TakenSets, CostMicros: o.CostMicros, FeeMicros: o.FeeMicros, PayoutMicros: o.PayoutMicros, EdgeMicros: o.EdgeMicros, MarginMicros: o.MarginMicros, Legs: string(legs)}
	return storage.ValidateKalshiOpportunity(v)
}

// BucketArbScan is one run's decisions and every opportunity it saw.
type BucketArbScan struct {
	Decisions     []RecipeDecision
	Opportunities []BucketOpportunity
}

// Decide returns one decision per event in scope. The opportunity log is
// returned by Scan.
func (r *BucketArbRecipe) Decide(s RecipeSnapshot) ([]RecipeDecision, error) {
	scan, err := r.Scan(s)
	return scan.Decisions, err
}

type askLevel struct{ price, qty int64 }

type bucketLegBook struct {
	ticker, bookSHA string
	asks            []askLevel
	multiplier      *big.Rat
	depth           int64
}

// cost walks the asks for k contracts and returns the cost with the fee
// bound, the fee bound and the worst price. Each level's taker fee is rounded
// up and the balance change aligned to $0.0001, as the simulator fills it.
func (l bucketLegBook) cost(k int64) (cost, fee, worst int64, err error) {
	for _, a := range l.asks {
		if k == 0 {
			break
		}
		q := min(k, a.qty)
		f, err := takerFee(a.price, q, l.multiplier)
		if err != nil {
			return 0, 0, 0, err
		}
		paid := (q*a.price + f + 99) / 100 * 100
		cost += paid
		fee += paid - q*a.price
		worst = a.price
		k -= q
	}
	if k > 0 {
		return 0, 0, 0, errors.New("depth exhausted")
	}
	return cost, fee, worst, nil
}

type bucketSet struct {
	legs              []BucketLeg
	cost, fee, payout int64
}

func measureSet(legs []bucketLegBook, k, payoutPerSet int64) (bucketSet, error) {
	set := bucketSet{payout: k * payoutPerSet}
	for _, l := range legs {
		c, f, w, err := l.cost(k)
		if err != nil {
			return bucketSet{}, err
		}
		set.cost += c
		set.fee += f
		set.legs = append(set.legs, BucketLeg{MarketTicker: l.ticker, BookSHA256: l.bookSHA, Contracts: k, LimitMicros: w, CostMicros: c, FeeMicros: f})
	}
	return set, nil
}

// bookAsks reads a retained book and returns the asks for buying side, best
// first: buying YES takes NO bids at $1 minus their price, and conversely.
func bookAsks(b storage.KalshiOrderBook, side string) ([]askLevel, error) {
	var levels, source struct {
		Yes [][]string `json:"yes_dollars"`
		No  [][]string `json:"no_dollars"`
	}
	var original struct {
		Book json.RawMessage `json:"orderbook_fp"`
	}
	if simHash(b.Original) != b.SHA256 || json.Unmarshal(b.Book, &levels) != nil || json.Unmarshal([]byte(b.Original), &original) != nil || json.Unmarshal(original.Book, &source) != nil {
		return nil, errors.New("invalid book")
	}
	x, _ := json.Marshal(levels)
	y, _ := json.Marshal(source)
	if string(x) != string(y) {
		return nil, errors.New("book differs from source")
	}
	bids := levels.No
	if side == "no" {
		bids = levels.Yes
	}
	if len(bids) > 10000 {
		return nil, errors.New("book depth exceeds bound")
	}
	asks := []askLevel{}
	seen := map[int64]bool{}
	for _, row := range bids {
		if len(row) != 2 {
			return nil, errors.New("invalid book level")
		}
		p, e := micros(row[0])
		q, qe := numberRat(row[1])
		if e != nil || qe != nil || p <= 0 || p >= dollarMicros || q.Cmp(big.NewRat(1000000, 1)) > 0 || seen[p] {
			return nil, errors.New("invalid book level")
		}
		seen[p] = true
		if qty := new(big.Int).Quo(q.Num(), q.Denom()).Int64(); qty > 0 {
			asks = append(asks, askLevel{dollarMicros - p, qty})
		}
	}
	slices.SortFunc(asks, func(a, c askLevel) int { return int(a.price - c.price) })
	return asks, nil
}

// eventMarkets lists the market tickers a retained event response names,
// whether at the top level or nested in the event.
func eventMarkets(e SnapshotEvent) []string {
	var wire struct {
		Markets []struct {
			Ticker string `json:"ticker"`
		} `json:"markets"`
		Event struct {
			Markets []struct {
				Ticker string `json:"ticker"`
			} `json:"markets"`
		} `json:"event"`
	}
	if json.Unmarshal([]byte(e.Original), &wire) != nil {
		return nil
	}
	rows := append(wire.Markets, wire.Event.Markets...)
	out := []string{}
	for _, m := range rows {
		out = append(out, m.Ticker)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Scan decides every event in scope from one snapshot and logs every
// opportunity it sees. An event is considered only when it is marked mutually
// exclusive and every market it names is open, fresh and has a fresh book in
// the snapshot. Both sets are measured: every YES pays $1 when exactly one
// market wins; every NO pays n − 1 dollars because at most one can win. The
// recipe buys every leg of the better set, or none: the size is the largest
// number of sets whose total cost with fees stays below the payout by the
// margin, within the declared caps and the sleeve's free cash.
func (r *BucketArbRecipe) Scan(s RecipeSnapshot) (BucketArbScan, error) {
	out := BucketArbScan{Decisions: []RecipeDecision{}, Opportunities: []BucketOpportunity{}}
	events := map[string]SnapshotEvent{}
	for _, e := range s.Events {
		if old, ok := events[e.Ticker]; r.spec.Scope.Contains(e.Ticker) && (!ok || e.ObservedAt.After(old.ObservedAt)) {
			events[e.Ticker] = e
		}
	}
	markets := map[string]storage.KalshiMarket{}
	for _, m := range s.Markets {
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
	safety := r.spec.Safety
	exposure := map[string]int64{}
	for key, q := range s.Sleeve.Positions {
		if i := strings.LastIndex(key, "/"); i > 0 {
			exposure[key[:i]] += q * dollarMicros
		}
	}
	resting := map[string]bool{}
	for _, q := range s.Sleeve.Resting {
		exposure[q.MarketTicker] += q.ReservedMicros
		resting[q.MarketTicker] = true
	}
	sleeveUsed := s.Sleeve.inventoryMicros() + s.Sleeve.pendingMicros()
	free := s.Sleeve.CashMicros - s.Sleeve.pendingMicros()
	for _, ticker := range slices.Sorted(maps.Keys(events)) {
		e := events[ticker]
		abstain := func(reason string) {
			out.Decisions = append(out.Decisions, RecipeDecision{Subject: ticker, Reason: reason})
		}
		if !e.MutuallyExclusive {
			abstain("not_mutually_exclusive")
			continue
		}
		tickers := eventMarkets(e)
		if len(tickers) < 2 {
			abstain("event_markets_unknown")
			continue
		}
		legs := []bucketLegBook{}
		reason := ""
		for _, t := range tickers {
			m, ok := markets[t]
			if !ok || m.EventTicker != ticker || s.AsOf.Sub(m.ObservedAt) > safety.MaxMarketAge || simHash(m.Original) != m.SHA256 || simHash(m.SeriesOriginal) != m.SeriesSHA256 || !slices.Contains([]string{"open", "active"}, m.Status) || slices.Contains(s.Sleeve.Settled, t) {
				reason = "market_unavailable"
				break
			}
			multiplier, err := simulationFee(m, e.EventObservation, s.AsOf)
			if err != nil {
				reason = "fee_evidence_unavailable"
				break
			}
			b, ok := books[t]
			if !ok || s.AsOf.Sub(b.ObservedAt) > safety.MaxBookAge {
				reason = "book_unavailable"
				break
			}
			legs = append(legs, bucketLegBook{ticker: t, bookSHA: b.SHA256, multiplier: multiplier})
		}
		if reason != "" {
			abstain(reason)
			continue
		}
		n := int64(len(legs))
		eventUsed, blocked := int64(0), false
		for _, l := range legs {
			eventUsed += exposure[l.ticker]
			blocked = blocked || resting[l.ticker]
		}
		var best *BucketOpportunity
		var bestSet bucketSet
		seen := []*BucketOpportunity{}
		for _, side := range []string{"yes", "no"} {
			payout := dollarMicros
			if side == "no" {
				payout = (n - 1) * dollarMicros
			}
			depth := int64(maxBucketSets)
			for i := range legs {
				asks, err := bookAsks(books[legs[i].ticker], side)
				if err != nil {
					return BucketArbScan{}, err
				}
				legs[i].asks, legs[i].depth = asks, 0
				for _, a := range asks {
					legs[i].depth += a.qty
				}
				depth = min(depth, legs[i].depth)
			}
			if depth < 1 {
				continue
			}
			one, err := measureSet(legs, 1, payout)
			if err != nil {
				return BucketArbScan{}, err
			}
			if one.payout-one.cost <= 0 {
				continue
			}
			// The opportunity's size: sets while the edge stays positive.
			size := one
			for k := int64(2); k <= depth; k++ {
				set, err := measureSet(legs, k, payout)
				if err != nil {
					return BucketArbScan{}, err
				}
				if set.payout-set.cost <= 0 {
					break
				}
				size = set
			}
			sets := size.legs[0].Contracts
			o := &BucketOpportunity{RecipeIdentity: r.identity, RecipeLabel: r.spec.Label(), EventTicker: ticker, Side: side, AsOf: s.AsOf, Sets: sets, CostMicros: size.cost, FeeMicros: size.fee, PayoutMicros: size.payout, EdgeMicros: size.payout - size.cost, MarginMicros: r.params.MarginMicros, Legs: size.legs}
			seen = append(seen, o)
			// The most sets the caps allow, at worst $1 per contract.
			limit := min(depth, (safety.MaxEventMicros-eventUsed)/(n*dollarMicros), (safety.MaxSleeveMicros-sleeveUsed)/(n*dollarMicros))
			for _, l := range legs {
				limit = min(limit, (safety.MaxMarketMicros-exposure[l.ticker])/dollarMicros)
			}
			margined := false
			for k := limit; k >= 1; k-- {
				set, err := measureSet(legs, k, payout)
				if err != nil {
					return BucketArbScan{}, err
				}
				if set.payout-set.cost < k*r.params.MarginMicros {
					continue
				}
				margined = true
				if set.cost > free {
					continue
				}
				if best == nil || set.payout-set.cost > bestSet.payout-bestSet.cost {
					best, bestSet = o, set
				}
				break
			}
			switch {
			case blocked:
				o.Reason = "intent_resting"
			case limit < 1:
				o.Reason = "no_capacity"
			case margined:
				o.Reason = "no_cash"
			case one.payout-one.cost < r.params.MarginMicros:
				o.Reason = "below_margin"
			default:
				o.Reason = "no_capacity"
			}
		}
		if blocked {
			best = nil
		}
		if best != nil {
			best.Reason, best.TakenSets, best.Legs = "taken", bestSet.legs[0].Contracts, bestSet.legs
			for _, o := range seen {
				if o != best {
					o.Reason = "other_side_taken"
				}
			}
		}
		for _, o := range seen {
			out.Opportunities = append(out.Opportunities, *o)
		}
		if best == nil {
			switch {
			case len(seen) == 0:
				abstain("no_mispricing")
			default:
				abstain(seen[0].Reason)
			}
			continue
		}
		expires := s.AsOf.Add(r.params.Lifetime)
		intents := []RecipeIntent{}
		for _, leg := range bestSet.legs {
			m := markets[leg.MarketTicker]
			if close, err := time.Parse(time.RFC3339, m.CloseTime); err == nil && close.Before(expires) {
				expires = close
			}
		}
		for _, leg := range bestSet.legs {
			order := SimOrder{ID: r.IntentID(ticker, best.Side, leg.MarketTicker, s.AsOf), MarketTicker: leg.MarketTicker, Side: best.Side, Action: "buy", Limit: big.NewRat(leg.LimitMicros, dollarMicros).FloatString(6), Contracts: leg.Contracts, At: s.AsOf}
			intents = append(intents, RecipeIntent{Order: order, ExpiresAt: expires, ReservedMicros: leg.CostMicros, FeeBoundMicros: leg.FeeMicros})
			exposure[leg.MarketTicker] += leg.Contracts * dollarMicros
		}
		free -= bestSet.cost
		sleeveUsed += n * bestSet.legs[0].Contracts * dollarMicros
		out.Decisions = append(out.Decisions, RecipeDecision{Subject: ticker, Reason: "bucket_arbitrage_" + best.Side, Intents: intents})
	}
	return out, nil
}
