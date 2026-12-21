package account

import (
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
)

var (
	// ErrBookConflict means the retained book changed; reload before a new command.
	ErrBookConflict = errors.New("capped book version or command conflicts")
	// ErrBookNotFound means the named local paper book has not been created.
	ErrBookNotFound = errors.New("capped paper book not found")
	bookID          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	bookNumber      = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,9})?$`)
)

// CappedConfig binds this ledger to one expected paper account. Opening capital
// and the deposit schedule belong to this book, independently of broker cash.
type CappedConfig struct {
	ID, BrokerAccountID string
	// SharedParent makes this a deliberately bounded logical cash slice of a
	// pre-existing paper account book. Storage verifies that parent separately.
	SharedParent               string `json:",omitempty"`
	Type                       Type
	OpenedAt                   time.Time
	OpeningCash, DepositAmount string
	EveryWeeks                 int
	FundingMode                string `json:",omitempty"`
	// BorrowRates declares an annual borrow rate (decimal fraction, so
	// "0.05" is 5% per year) per symbol for short positions (Epic L #256).
	// Omitempty: books without shorts keep their original config bytes. A
	// symbol absent here has no borrow terms: new shorts in it are refused
	// at admission, and existing shorts accrue nothing.
	BorrowRates map[string]string `json:",omitempty"`
	// FinancingRate optionally declares an annual financing rate (decimal
	// fraction) charged on debit (negative settled) cash balances (#257),
	// ACT/365 over whole civil days, as its own cost line distinct from
	// borrow fees. Empty means no financing interest accrues.
	FinancingRate string `json:",omitempty"`
	// MaxGrossLeverage optionally declares the gross-exposure ceiling as a
	// multiple of equity (decimal, e.g. "1.5"). Empty keeps the legacy 1.0
	// risk limit. Above 1.0 requires a margin book; the margin account
	// rules (initial/maintenance/intraday) still bound every trade.
	MaxGrossLeverage string `json:",omitempty"`
}

// BookOrder reserves a simple day limit order before any broker POST. Fee is
// a conservative total fee reserve. Only these recorded client IDs own fills.
type BookOrder struct {
	ReduceOnly                             bool
	ID, Symbol, Quantity, Limit, Side, Fee string
	AllocationID, SleeveID, StrategyID     string
	At                                     time.Time
}

// ManagedOrderTerms is a retained, fixed ceiling for an approved main-paper
// entry. It is intentionally a command sidecar rather than part of BookOrder:
// broker retries must keep the ordinary order identity unchanged.
//
// The terms may only relax the legacy incubation pool for a shared cash child
// after the portfolio supervisor has bound the exact allocation. They never
// grant authority, loosen exits, or apply to a general-purpose reservation.
type ManagedOrderTerms struct {
	PortfolioID, PolicyVersion                                 string
	StockLimitMicros, StrategyLimitMicros, PositionLimitMicros int64
}

// BookFill binds one immutable venue activity to its reserved client/venue IDs.
// Raw evidence remains in the existing Alpaca journal; SourceSHA256 binds it.
type BookFill struct {
	ID, OrderID, VenueOrderID, Symbol, Quantity, Price, Fee, Side, SourceSHA256 string
	At                                                                          time.Time
}

// BookCommand is one ordered journal event. At is the local application clock;
// fills and deposits keep their original economic clocks in separate fields.
type BookCommand struct {
	Qualification                           *forward.Assessment `json:",omitempty"`
	ID, Kind, OrderID, VenueOrderID, Amount string
	At, EffectiveAt                         time.Time
	Order                                   *BookOrder
	Fill                                    *BookFill
	Marks                                   map[string]string
	Rebalance                               *allocation.RebalanceRequest
	RiskControl                             *risk.Control
	Incubation                              *IncubationPlan    `json:",omitempty"`
	ReviewDeclaration                       *ReviewDeclaration `json:",omitempty"`
	Review                                  *StrategyReview    `json:",omitempty"`
	ModelFill                               *IncubationFill    `json:",omitempty"`
	RiskCheckpoint                          *RiskCheckpoint    `json:",omitempty"`
	OwnerAction                             *OwnerBookAction   `json:",omitempty"`
	Managed                                 *ManagedOrderTerms `json:",omitempty"`
}

// CappedState is a bounded replay projection of the immutable command history.
// Version counts original commands, including archived risk observations.
type CappedState struct {
	Config  CappedConfig
	Version int64
	Events  []BookCommand
}

// CappedSnapshot reports the book alone. Pending orders consume capacity even
// after an ambiguous submission. No field imports Alpaca's buying power.
type CappedSnapshot struct {
	Cash, SettledCash, Equity string
	Positions                 map[string]string
	Pending                   []BookOrder
	Deposits                  int
	Halted                    bool
	Risk                      risk.State
	Distribution              *allocation.Distribution
	// BorrowFees is the cumulative borrow cost accrued on short positions
	// through the snapshot clock (Epic L #256), omitted when no short ever
	// accrued. It is already deducted from Cash/Equity; this line keeps it
	// visible as its own cost, distinct from fill fees.
	BorrowFees         string            `json:",omitempty"`
	BorrowFeesBySymbol map[string]string `json:",omitempty"`
	// FinancingInterest is the cumulative margin financing interest accrued
	// on debit balances through the snapshot clock (#257), omitted when no
	// debit ever accrued. Already deducted from Cash/Equity.
	FinancingInterest string `json:",omitempty"`
}
type openOrder struct {
	order       BookOrder
	managed     *ManagedOrderTerms
	venue       string
	filled, fee *big.Rat
	released    bool
}
type bookReplay struct {
	reviews      map[string]reviewLifecycle
	reviewScales map[string]string
	sleeves      map[string]allocation.Sleeve
	targets      map[string]allocation.TargetDecision
	funds        *Book
	positions    map[string]*big.Rat
	orders       map[string]*openOrder
	deposits     int
	halted       bool
	risk         risk.State
	distribution *allocation.Distribution
	// Borrow accrual state rebuilt deterministically by rebuildFinancial:
	// per-symbol last-accrual civil dates and fee totals (Epic L #256).
	borrowFees     *big.Rat
	borrowBySymbol map[string]*big.Rat
	borrowClocks   map[string]time.Time
	financingFees  *big.Rat
	financingClock time.Time
	// credits are the sale credits unsettled at financingClock. Later commands
	// release them from funds; a read still needs their settlement dates.
	credits []credit
}

func bookRat(s string) (*big.Rat, error) {
	if !bookNumber.MatchString(s) {
		return nil, errors.New("invalid book decimal")
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, errors.New("invalid book decimal")
	}
	return r, nil
}

// SyntheticSchedule is simulated scheduled funding. Empty legacy configs retain
// this behavior and their original JSON bytes; do not normalize them on read.
const SyntheticSchedule = "synthetic_schedule"

// OwnerReceipts accepts only confirmed, owner-recorded cash receipts. It is an
// immutable creation-time choice, never a relabelling of a synthetic book.
const OwnerReceipts = "owner_receipts"

// BalanceFunded sizes from the paper account's equity, read at each cycle and
// recorded in the rebalance (allocation.AccountBalance), instead of a fixed
// opening amount and deposits. A shared cash slice can record a single
// SharedAllocation before use. It never takes scheduled deposits.
// The ledger bounds every order with its own cash, and sizing
// uses the lower of the reading and the ledger's equity. It never reads
// buying power or margin.
const BalanceFunded = "account_balance"

// Equal reports whether two configs are semantically identical, including
// borrow terms. CappedConfig is not comparable with == because BorrowRates
// is a map.
func (c CappedConfig) Equal(other CappedConfig) bool {
	return c.ID == other.ID && c.BrokerAccountID == other.BrokerAccountID && c.Type == other.Type &&
		c.OpenedAt.Equal(other.OpenedAt) && c.OpeningCash == other.OpeningCash && c.DepositAmount == other.DepositAmount &&
		c.EveryWeeks == other.EveryWeeks && c.FundingMode == other.FundingMode && c.SharedParent == other.SharedParent && maps.Equal(c.BorrowRates, other.BorrowRates) &&
		c.FinancingRate == other.FinancingRate && c.MaxGrossLeverage == other.MaxGrossLeverage
}

func (c CappedConfig) validate() error {
	if c.FundingMode != "" && c.FundingMode != SyntheticSchedule && c.FundingMode != OwnerReceipts && c.FundingMode != BalanceFunded {
		return errors.New("invalid capped book funding mode")
	}
	if c.FundingMode == OwnerReceipts && (c.OpeningCash != "2000" || c.DepositAmount != "500" || c.EveryWeeks != 2) {
		return errors.New("owner receipt book requires fixed 2000 opening cash and 500 biweekly terms")
	}
	balance := c.FundingMode == BalanceFunded
	if c.SharedParent != "" && (!balance || c.SharedParent == c.ID || !bookID.MatchString(c.SharedParent)) {
		return errors.New("shared paper book requires a distinct account balance parent")
	}
	if balance && (c.Type != Cash || c.DepositAmount != "0" || c.EveryWeeks != 0 || c.MaxGrossLeverage != "" || c.FinancingRate != "" || len(c.BorrowRates) > 0) {
		return errors.New("account balance book requires a cash book with no deposits, leverage, financing or borrowing")
	}
	a, e := bookRat(c.OpeningCash)
	d, de := bookRat(c.DepositAmount)
	if !bookID.MatchString(c.ID) || !bookID.MatchString(c.BrokerAccountID) || !c.Type.Valid() || c.Type == "" || c.OpenedAt.IsZero() || c.OpenedAt.Year() < 1900 || e != nil || de != nil || a.Sign() <= 0 || !balance && (d.Sign() <= 0 || c.EveryWeeks < 1 || c.EveryWeeks > 52) {
		return errors.New("invalid capped book configuration")
	}
	for symbol, rateText := range c.BorrowRates {
		rate, err := bookRat(rateText)
		if !bookSymbol.MatchString(symbol) || err != nil || rate.Sign() < 0 {
			return errors.New("invalid capped book borrow terms")
		}
	}
	if c.FinancingRate != "" {
		rate, err := bookRat(c.FinancingRate)
		if err != nil || rate.Sign() < 0 {
			return errors.New("invalid capped book financing rate")
		}
	}
	if c.MaxGrossLeverage != "" {
		ceiling, err := bookRat(c.MaxGrossLeverage)
		if err != nil || ceiling.Sign() <= 0 {
			return errors.New("invalid capped book gross leverage ceiling")
		}
		if c.Type == Cash && ceiling.Cmp(big.NewRat(1, 1)) > 0 {
			return errors.New("gross leverage above 1.0 requires a margin book")
		}
	}
	return nil
}

// NewCappedState creates the declared book without issuing orders or funding the venue.
func NewCappedState(c CappedConfig) (CappedState, error) {
	c.OpenedAt = c.OpenedAt.UTC()
	if e := c.validate(); e != nil {
		return CappedState{}, e
	}
	return CappedState{Config: c, Events: []BookCommand{}}, nil
}

// A replay asks for this zone several times an event, and loading it is slow.
var newYork, _ = time.LoadLocation("America/New_York")

func civil(at time.Time) time.Time {
	local := at.In(newYork)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// marks prices every held position. A closed position keeps its zero entry in
// the replay but has no value, so a missing price for it is not an error.
func marks(ps map[string]*big.Rat, prices map[string]string) ([]Position, error) {
	out := []Position{}
	keys := []string{}
	for a := range ps {
		keys = append(keys, a)
	}
	slices.Sort(keys)
	for _, a := range keys {
		if ps[a].Sign() == 0 && prices[a] == "" {
			continue
		}
		p, e := bookRat(prices[a])
		if e != nil || p.Sign() <= 0 {
			return nil, errors.New("missing positive book mark")
		}
		out = append(out, Position{Asset: a, Quantity: new(big.Rat).Set(ps[a]), Price: p})
	}
	return out, nil
}
func applyTrade(b *Book, ps map[string]*big.Rat, o BookOrder, qty, price, fee *big.Rat, prices map[string]string, at time.Time) error {
	if _, ok := ps[o.Symbol]; !ok {
		ps[o.Symbol] = new(big.Rat)
	}
	copyPrices := map[string]string{}
	for a, p := range prices {
		copyPrices[a] = p
	}
	copyPrices[o.Symbol] = price.FloatString(9)
	positions, e := marks(ps, copyPrices)
	if e != nil {
		return e
	}
	q := new(big.Rat).Set(qty)
	if o.Side == "sell" {
		q.Neg(q)
	}
	day := civil(at)
	b.Advance(day)
	code := b.Execute(positions, Trade{Asset: o.Symbol, Quantity: q, Price: price, Fee: fee}, Overnight, day, SettlementDate(day))
	if code != "" {
		return errors.New(string(code))
	}
	ps[o.Symbol].Add(ps[o.Symbol], q)
	return nil
}
func clonePositions(ps map[string]*big.Rat) map[string]*big.Rat {
	out := map[string]*big.Rat{}
	for k, v := range ps {
		out[k] = new(big.Rat).Set(v)
	}
	return out
}

// cloneBook preserves unsettled credits while checking reservations on a copy.
func cloneBook(b *Book) *Book {
	c := &Book{kind: b.kind, cash: b.Cash()}
	for _, v := range b.credits {
		c.credits = append(c.credits, credit{v.date, new(big.Rat).Set(v.amount)})
	}
	return c
}

// checkReservations never treats another unfilled order as funding or a
// completed reduction. Fees and adverse limit-to-mark gaps consume capacity
// first. Actual holdings remain in the risk book; only the part of each pending order that exceeds independently
// reserved reductions adds a separate exposure leg. Separate legs cannot net.
func checkReservations(r *bookReplay, prices map[string]string, at time.Time) error {
	b := cloneBook(r.funds)
	ps := clonePositions(r.positions)
	ids := []string{}
	for id := range r.orders {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	capitalReserve := new(big.Rat)
	for _, id := range ids {
		o := r.orders[id]
		q, _ := bookRat(o.order.Quantity)
		q.Sub(q, o.filled)
		if o.released || q.Sign() == 0 {
			continue
		}
		fee, _ := bookRat(o.order.Fee)
		fee.Sub(fee, o.fee)
		if fee.Sign() < 0 {
			return errors.New("fee reserve exceeded")
		}
		capitalReserve.Add(capitalReserve, fee)
		limit, _ := bookRat(o.order.Limit)
		mark, err := bookRat(prices[o.order.Symbol])
		if err != nil || mark.Sign() <= 0 {
			return errors.New("missing positive pending-order mark")
		}
		adverse := new(big.Rat).Sub(limit, mark)
		if o.order.Side == "sell" {
			adverse.Neg(adverse)
		}
		if adverse.Sign() > 0 {
			capitalReserve.Add(capitalReserve, new(big.Rat).Mul(q, adverse))
		}
	}
	b.AddCash(new(big.Rat).Neg(capitalReserve))
	remainingLong, remainingShort := map[string]*big.Rat{}, map[string]*big.Rat{}
	for asset, q := range r.positions {
		if q.Sign() > 0 {
			remainingLong[asset] = new(big.Rat).Set(q)
		} else if q.Sign() < 0 {
			remainingShort[asset] = new(big.Rat).Neg(q)
		}
	}
	reservationMarks := map[string]string{}
	for a, p := range prices {
		reservationMarks[a] = p
	}
	for _, id := range ids {
		o := r.orders[id]
		q, _ := bookRat(o.order.Quantity)
		q.Sub(q, o.filled)
		if o.released || q.Sign() == 0 {
			continue
		}
		price, _ := bookRat(o.order.Limit)
		fee, _ := bookRat(o.order.Fee)
		fee.Sub(fee, o.fee)
		// Each order must also be executable without any other pending fill.
		if err := applyTrade(cloneBook(r.funds), clonePositions(r.positions), o.order, q, price, fee, prices, at); err != nil {
			return err
		}
		reductions := remainingLong
		if o.order.Side == "buy" {
			reductions = remainingShort
		}
		if available := reductions[o.order.Symbol]; available != nil {
			reduce := new(big.Rat).Set(q)
			if reduce.Cmp(available) > 0 {
				reduce.Set(available)
			}
			q.Sub(q, reduce)
			available.Sub(available, reduce)
		}
		if q.Sign() == 0 {
			continue
		}
		leg := o.order
		leg.Symbol = "pending:" + id
		riskPrice := new(big.Rat).Set(price)
		mark, _ := bookRat(prices[o.order.Symbol])
		if riskPrice.Cmp(mark) < 0 {
			riskPrice.Set(mark)
		}
		reservationMarks[leg.Symbol] = riskPrice.FloatString(9)
		if err := applyTrade(b, ps, leg, q, riskPrice, new(big.Rat), reservationMarks, at); err != nil {
			return err
		}
	}
	return nil
}

func replay(s CappedState) (*bookReplay, error) {
	if e := s.Config.validate(); e != nil {
		return nil, e
	}
	if s.Version != CappedPrefix(s, len(s.Events)).Version || len(s.Events) > 4096 {
		return nil, errors.New("invalid book history size")
	}
	cash, _ := bookRat(s.Config.OpeningCash)
	r := &bookReplay{funds: New(s.Config.Type, cash), positions: map[string]*big.Rat{}, orders: map[string]*openOrder{}, borrowFees: new(big.Rat), borrowBySymbol: map[string]*big.Rat{}, borrowClocks: map[string]time.Time{}, financingFees: new(big.Rat)}
	ids := map[string]bool{}
	last := s.Config.OpenedAt
	financialEvents := []BookCommand{}
	var version int64
	for _, c := range s.Events {
		if c.RiskCheckpoint != nil && c.Kind != "risk_checkpoint" || c.Qualification != nil && c.Kind != "qualification" || c.ReviewDeclaration != nil && c.Kind != "review_declare" || c.Review != nil && c.Kind != "strategy_review" || c.Incubation != nil && !IsStrategyPlan(c) || c.ModelFill != nil && c.Kind != "fill" || c.Managed != nil && c.Kind != "reserve" {
			return nil, errors.New("book payload differs from event kind")
		}
		if c.ID == "" || len(c.ID) > 128 || ids[c.ID] || c.At.Before(last) || c.At.IsZero() {
			return nil, ErrBookConflict
		}
		if c.OwnerAction != nil {
			if e := validateOwnerEvent(s.Config, c, version); e != nil {
				return nil, e
			}
		}
		version += CappedCommandCount(c)
		ids[c.ID] = true
		last = c.At
		r.funds.Advance(civil(c.At))
		switch c.Kind {
		case "deposit":
			if s.Config.FundingMode == OwnerReceipts && c.OwnerAction == nil {
				return nil, errors.New("owner receipt book refuses unconfirmed scheduled funding")
			}
			if c.OwnerAction != nil {
				for _, prior := range financialEvents {
					if prior.Kind == "deposit" && prior.OwnerAction != nil && prior.OwnerAction.Source == c.OwnerAction.Source {
						return nil, ErrBookConflict
					}
				}
			}
			due, e := s.Config.DueDeposits(c.At)
			if e != nil {
				return nil, e
			}
			// A shared child may allocate additional existing cash exactly
			// once, before its first observation or order. Keep the event in
			// financial replay without counting it as a scheduled deposit.
			shared := s.Config.SharedParent != "" && version == 1 && validSharedAllocation(s.Config, c)
			match := shared
			for _, d := range due {
				if d.ID == c.ID && d.Amount == c.Amount && (d.EffectiveAt.Equal(c.EffectiveAt) || c.OwnerAction != nil && !c.EffectiveAt.Before(d.EffectiveAt) && !c.EffectiveAt.After(c.At)) {
					match = true
				}
			}
			if !match {
				return nil, errors.New("unscheduled capital flow")
			}
			financialEvents = append(financialEvents, c)
			if err := rebuildFinancial(r, s.Config, financialEvents, c.At); err != nil {
				return nil, err
			}
			if !shared {
				r.deposits++
			}
		case "risk_checkpoint":
			if err := validateRiskCheckpoint(c); err != nil {
				return nil, err
			}
			r.risk = c.RiskCheckpoint.State
			r.risk.Breakers = maps.Clone(r.risk.Breakers)
			r.risk.Retired = maps.Clone(r.risk.Retired)
		case "risk_observe":
			if e := observePortfolio(s.Config, r, c.Marks, c.At); e != nil {
				return nil, e
			}
		case "risk_control":
			if c.RiskControl == nil {
				return nil, errors.New("missing risk control")
			}
			if c.Marks != nil {
				if e := observePortfolio(s.Config, r, c.Marks, c.At); e != nil {
					return nil, e
				}
			}
			var e error
			r.risk, e = risk.ApplyControl(r.risk, *c.RiskControl)
			if e != nil {
				return nil, e
			}
			if c.RiskControl.Action == "owner_clear_halt" {
				r.halted = false
			}
		case "review_declare":
			if e := validateReviewDeclaration(s, c, r.sleeves); e != nil {
				return nil, e
			}
		case "strategy_review":
			if e := replayStrategyReview(s, c, r); e != nil {
				return nil, e
			}
		case "qualification":
			if e := replayQualification(s, c, r); e != nil {
				return nil, e
			}
		case "incubation_plan", "qualification_plan":
			if e := validateIncubationPlan(s, c); e != nil {
				return nil, e
			}
		case "rebalance":
			if c.Rebalance == nil || c.Rebalance.ID != c.ID || !c.Rebalance.At.Equal(c.At) {
				return nil, errors.New("invalid rebalance command")
			}
			if e := checkIncubationRebalance(s, c); e != nil {
				return nil, e
			}
			if e := CheckRebalanceBalance(s.Config, *c.Rebalance); e != nil {
				return nil, e
			}
			if e := observePortfolio(s.Config, r, c.Marks, c.At); e != nil {
				return nil, e
			}
			if e := retainPortfolioRoster(r, *c.Rebalance); e != nil {
				return nil, e
			}
			request, snapshot := reviewSizing(s, c, r)
			v, e := allocation.Distribute(request, snapshot)
			if e != nil {
				return nil, e
			}
			r.distribution = &v
			r.reviewScales = snapshot.BudgetScales
			if r.targets == nil {
				r.targets = map[string]allocation.TargetDecision{}
			}
			for _, t := range c.Rebalance.Targets {
				if !t.Decision.KeepPositions && !t.Decision.HoldExposure {
					r.targets[t.SleeveID] = t.Decision
				}
			}
		case "reserve", "portfolio_reserve":
			if c.Order == nil {
				return nil, errors.New("book halted or missing order")
			}
			o := *c.Order
			q, qe := bookRat(o.Quantity)
			p, pe := bookRat(o.Limit)
			_, fe := bookRat(o.Fee)
			if !bookID.MatchString(o.ID) || !bookSymbol.MatchString(o.Symbol) || qe != nil || pe != nil || fe != nil || q.Sign() <= 0 || p.Sign() <= 0 || (o.Side != "buy" && o.Side != "sell") || !o.At.Equal(c.At) || r.orders[o.ID] != nil {
				return nil, errors.New("invalid book order")
			}
			if c.Managed != nil {
				if e := validateManagedOrder(s.Config, o, *c.Managed); e != nil {
					return nil, e
				}
			}
			// A halt stops new exposure. A sleeve can still reduce what it holds.
			if r.halted && c.Kind == "reserve" && !(o.ReduceOnly && reducesHolding(r, o)) {
				return nil, errors.New("book halted or missing order")
			}
			r.orders[o.ID] = &openOrder{order: o, managed: c.Managed, filled: new(big.Rat), fee: new(big.Rat)}
			if c.Managed != nil {
				if e := observePortfolio(s.Config, r, c.Marks, c.At); e != nil {
					return nil, e
				}
				if e := checkPortfolioRisk(s.Config, r, o, c.Marks, c.Managed); e != nil {
					return nil, e
				}
			}
			if c.Kind == "portfolio_reserve" {
				if e := checkSizedOrder(r, o); e != nil {
					return nil, e
				}
				if e := checkIncubationOrder(s, c); e != nil {
					return nil, e
				}
				if e := observePortfolio(s.Config, r, c.Marks, c.At); e != nil {
					return nil, e
				}
				if e := checkPortfolioRisk(s.Config, r, o, c.Marks, c.Managed); e != nil {
					return nil, e
				}
			}
			if e := checkReservations(r, c.Marks, c.At); e != nil {
				return nil, e
			}
		case "bind":
			o := r.orders[c.OrderID]
			if o == nil || c.VenueOrderID == "" || o.venue != "" && o.venue != c.VenueOrderID {
				return nil, ErrBookConflict
			}
			for id, v := range r.orders {
				if id != c.OrderID && v.venue == c.VenueOrderID {
					return nil, ErrBookConflict
				}
			}
			o.venue = c.VenueOrderID
		case "fill":
			if c.Fill == nil {
				return nil, errors.New("missing fill")
			}
			f := *c.Fill
			if e := validateIncubationFill(s, c); e != nil {
				return nil, e
			}
			o := r.orders[f.OrderID]
			q, qe := bookRat(f.Quantity)
			p, pe := bookRat(f.Price)
			fee, fe := bookRat(f.Fee)
			if o == nil || o.released || f.ID != c.ID || o.venue == "" || o.venue != f.VenueOrderID || f.Symbol != o.order.Symbol || f.Side != o.order.Side || f.At.Before(o.order.At) || f.At.After(c.At) || qe != nil || pe != nil || fe != nil || q.Sign() <= 0 || p.Sign() <= 0 || !hashText.MatchString(f.SourceSHA256) {
				return nil, errors.New("fill does not match owned order")
			}
			full, _ := bookRat(o.order.Quantity)
			limit, _ := bookRat(o.order.Limit)
			reserve, _ := bookRat(o.order.Fee)
			if new(big.Rat).Add(o.filled, q).Cmp(full) > 0 || new(big.Rat).Add(o.fee, fee).Cmp(reserve) > 0 || o.order.Side == "buy" && p.Cmp(limit) > 0 || o.order.Side == "sell" && p.Cmp(limit) < 0 {
				return nil, errors.New("fill exceeds reserved terms")
			}
			financialEvents = append(financialEvents, c)
			if err := rebuildFinancial(r, s.Config, financialEvents, c.At); err != nil {
				return nil, err
			}
			o.filled.Add(o.filled, q)
			o.fee.Add(o.fee, fee)
		case "reject":
			o := r.orders[c.OrderID]
			if o == nil || o.venue != "" || o.filled.Sign() != 0 {
				return nil, ErrBookConflict
			}
			o.released = true
		case "release":
			o := r.orders[c.OrderID]
			if o == nil || o.venue == "" || o.venue != c.VenueOrderID {
				return nil, ErrBookConflict
			}
			o.released = true
		case "halt":
			r.halted = true
			r.risk.Halted = true
		default:
			return nil, errors.New("unknown capped book event")
		}
	}
	return r, nil
}

var bookSymbol = regexp.MustCompile(`^[A-Z][A-Z0-9.-]{0,19}$`)

var hashText = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ApplyCappedCommand returns a detached replay projection. Retries retained in
// that projection are idempotent; the durable store checks archived originals
// before calling this function. A failed command never changes the input.
func ApplyCappedCommand(s CappedState, c BookCommand) (CappedState, error) {
	if s.Config.SharedParent != "" && (!sharedBookCommand(c) || c.ModelFill != nil) {
		return s, errors.New("shared paper book accepts only portfolio entry and protection commands")
	}
	// A checkpoint is a replay artifact, never a caller-supplied risk grant.
	if c.Kind == "risk_checkpoint" || c.RiskCheckpoint != nil {
		return s, errors.New("risk checkpoint is not a command")
	}
	if c.Qualification != nil && c.Kind != "qualification" || c.ReviewDeclaration != nil && c.Kind != "review_declare" || c.Review != nil && c.Kind != "strategy_review" || c.Incubation != nil && !IsStrategyPlan(c) || c.ModelFill != nil && c.Kind != "fill" || c.Managed != nil && c.Kind != "reserve" {
		return s, errors.New("book payload differs from event kind")
	}
	raw, e := json.Marshal(s)
	if e != nil {
		return s, e
	}
	var out CappedState
	if e = json.Unmarshal(raw, &out); e != nil {
		return s, e
	}
	for _, old := range out.Events {
		if old.ID == c.ID {
			if old.RiskCheckpoint != nil {
				old = old.RiskCheckpoint.Last
			}
			a, e := json.Marshal(old)
			if e != nil {
				return s, e
			}
			b, e := json.Marshal(c)
			if e != nil {
				return s, e
			}
			if string(a) != string(b) {
				return s, ErrBookConflict
			}
			return out, nil
		}
	}
	raw, e = json.Marshal(c)
	if e != nil {
		return s, e
	}
	var copied BookCommand
	if e = json.Unmarshal(raw, &copied); e != nil {
		return s, e
	}
	// Reconciliation discovers fills before it appends its next observation.
	// Free an exhausted legacy observation tail for financial/protective writes,
	// but never rewrite the prefix hash supplied by a review or qualification.
	protectiveWrite := slices.Contains([]string{"fill", "bind", "reject", "release", "halt", "risk_control", "deposit"}, c.Kind)
	if c.Kind == "risk_observe" || len(out.Events) == 4096 && protectiveWrite {
		out, e = compactTrailingRisk(out)
		if e != nil {
			return s, e
		}
	}
	out.Events = append(out.Events, copied)
	out.Version++
	if _, e = replay(out); e != nil {
		return s, e
	}
	return out, nil
}

// sharedBookCommand keeps a shared Alpaca account slice from becoming a
// second general-purpose allocator. The stock supervisor issues the two
// reservation forms below and its normal reconciliation and protection events.
func sharedBookCommand(c BookCommand) bool {
	switch c.Kind {
	case "deposit":
		return strings.HasPrefix(c.ID, "shared-")
	case "risk_observe", "bind", "reject", "fill", "release", "halt", "risk_control":
		return true
	case "reserve":
		if c.Order == nil || c.Order.AllocationID == "" || c.Order.SleeveID == "" || c.Order.StrategyID == "" {
			return false
		}
		if strings.HasPrefix(c.Order.ID, "entry-") {
			return c.Order.Side == "buy" && !c.Order.ReduceOnly
		}
		if strings.HasPrefix(c.Order.ID, "exit-") {
			return c.Order.Side == "sell" && c.Order.ReduceOnly
		}
		return false
	default:
		return false
	}
}

// SnapshotCapped marks only this book's owned positions and advances settlement.
func SnapshotCapped(s CappedState, prices map[string]string, at time.Time) (CappedSnapshot, error) {
	snap, _, _, err := SnapshotCappedExact(s, prices, at)
	return snap, err
}

// SnapshotCappedExact also returns detached trade-date and settled cash before
// formatting. Fractional fills can straddle a money boundary hidden by the
// nine-decimal display. Both balances come from the same replay as the snapshot.
func SnapshotCappedExact(s CappedState, prices map[string]string, at time.Time) (CappedSnapshot, *big.Rat, *big.Rat, error) {
	r, e := replay(s)
	if e != nil {
		return CappedSnapshot{}, nil, nil, e
	}
	if at.Before(s.Config.OpenedAt) || len(s.Events) > 0 && at.Before(s.Events[len(s.Events)-1].At) {
		return CappedSnapshot{}, nil, nil, errors.New("snapshot precedes book history")
	}
	// Borrow accrual through the snapshot clock (detached replay only; the
	// journal is unchanged). r is rebuilt per snapshot call.
	r.funds.credits = r.credits
	if r.borrowFees != nil {
		accrueBorrowWindow(r.funds, r.positions, s.Config.BorrowRates, r.borrowClocks, r.borrowBySymbol, r.borrowFees, prices, at)
	}
	if r.financingFees != nil {
		accrueFinancingWindow(r.funds, s.Config.FinancingRate, &r.financingClock, r.financingFees, at)
	}
	r.funds.Advance(civil(at))
	ps, e := marks(r.positions, prices)
	if e != nil {
		return CappedSnapshot{}, nil, nil, e
	}
	cash, settled := r.funds.Cash(), r.funds.Settled()
	out := CappedSnapshot{Cash: cash.FloatString(9), SettledCash: settled.FloatString(9), Equity: r.funds.Status(ps).Equity.FloatString(9), Positions: map[string]string{}, Pending: []BookOrder{}, Deposits: r.deposits, Halted: r.halted}
	if r.borrowFees != nil && r.borrowFees.Sign() > 0 {
		out.BorrowFees = r.borrowFees.FloatString(9)
		out.BorrowFeesBySymbol = map[string]string{}
		for symbol, fee := range r.borrowBySymbol {
			if fee.Sign() > 0 {
				out.BorrowFeesBySymbol[symbol] = fee.FloatString(9)
			}
		}
		if len(out.BorrowFeesBySymbol) == 0 {
			out.BorrowFeesBySymbol = nil
		}
	}
	if r.financingFees != nil && r.financingFees.Sign() > 0 {
		out.FinancingInterest = r.financingFees.FloatString(9)
	}
	out.Risk, out.Distribution = r.risk, r.distribution
	out.Halted = out.Halted || r.risk.Halted
	for a, q := range r.positions {
		out.Positions[a] = q.FloatString(9)
	}
	ids := []string{}
	for id := range r.orders {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		o := r.orders[id]
		q, _ := bookRat(o.order.Quantity)
		if !o.released && q.Cmp(o.filled) > 0 {
			out.Pending = append(out.Pending, o.order)
		}
	}
	return out, cash, settled, nil
}

// DueDeposits uses the same Friday 06:00 Chicago schedule as daily replay.
// These are schedule slots, not evidence of actual cash. In OwnerReceipts mode
// each slot needs its own confirmed receipt before it can become a deposit.
// The application event retains its effective time even when applied late.
func (c CappedConfig) DueDeposits(through time.Time) ([]BookCommand, error) {
	if e := c.validate(); e != nil {
		return nil, e
	}
	if c.FundingMode == BalanceFunded {
		return []BookCommand{}, nil
	}
	zone, e := time.LoadLocation("America/Chicago")
	if e != nil {
		return nil, e
	}
	local := c.OpenedAt.In(zone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 6, 0, 0, 0, zone)
	for day.Weekday() != time.Friday || day.Before(c.OpenedAt) {
		day = day.AddDate(0, 0, 1)
	}
	out := []BookCommand{}
	for !day.After(through) {
		out = append(out, BookCommand{ID: "deposit-" + day.Format(time.DateOnly), Kind: "deposit", Amount: c.DepositAmount, EffectiveAt: day.UTC(), At: through})
		day = day.AddDate(0, 0, 7*c.EveryWeeks)
	}
	return out, nil
}

// rebuildFinancial orders economic events independently of receipt/application
// order. A delayed venue fill cannot spend a later deposit; its reservation was
// already checked before POST. The append-only receipt stream remains intact.
// truncLedger9 truncates a non-negative amount to the ledger's 9-decimal
// rendering precision so accrued fees stay exact ledger decimals.
func truncLedger9(r *big.Rat) *big.Rat {
	scale := new(big.Rat).SetInt64(1000000000)
	scaled := new(big.Rat).Mul(r, scale)
	q := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	return new(big.Rat).SetFrac(q, big.NewInt(1000000000))
}

// accrueBorrowWindow debits borrow fees for whole civil days elapsed since
// each short symbol's last accrual clock, valued at marks (the previous
// financial event's marks in replay, the snapshot marks at read time). A
// symbol without declared terms or without a usable mark accrues nothing
// and keeps its clock, so a later mark accrues the full elapsed interval on
// the position then held. Deterministic in (events, marks): long-only books
// and books without rates are untouched.
func accrueBorrowWindow(funds *Book, positions map[string]*big.Rat, rates map[string]string, clocks map[string]time.Time, feesBySymbol map[string]*big.Rat, total *big.Rat, marks map[string]string, until time.Time) {
	if len(rates) == 0 || total == nil {
		return
	}
	end := civil(until)
	assets := make([]string, 0, len(positions))
	for asset := range positions {
		assets = append(assets, asset)
	}
	slices.Sort(assets)
	for _, asset := range assets {
		qty := positions[asset]
		if qty == nil || qty.Sign() >= 0 {
			continue
		}
		rateText, ok := rates[asset]
		if !ok {
			continue
		}
		rate, err := bookRat(rateText)
		if err != nil || rate.Sign() == 0 {
			continue
		}
		last, seen := clocks[asset]
		if !seen {
			clocks[asset] = end
			continue
		}
		days := int(end.Sub(last).Hours() / 24)
		if days <= 0 {
			continue
		}
		mark, err := bookRat(marks[asset])
		if err != nil || mark.Sign() <= 0 {
			continue
		}
		fee := new(big.Rat).Mul(new(big.Rat).Abs(qty), mark)
		fee.Mul(fee, rate)
		fee.Mul(fee, big.NewRat(int64(days), 365))
		fee = truncLedger9(fee)
		if fee.Sign() <= 0 {
			clocks[asset] = end
			continue
		}
		funds.AddCash(new(big.Rat).Neg(fee))
		if feesBySymbol[asset] == nil {
			feesBySymbol[asset] = new(big.Rat)
		}
		feesBySymbol[asset].Add(feesBySymbol[asset], fee)
		total.Add(total, fee)
		clocks[asset] = end
	}
}

// accrueFinancingWindow debits financing interest on a debit (negative
// settled cash) balance for whole civil days since the last financing
// clock, ACT/365 at the declared rate (#257). Applied after borrow accrual
// in each window, so financing accrues on the post-borrow settled balance.
// Call it before Advance, which forgets when a credit settled.
func accrueFinancingWindow(funds *Book, rateText string, clock *time.Time, total *big.Rat, until time.Time) {
	if rateText == "" || total == nil || clock == nil {
		return
	}
	rate, err := bookRat(rateText)
	if err != nil || rate.Sign() == 0 {
		return
	}
	end := civil(until)
	if clock.IsZero() {
		*clock = end
		return
	}
	if !end.After(*clock) {
		return
	}
	fee := new(big.Rat).Mul(funds.DebitDays(*clock, end), rate)
	fee.Mul(fee, big.NewRat(1, 365))
	fee = truncLedger9(fee)
	if fee.Sign() > 0 {
		funds.AddCash(new(big.Rat).Neg(fee))
		total.Add(total, fee)
	}
	*clock = end
}

func rebuildFinancial(r *bookReplay, cfg CappedConfig, events []BookCommand, through time.Time) error {
	ordered := slices.Clone(events)
	clock := func(c BookCommand) time.Time {
		if c.Kind == "fill" {
			return c.Fill.At
		}
		return c.EffectiveAt
	}
	slices.SortStableFunc(ordered, func(a, b BookCommand) int {
		if clock(a).Before(clock(b)) {
			return -1
		}
		if clock(a).After(clock(b)) {
			return 1
		}
		if a.Kind == "deposit" && b.Kind != "deposit" {
			return -1
		}
		if b.Kind == "deposit" && a.Kind != "deposit" {
			return 1
		}
		return 0
	})
	cash, _ := bookRat(cfg.OpeningCash)
	funds := New(cfg.Type, cash)
	positions := map[string]*big.Rat{}
	clocks := map[string]time.Time{}
	feesBySymbol := map[string]*big.Rat{}
	total := new(big.Rat)
	financingTotal := new(big.Rat)
	financingClock := civil(cfg.OpenedAt)
	var prevMarks map[string]string
	for _, event := range ordered {
		accrueBorrowWindow(funds, positions, cfg.BorrowRates, clocks, feesBySymbol, total, prevMarks, clock(event))
		accrueFinancingWindow(funds, cfg.FinancingRate, &financingClock, financingTotal, clock(event))
		if event.Kind == "deposit" {
			amount, _ := bookRat(event.Amount)
			funds.AddCash(amount)
			// A deposit carries no marks; shorts keep their last valuation.
			continue
		}
		f := event.Fill
		q, _ := bookRat(f.Quantity)
		p, _ := bookRat(f.Price)
		fee, _ := bookRat(f.Fee)
		o := BookOrder{Symbol: f.Symbol, Side: f.Side}
		if err := applyTrade(funds, positions, o, q, p, fee, event.Marks, f.At); err != nil {
			return err
		}
		if positions[f.Symbol].Sign() >= 0 {
			// Covered: a later short starts its own borrow clock.
			delete(clocks, f.Symbol)
		} else if _, seen := clocks[f.Symbol]; !seen {
			clocks[f.Symbol] = civil(clock(event))
		}
		if len(event.Marks) > 0 {
			prevMarks = event.Marks
		}
	}
	accrueBorrowWindow(funds, positions, cfg.BorrowRates, clocks, feesBySymbol, total, prevMarks, through)
	accrueFinancingWindow(funds, cfg.FinancingRate, &financingClock, financingTotal, through)
	funds.Advance(civil(through))
	r.funds = funds
	r.positions = positions
	r.borrowFees = total
	r.borrowBySymbol = feesBySymbol
	r.borrowClocks = clocks
	r.financingFees = financingTotal
	r.financingClock = financingClock
	r.credits = slices.Clone(funds.credits)
	return nil
}

// DefaultCappedConfig starts the intended $2,000 book with $500 biweekly flows.
func DefaultCappedConfig(id, broker string, kind Type, opened time.Time) CappedConfig {
	return CappedConfig{ID: id, BrokerAccountID: broker, Type: kind, OpenedAt: opened, OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2}
}
