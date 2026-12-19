package portfolio

import (
	"cmp"
	"errors"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Instrument combines both outcomes of a contract under one gross limit.
type Instrument struct {
	Venue  Venue
	Symbol string
}

// InstrumentRule applies to all strategies. An empty Groups slice explicitly
// declares no shared exposures. Nil leaves the classification unknown.
type InstrumentRule struct {
	LimitMicros                int64
	Groups                     []string
	EntryAllowed, Fractionable bool
}

// Policy supplies owner limits and a common, versioned comparison method.
// RemainingRiskMicros is already net of outstanding risk.
type Policy struct {
	Entry               *EntryLimits `json:",omitempty"`
	ID, ComparisonBasis string
	Budget              Budget
	RemainingRiskMicros int64
	Strategies, Groups  map[string]int64
	Instruments         map[Instrument]InstrumentRule
}

// EntryLimits is a retained tightening of the owner's policy. Risk and
// settlement ceilings are gross of existing claims. Allocation charges them
// using the same snapshot as every other exposure limit.
type EntryLimits struct {
	TradeMicros, RiskMicros, SettledMicros int64
	Reason, StockReason                    string
	// StockRisk opts in to sizing stock purchases against their retained
	// downside to the protective exit. Capital, cash and concentration caps
	// continue to charge the complete entry cost.
	StockRisk bool `json:",omitempty"`
}

// Attribution identifies the exposure behind a statement commitment.
type Attribution struct {
	OpportunityID, StrategyID, Symbol string
	// RiskMicros is the retained, conservative loss allowance for the
	// outstanding stock commitment. A missing amount charges full cost.
	RiskMicros int64 `json:",omitempty"`
}

// Comparison is part of the cited pretrade evidence. NetEdgeBPS measures
// expected net gain per dollar at risk under Basis, never a raw venue score.
type Comparison struct {
	Opportunity       tradeproposal.Opportunity
	EvidenceID, Basis string
	NetEdgeBPS        int64
}

// Candidate includes a conservative fee bound for any funded size up to
// the request, including any venue rounding charge, at this specific quote.
type Candidate struct {
	Proposal       tradeproposal.Proposal
	Evidence       tradeproposal.Evidence
	Quote          tradeproposal.Quote
	Comparison     Comparison
	FeeQuoteID     string
	FeeBoundMicros int64
	// StockRiskMicros is the maximum loss per share before the order-wide fee
	// bound. It is only used when Entry.StockRisk is enabled.
	StockRiskMicros int64 `json:",omitempty"`
}

// Allocation records the eligibility check, ranking evidence and exact size.
// Deferred rows consume nothing. CostMicros includes the fee bound.
type Allocation struct {
	Check           tradeproposal.Decision
	FeeQuoteID      string
	Comparison      Comparison
	FeeBoundMicros  int64
	Status          string
	Reasons         []string
	Quantity        tradeproposal.Quantity
	CostMicros      int64
	StockRiskMicros int64 `json:",omitempty"`
	RiskMicros      int64 `json:",omitempty"`
}

// Plan is an offline comparison only. No decision reserves capital.
type Plan struct {
	PolicyID                                                   string
	Snapshot                                                   Snapshot
	Decisions                                                  []Allocation
	StockMicros, KalshiMicros, IdleMicros, RemainingRiskMicros int64
}

type limit struct {
	name string
	left int64
}

type limits struct {
	budget, risk    limit
	venue           map[Venue][]*limit
	strategy, group map[string]*limit
	instrument      map[Instrument][]*limit
	committed       map[string]bool
}

func stockRiskEnabled(p Policy) bool { return p.Entry != nil && p.Entry.StockRisk }

func named(id string) bool { return id != "" && strings.TrimSpace(id) == id }

func newLimits(p Policy, s Snapshot, books []Statement, owners map[string]Attribution) (*limits, error) {
	if !named(p.ID) || !named(p.ComparisonBasis) || p.RemainingRiskMicros < 0 {
		return nil, errors.New("invalid allocation policy")
	}
	venue := func(v VenueCapital, capMicros int64) []*limit {
		return []*limit{{"venue_cash", v.Balance.AvailableMicros},
			{"venue_limit", max(0, capMicros-v.PendingMicros-v.DeployedMicros)}}
	}
	l := &limits{
		budget: limit{"portfolio_after_reserve", s.UncommittedMicros},
		risk:   limit{"remaining_risk", p.RemainingRiskMicros},
		venue: map[Venue][]*limit{
			Stocks: venue(s.Stocks, p.Budget.StockLimitMicros),
			Kalshi: venue(s.Kalshi, p.Budget.KalshiLimitMicros),
		},
		strategy: make(map[string]*limit), group: make(map[string]*limit),
		instrument: make(map[Instrument][]*limit), committed: make(map[string]bool),
	}
	if e := p.Entry; e != nil {
		if min(e.TradeMicros, e.RiskMicros, e.SettledMicros) < 0 {
			return nil, errors.New("invalid managed entry limit")
		}
		l.venue[Stocks] = append(l.venue[Stocks], &limit{"settled_cash", max(0, e.SettledMicros-s.Stocks.PendingMicros)})
		if e.StockRisk {
			// The commitment loop below subtracts retained stressed loss.
			l.risk.left = min(l.risk.left, e.RiskMicros)
		} else {
			headroom := e.RiskMicros
			for _, venue := range []VenueCapital{s.Stocks, s.Kalshi} {
				headroom = max(0, headroom-venue.PendingMicros-venue.DeployedMicros)
			}
			l.risk.left = min(l.risk.left, headroom)
		}
	}
	for id, n := range p.Strategies {
		if !named(id) || n < 0 {
			return nil, errors.New("invalid strategy limit")
		}
		l.strategy[id] = &limit{"strategy", n}
	}
	for id, n := range p.Groups {
		if !named(id) || n < 0 {
			return nil, errors.New("invalid correlation limit")
		}
		l.group[id] = &limit{"group/" + id, n}
	}
	for key, rule := range p.Instruments {
		if !named(key.Symbol) || l.venue[key.Venue] == nil || rule.LimitMicros < 0 || rule.Groups == nil {
			return nil, errors.New("invalid instrument rule")
		}
		buckets := []*limit{{"instrument", rule.LimitMicros}}
		for _, id := range slices.Sorted(slices.Values(rule.Groups)) {
			g := l.group[id]
			if g == nil || buckets[len(buckets)-1] == g {
				return nil, errors.New("missing or duplicate correlation group")
			}
			buckets = append(buckets, g)
		}
		l.instrument[key] = buckets
	}
	// Reconcile already charged pending and deployed amounts to venue and
	// portfolio capacity. Charge each once to every applicable exposure cap.
	for _, book := range books {
		for _, c := range book.Commitments {
			a := owners[c.ID]
			buckets := l.instrument[Instrument{book.Venue, a.Symbol}]
			strategy := l.strategy[a.StrategyID]
			if !named(a.OpportunityID) || strategy == nil || buckets == nil {
				return nil, errors.New("unclassified paper commitment")
			}
			l.committed[a.OpportunityID] = true
			cost := c.PendingMicros + c.DeployedMicros
			for _, b := range append([]*limit{strategy}, buckets...) {
				b.left = max(0, b.left-cost)
			}
			if stockRiskEnabled(p) {
				if a.RiskMicros < 0 {
					return nil, errors.New("invalid commitment risk")
				}
				risk := cost
				if book.Venue == Stocks && a.RiskMicros > 0 {
					risk = a.RiskMicros
				}
				l.risk.left = max(0, l.risk.left-risk)
			}
		}
	}
	return l, nil
}

func instrument(m tradeproposal.Market) Instrument {
	if m.Venue == tradeproposal.AlpacaPaper {
		return Instrument{Stocks, m.Instrument}
	}
	return Instrument{Kalshi, m.Instrument}
}

func (l *limits) problem(p Policy, c Candidate, check tradeproposal.Decision) string {
	o, score := c.Proposal.Opportunity, c.Comparison
	rule, known := p.Instruments[instrument(o.Market)]
	switch {
	case check.Status != tradeproposal.Eligible:
		return check.Reason
	case p.Entry != nil && p.Entry.Reason != "":
		return p.Entry.Reason
	case p.Entry != nil && instrument(o.Market).Venue == Stocks && p.Entry.StockReason != "":
		return p.Entry.StockReason
	case l.committed[o.ID]:
		return "already_committed"
	case score.Opportunity != o || score.EvidenceID != c.Evidence.ID || score.Basis != p.ComparisonBasis:
		return "incomparable_evidence"
	case score.NetEdgeBPS <= 0:
		return "nonpositive_net_edge"
	case c.FeeQuoteID != c.Quote.ID || c.FeeBoundMicros < 0:
		return "invalid_fee_bound"
	case l.strategy[o.StrategyID] == nil:
		return "unknown_strategy"
	case !known || !rule.EntryAllowed:
		return "instrument_ineligible"
	case c.Proposal.Quantity.Nanos != 0 && !rule.Fractionable:
		return "fractional_ineligible"
	case stockRiskEnabled(p) && instrument(o.Market).Venue == Stocks &&
		(c.StockRiskMicros <= 0 || c.StockRiskMicros > c.Quote.AskMicros || c.Proposal.Plan.InvalidateAtMicros <= 0 || c.StockRiskMicros < c.Quote.AskMicros-c.Proposal.Plan.InvalidateAtMicros):
		return "invalid_stock_risk"
	}
	return ""
}

// Allocate reconciles one snapshot and rechecks every proposal at the same
// instant. Only comparable, actionable entries compete for shared capacity.
func Allocate(at time.Time, p Policy, books []Statement, owners map[string]Attribution, candidates []Candidate) (Plan, error) {
	return allocateBatch(at, p, books, owners, candidates, false)
}

// AllocatePaper keeps stock limit notionals exactly representable by the
// paper book. Both venues must use the same steps when ranking competitors.
func AllocatePaper(at time.Time, p Policy, books []Statement, owners map[string]Attribution, candidates []Candidate) (Plan, error) {
	return allocateBatch(at, p, books, owners, candidates, true)
}

func allocateBatch(at time.Time, p Policy, books []Statement, owners map[string]Attribution, candidates []Candidate, exactStock bool) (Plan, error) {
	s, err := Reconcile(p.Budget, books, at)
	if err != nil {
		return Plan{}, err
	}
	l, err := newLimits(p, s, books, owners)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{PolicyID: p.ID, Snapshot: s}
	seen := make(map[string]bool)
	quotes := make(map[tradeproposal.Market]tradeproposal.Quote)
	depth := make(map[tradeproposal.Market]*big.Int)
	for _, c := range candidates {
		o := c.Proposal.Opportunity
		if !named(o.ID) || seen[o.ID] {
			return Plan{}, errors.New("missing or duplicate opportunity ID")
		}
		seen[o.ID] = true
		check := tradeproposal.Evaluate(s.At, c.Proposal, c.Evidence, c.Quote)
		d := Allocation{Check: check, Comparison: c.Comparison, FeeQuoteID: c.FeeQuoteID, FeeBoundMicros: c.FeeBoundMicros}
		if stockRiskEnabled(p) && instrument(o.Market).Venue == Stocks {
			d.StockRiskMicros = c.StockRiskMicros
		}
		if reason := l.problem(p, c, check); reason != "" {
			d.Status, d.Reasons = "deferred", []string{reason}
		} else {
			quote := c.Quote
			quote.ObservedAt, quote.AvailableAt = quote.ObservedAt.UTC(), quote.AvailableAt.UTC()
			if q, ok := quotes[o.Market]; ok && q != quote {
				return Plan{}, errors.New("conflicting simultaneous quotes")
			}
			quotes[o.Market] = quote
			// The displayed level is shared even across strategies.
			depth[o.Market] = new(big.Int).Mul(big.NewInt(quote.AskQuantity), big.NewInt(nanos))
		}
		plan.Decisions = append(plan.Decisions, d)
	}
	slices.SortFunc(plan.Decisions, func(a, b Allocation) int {
		if n := cmp.Compare(a.Status, b.Status); n != 0 {
			return n
		}
		if a.Status == "" {
			if n := cmp.Compare(b.Comparison.NetEdgeBPS, a.Comparison.NetEdgeBPS); n != 0 {
				return n
			}
		}
		return cmp.Compare(a.Check.Proposal.Opportunity.ID, b.Check.Proposal.Opportunity.ID)
	})
	for i := range plan.Decisions {
		d := &plan.Decisions[i]
		if d.Status != "" {
			continue
		}
		o := d.Check.Proposal.Opportunity
		key := instrument(o.Market)
		costCaps := []*limit{&l.budget, l.strategy[o.StrategyID]}
		costCaps = append(costCaps, l.venue[key.Venue]...)
		costCaps = append(costCaps, l.instrument[key]...)
		step := int64(nanos)
		if key.Venue == Stocks && p.Instruments[key].Fractionable {
			step = 1
			if exactStock {
				// Quantity in billionths times price in microdollars must
				// divide evenly by one billion.
				gcd := new(big.Int).GCD(nil, nil, big.NewInt(nanos), big.NewInt(d.Check.Quote.AskMicros))
				step = nanos / gcd.Int64()
			}
		}
		if stockRiskEnabled(p) && key.Venue == Stocks {
			riskCaps := []*limit{&l.risk}
			if p.Entry != nil {
				riskCaps = append(riskCaps, &limit{"trade_risk", p.Entry.TradeMicros})
			}
			d.sizeStockRisk(costCaps, riskCaps, depth[o.Market], step)
			for _, cap := range costCaps {
				cap.left -= d.CostMicros
			}
			for _, cap := range riskCaps {
				cap.left -= d.RiskMicros
			}
		} else {
			// Keep the historical limit order for non-stock-risk allocations:
			// portfolio capital, remaining risk, strategy, per-trade risk,
			// venue cash and limits, then the instrument classification.
			caps := []*limit{&l.budget, &l.risk, l.strategy[o.StrategyID]}
			if p.Entry != nil {
				caps = append(caps, &limit{"trade_risk", p.Entry.TradeMicros})
			}
			caps = append(caps, l.venue[key.Venue]...)
			caps = append(caps, l.instrument[key]...)
			d.size(caps, depth[o.Market], step)
			if stockRiskEnabled(p) && d.Status != "deferred" {
				d.RiskMicros = d.CostMicros
			}
			for _, cap := range caps {
				cap.left -= d.CostMicros
			}
		}
		depth[o.Market].Sub(depth[o.Market], big.NewInt(quantityNanos(d.Quantity)))
		if key.Venue == Stocks {
			plan.StockMicros += d.CostMicros
		} else {
			plan.KalshiMicros += d.CostMicros
		}
	}
	if !s.Fits(plan.StockMicros, plan.KalshiMicros) {
		return Plan{}, errors.New("allocation exceeds reconciled capital")
	}
	plan.IdleMicros, plan.RemainingRiskMicros = l.budget.left, l.risk.left
	return plan, nil
}

const nanos = 1_000_000_000

func quantityNanos(q tradeproposal.Quantity) int64 { return q.Units*nanos + q.Nanos }

// StockLossMicros returns the retained stressed loss for one stock position.
// The share loss rounds up to whole microdollars and the order-wide fee is
// charged once, so a funded quantity can never understate its loss.
func StockLossMicros(perShare int64, quantity tradeproposal.Quantity, fee int64) (int64, bool) {
	if perShare <= 0 || fee < 0 || quantity.Units < 0 || quantity.Nanos < 0 || quantity.Nanos >= nanos ||
		quantity.Units > (math.MaxInt64-quantity.Nanos)/nanos {
		return 0, false
	}
	q := quantityNanos(quantity)
	if q <= 0 {
		return 0, false
	}
	value := new(big.Int).Mul(big.NewInt(perShare), big.NewInt(q))
	value.Add(value, big.NewInt(nanos-1))
	value.Quo(value, big.NewInt(nanos))
	value.Add(value, big.NewInt(fee))
	if !value.IsInt64() || value.Sign() <= 0 {
		return 0, false
	}
	return value.Int64(), true
}

func room(caps []*limit) int64 {
	left := caps[0].left
	for _, cap := range caps[1:] {
		left = min(left, cap.left)
	}
	return left
}

func affordableUnits(left, fee, perShare int64) int64 {
	if left < fee || perShare <= 0 {
		return 0
	}
	value := new(big.Int).Mul(big.NewInt(left-fee), big.NewInt(nanos))
	value.Quo(value, big.NewInt(perShare))
	if !value.IsInt64() {
		return math.MaxInt64
	}
	return value.Int64()
}

func appendLimitReason(reasons []string, caps []*limit, left int64) []string {
	for _, cap := range caps {
		if cap.left != left || slices.Contains(reasons, cap.name) {
			continue
		}
		reasons = append(reasons, cap.name)
	}
	return reasons
}

// sizeStockRisk keeps the full entry cost under capital controls while
// charging only a retained, conservative loss allowance to risk controls.
func (d *Allocation) sizeStockRisk(costCaps, riskCaps []*limit, depth *big.Int, step int64) {
	if len(costCaps) == 0 || len(riskCaps) == 0 {
		d.Status, d.Reasons = "deferred", []string{"invalid_stock_risk"}
		return
	}
	ask := d.Check.Quote.AskMicros
	if ask <= 0 || d.StockRiskMicros <= 0 {
		d.Status, d.Reasons = "deferred", []string{"invalid_stock_risk"}
		return
	}
	request := quantityNanos(d.Check.Proposal.Quantity)
	q := request
	if depth.Cmp(big.NewInt(q)) < 0 {
		q = depth.Int64()
	}
	costRoom, riskRoom := room(costCaps), room(riskCaps)
	costUnits := affordableUnits(costRoom, d.FeeBoundMicros, ask)
	riskUnits := affordableUnits(riskRoom, d.FeeBoundMicros, d.StockRiskMicros)
	if costUnits < q {
		q = costUnits
		d.Reasons = appendLimitReason(d.Reasons, costCaps, costRoom)
	}
	if riskUnits < q {
		q = riskUnits
		d.Reasons = appendLimitReason(d.Reasons, riskCaps, riskRoom)
	}
	if q < request && depth.Cmp(big.NewInt(q)) == 0 {
		d.Reasons = append(d.Reasons, "shared_depth")
	}
	if step > 1 && step < nanos && q%step != 0 {
		d.Reasons = append(d.Reasons, "stock_cost_precision")
	}
	q -= q % step
	if q == 0 {
		d.Status = "deferred"
		return
	}
	quantity := tradeproposal.Quantity{Units: q / nanos, Nanos: q % nanos}
	risk, ok := StockLossMicros(d.StockRiskMicros, quantity, d.FeeBoundMicros)
	if !ok || risk > riskRoom {
		d.Status, d.Reasons = "deferred", append(d.Reasons, "invalid_stock_risk")
		return
	}
	notional := new(big.Int).Mul(big.NewInt(q), big.NewInt(ask))
	if notional.Cmp(big.NewInt(1_000_000*nanos)) < 0 {
		d.Status = "deferred"
		d.Reasons = append(d.Reasons, "minimum_stock_order")
		return
	}
	notional.Add(notional, big.NewInt(nanos-1))
	cost := notional.Quo(notional, big.NewInt(nanos)).Int64() + d.FeeBoundMicros
	if cost > costRoom {
		d.Status, d.Reasons = "deferred", append(d.Reasons, "invalid_stock_risk")
		return
	}
	d.Quantity, d.CostMicros, d.RiskMicros = quantity, cost, risk
	d.Status = "reduced"
	if q == request {
		d.Status, d.Reasons = "allocated", []string{"request_met"}
	}
}

// size floors quantity to the venue step, then charges the ceiling of
// notional. Intermediate products can exceed int64 even for valid inputs.
func (d *Allocation) size(caps []*limit, depth *big.Int, step int64) {
	room := caps[0].left
	for _, c := range caps {
		room = min(room, c.left)
	}
	ask := big.NewInt(d.Check.Quote.AskMicros)
	if d.Check.Proposal.PostOnly {
		ask.SetInt64(d.Check.Proposal.MaxPriceMicros)
	}
	request := quantityNanos(d.Check.Proposal.Quantity)
	q := request
	if depth.Cmp(big.NewInt(q)) < 0 {
		q = depth.Int64()
	}
	affordable := new(big.Int).Mul(big.NewInt(max(0, room-d.FeeBoundMicros)), big.NewInt(nanos))
	affordable.Quo(affordable, ask)
	if affordable.Cmp(big.NewInt(q)) <= 0 && affordable.Cmp(big.NewInt(request)) < 0 {
		q = affordable.Int64()
		for _, c := range caps {
			if c.left == room {
				d.Reasons = append(d.Reasons, c.name)
			}
		}
	}
	if q < request && depth.Cmp(big.NewInt(q)) == 0 {
		d.Reasons = append(d.Reasons, "shared_depth")
	}
	if step > 1 && step < nanos && q%step != 0 {
		d.Reasons = append(d.Reasons, "stock_cost_precision")
	}
	q -= q % step
	notional := new(big.Int).Mul(big.NewInt(q), ask)
	if q == 0 {
		d.Status = "deferred"
		return
	}
	if d.Check.Quote.Market.Venue == tradeproposal.AlpacaPaper && notional.Cmp(big.NewInt(1_000_000*nanos)) < 0 {
		d.Status = "deferred"
		d.Reasons = append(d.Reasons, "minimum_stock_order")
		return
	}
	d.Quantity = tradeproposal.Quantity{Units: q / nanos, Nanos: q % nanos}
	notional.Add(notional, big.NewInt(nanos-1))
	d.CostMicros = notional.Quo(notional, big.NewInt(nanos)).Int64() + d.FeeBoundMicros
	d.Status = "reduced"
	if q == request {
		d.Status, d.Reasons = "allocated", []string{"request_met"}
	}
}
