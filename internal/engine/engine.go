// Package engine runs one strategy through trading days. On each session it
// asks the strategy for target weights from a point-in-time view, fills them
// at the next session's open with fees and slippage, applies splits and
// dividends to the holdings, and records cash, positions, equity and the
// daily return. The same code is meant to drive paper trading later.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// Scale is the number of decimal places results are rounded to when rendered.
// Arithmetic is exact until then.
const Scale = 12

// Version binds the accounting convention independently of strategy identity.
// v3 changed no accounting rule. It marked results produced after walk-forward
// gate runs began passing declared corporate actions to the book (#152).
// v4 keeps an unlevered buy that unsettled cash clipped pending until the cash
// settles, and records each such clip as a refusal (#161). v5 credits idle
// settled cash with a dated T-bill rate when a run is given one (#157); a run
// without a rate accrues nothing, exactly as v4 did. v6 pays that rate as
// the bill's money-market yield instead of its discount rate (#158), so the
// same rates credit slightly more interest than v5 did. v8 debits declared
// financing interest on debit balances and enforces a declared gross
// leverage ceiling at fills (#257); v7 debits declared
// borrow rates on short positions before each session's open and refuses
// short-increasing fills in symbols without terms (#256); a run without
// rates behaves exactly as v6 for long books. v8 was corrected in place (#267)
// for books with shorts or debits: cash interest excludes short proceeds, and
// financing stops when sale proceeds settle. Cash and unlevered long runs are
// unaffected, and a new version would stop their declared gates from running.
const Version = "daily-equity-receivables-v8"

var (
	ErrInvalidConfig = errors.New("invalid engine config")

	newYork      = mustZone("America/New_York")
	plainDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,12})?$`)
)

func mustZone(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

// CostModel prices a fill. Slippage moves the fill price against the trade by
// SlippageBps of the open; the fee is FeeBps of the fill's notional. Version
// names the model, so a result records which costs produced it.
type CostModel = executioncost.Model

// DefaultCost is the first cost model: no commission, as on Alpaca, and five
// basis points of slippage each way.
var DefaultCost = executioncost.Default()

// Config is one run. The engine reads bars through Source; the strategy sees
// only the views the engine builds. Sessions are the bar dates of Assets whose
// decision time falls within [Start, End]. The book opens at Start. Deposits,
// when set, schedule cash flows from then on.
type Config struct {
	Strategy    strategy.Strategy
	Source      strategy.BarSource
	Assets      []string
	Start, End  time.Time
	InitialCash string
	Cost        CostModel
	Deposits    *DepositSchedule
	Account     account.Type
	// Unlevered restricts targets to long-only gross <=1 and clips buys to
	// settled local cash including costs. Both account types then obey the same
	// funding rule; a fully invested target cannot borrow merely to pay slippage.
	Unlevered bool
	// SettlementDate overrides the default US equity T+1 calendar, for
	// exceptional clearing closures. It must return a later UTC civil date.
	SettlementDate func(time.Time) time.Time
	// CashRates, when set, credits positive settled cash, less the value of
	// any shorts, with interest before each session's open: the rate known at
	// the previous session's decision time, simple ACT/360 over the calendar
	// days since that session. Margin debits are not charged. A run without
	// it earns no interest.
	CashRates *marketdata.CashRates
	// BorrowRates declares an annual borrow rate (decimal fraction) per
	// asset for short positions (#256): ACT/365 over the calendar days since
	// the previous session, debited before the open at the previous close.
	// A non-nil map opts into borrow terms: short-increasing fills in assets
	// without terms are refused (an empty map refuses them all). A nil map
	// is the legacy behaviour — shorts fill per account rules with no
	// accrual and no borrow refusal — so existing runs are unchanged.
	BorrowRates map[string]string
	// FinancingRate optionally declares an annual financing rate (decimal
	// fraction) charged on negative settled cash before each session's
	// open, ACT/365 over the gap since the previous session, mirroring the
	// ledger (#257). Empty charges nothing.
	FinancingRate string
	// MaxGrossLeverage optionally declares the gross-exposure ceiling as a
	// multiple of equity at the open (#257). Fills that would push gross
	// above it (while increasing gross) are refused. Empty is unbounded
	// beyond the account rules and the unlevered restriction.
	MaxGrossLeverage string
}

// Position is a holding in shares, rendered to Scale places.
type Position struct {
	Asset  string `json:"asset"`
	Shares string `json:"shares"`
}

// Fill is one executed trade. DecidedOn is the session whose decision it
// carries out; Date is the later session whose open it filled at.
type Fill struct {
	Date      string `json:"date"`
	DecidedOn string `json:"decided_on"`
	Asset     string `json:"asset"`
	Shares    string `json:"shares"` // negative sells
	Open      string `json:"open"`
	Price     string `json:"price"`
	Fee       string `json:"fee"`
}

// Day is the book at one session's close. Deposited is the cash deposited
// before this session's open. Return is the session's time-weighted return,
// split at the open: the previous close to the book's value at the open, then
// that value plus the deposits to the close. TWR chains the returns from the
// start of the run, so deposits never count as profit.
type Day struct {
	Date       string     `json:"date"`
	DecidedAt  time.Time  `json:"decided_at"`
	Cash       string     `json:"cash"`
	Receivable string     `json:"dividend_receivable"`
	Equity     string     `json:"equity"`
	Deposited  string     `json:"deposited"`
	Return     string     `json:"return"`
	TWR        string     `json:"twr"`
	Positions  []Position `json:"positions"`
	// Interest is the cash interest credited before this session's open.
	Interest string `json:"cash_interest,omitempty"`
	// BorrowFees is the borrow cost debited before this session's open for
	// short positions held since the previous session (#256).
	BorrowFees string `json:"borrow_fees,omitempty"`
	// FinancingInterest is the margin financing interest debited before
	// this session's open on a debit settled balance (#257).
	FinancingInterest string        `json:"financing_interest,omitempty"`
	Decided           bool          `json:"decided"`
	Account           AccountStatus `json:"account"`
}

// AccountStatus is the capped book's cash and margin readback at the close.
type AccountStatus struct {
	EffectiveType        account.Type `json:"effective_type"`
	SettledCash          string       `json:"settled_cash"`
	UnsettledCash        string       `json:"unsettled_cash"`
	OvernightBuyingPower string       `json:"overnight_buying_power"`
	Maintenance          string       `json:"maintenance"`
	MarginExcess         string       `json:"margin_excess"`
	MaintenanceShortfall string       `json:"maintenance_shortfall"`
}

// Refusal is an attempted fill rejected by the account rules. The decision
// is consumed, so a later attempt needs a new strategy decision. The exception
// is code unsettled_funds on an unlevered run: Shares is the part of a buy
// that only unsettled cash could fund, and the target stays pending.
type Refusal struct {
	Date      string       `json:"date"`
	DecidedOn string       `json:"decided_on"`
	Asset     string       `json:"asset"`
	Shares    string       `json:"shares"`
	Code      account.Code `json:"code"`
}

// Result is a whole run. Pending holds the last decision's targets, which
// have no later session to fill at.
type Result struct {
	Version     string            `json:"engine_version"`
	StrategyID  string            `json:"strategy_id"`
	Cost        CostModel         `json:"cost"`
	Start       time.Time         `json:"start"`
	End         time.Time         `json:"end"`
	InitialCash string            `json:"initial_cash"`
	Days        []Day             `json:"days"`
	Fills       []Fill            `json:"fills"`
	Deposits    []Deposit         `json:"deposits"`
	Pending     []strategy.Target `json:"pending"`
	Account     account.Type      `json:"account"`
	Unlevered   bool              `json:"unlevered"`
	Refusals    []Refusal         `json:"refusals"`
	// Diagnostics explain the run; they are retained with a completed trial.
	Diagnostics strategytrial.Diagnostics `json:"diagnostics"`
	// CashRate names the series and rule that paid interest, if any.
	CashRate string `json:"cash_rate,omitempty"`
}

type session struct {
	date string
	day  time.Time
	at   time.Time // decision time: 16:30 New York on the session date
}

type bar struct{ open, close *big.Rat }

type action struct {
	kind          string
	ex, pay       time.Time
	amount, ratio *big.Rat
}

type owed struct {
	pay  time.Time
	cash *big.Rat
}

// Run steps the configured sessions in order. For each session it applies
// corporate actions to the holdings, pays dividends due, fills the previous
// decision at this session's open, marks the book at the close, and then asks
// the strategy for its next decision. No fill uses a price from the session
// whose decision it carries out.
func Run(ctx context.Context, cfg Config) (Result, error) {
	return run(ctx, cfg, nil)
}

func run(ctx context.Context, cfg Config, record func(Day) error) (Result, error) {
	spec := cfg.Strategy.Spec()
	id, err := spec.ID()
	if err != nil {
		return Result{}, err
	}
	fee, slip, err := cfg.Cost.Parse()
	if err != nil {
		return Result{}, fmt.Errorf("%w: cost model: %w", ErrInvalidConfig, err)
	}
	cash, ok := decimal(cfg.InitialCash)
	if !ok || cash.Sign() <= 0 || cfg.Start.IsZero() || cfg.End.Before(cfg.Start) || len(cfg.Assets) == 0 || !cfg.Account.Valid() {
		return Result{}, ErrInvalidConfig
	}
	assets := slices.Clone(cfg.Assets)
	slices.Sort(assets)
	if len(slices.Compact(slices.Clone(assets))) != len(assets) {
		return Result{}, fmt.Errorf("%w: repeated asset", ErrInvalidConfig)
	}
	borrowRates := map[string]*big.Rat{}
	for assetName, rateText := range cfg.BorrowRates {
		rate, ok := decimal(rateText)
		if !ok || rate.Sign() < 0 || !slices.Contains(assets, assetName) {
			return Result{}, fmt.Errorf("%w: invalid borrow terms for %s", ErrInvalidConfig, assetName)
		}
		borrowRates[assetName] = rate
	}
	var financingRate, maxGross *big.Rat
	if cfg.FinancingRate != "" {
		rate, ok := decimal(cfg.FinancingRate)
		if !ok || rate.Sign() < 0 {
			return Result{}, fmt.Errorf("%w: invalid financing rate", ErrInvalidConfig)
		}
		financingRate = rate
	}
	if cfg.MaxGrossLeverage != "" {
		ceiling, ok := decimal(cfg.MaxGrossLeverage)
		if !ok || ceiling.Sign() <= 0 {
			return Result{}, fmt.Errorf("%w: invalid gross leverage ceiling", ErrInvalidConfig)
		}
		if cfg.Unlevered && ceiling.Cmp(big.NewRat(1, 1)) > 0 {
			return Result{}, fmt.Errorf("%w: unlevered run cannot declare leverage above 1", ErrInvalidConfig)
		}
		maxGross = ceiling
	}

	// The engine itself reads as of End to lay out the sessions, raw prices
	// and corporate actions. Strategies only ever see views as of their own
	// decision times.
	bars := map[string]map[string]bar{}
	actions := map[string][]action{}
	dates := map[string]bool{}
	for _, a := range assets {
		s, err := cfg.Source.AdjustedBars(ctx, a, cfg.End)
		if err != nil {
			return Result{}, fmt.Errorf("bars for %s: %w", a, err)
		}
		bars[a] = map[string]bar{}
		for _, b := range s.Bars {
			o, ok1 := decimal(b.Raw.Open)
			c, ok2 := decimal(b.Raw.Close)
			if !ok1 || !ok2 || o.Sign() <= 0 || c.Sign() <= 0 {
				return Result{}, fmt.Errorf("%s bar %s has an invalid raw price", a, b.Date)
			}
			bars[a][b.Date] = bar{o, c}
			dates[b.Date] = true
		}
		if actions[a], err = parseActions(s.Applied); err != nil {
			return Result{}, fmt.Errorf("actions for %s: %w", a, err)
		}
	}
	sessions := []session{}
	for date := range dates {
		day, _ := time.Parse(time.DateOnly, date)
		if at := decisionTime(day); !at.Before(cfg.Start) && !at.After(cfg.End) {
			sessions = append(sessions, session{date: date, day: day, at: at})
		}
	}
	slices.SortFunc(sessions, func(a, b session) int { return strings.Compare(a.date, b.date) })

	scheduled := []Deposit{}
	if cfg.Deposits != nil {
		if scheduled, err = cfg.Deposits.Due(cfg.Start, cfg.End); err != nil {
			return Result{}, err
		}
	}

	kind := cfg.Account
	if kind == "" {
		kind = account.Cash
	}
	funds := account.New(kind, cash)
	settlementDate := cfg.SettlementDate
	if settlementDate == nil {
		settlementDate = account.SettlementDate
	}
	out := Result{StrategyID: id, Cost: cfg.Cost, Start: cfg.Start.UTC(), End: cfg.End.UTC(), InitialCash: render(cash), Days: []Day{}, Fills: []Fill{}, Deposits: []Deposit{}, Pending: []strategy.Target{}, Account: kind, Refusals: []Refusal{}}
	out.Unlevered = cfg.Unlevered
	out.Version = Version
	out.CashRate = cashRate(cfg)
	growth := big.NewRat(1, 1) // chained time-weighted growth
	shares := map[string]*big.Rat{}
	last := map[string]*big.Rat{} // last raw close seen per asset
	pending := map[string]*big.Rat{}
	decidedOn, decidedAt := "", time.Time{}
	dividends := []owed{}
	var prior *time.Time
	equity := new(big.Rat).Set(cash)
	book := strategy.Book{}
	// Diagnostic accumulators; they never change the run.
	traded, costPaid, grossSum, equitySum := new(big.Rat), new(big.Rat), new(big.Rat), new(big.Rat)
	var worst *big.Rat
	for _, s := range sessions {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		// Interest on cash that stayed settled since the previous close, at
		// the rate known when that session decided.
		var interest *big.Rat
		if cfg.CashRates != nil && prior != nil {
			rate, err := cfg.CashRates.Accrual(prior.Format(time.DateOnly), s.date, decisionTime(*prior))
			if err != nil {
				return Result{}, fmt.Errorf("cash interest for %s: %w", s.date, err)
			}
			// Short proceeds are collateral, as in the account rules. Until
			// they settle, this holds back as much of the book's own cash.
			base := funds.Settled()
			for _, a := range assets {
				if held := shares[a]; held != nil && held.Sign() < 0 && last[a] != nil {
					base.Add(base, new(big.Rat).Mul(held, last[a]))
				}
			}
			if base.Sign() > 0 {
				interest = quantize(base.Mul(base, rate))
				funds.AddCash(interest)
			}
		}
		// Borrow fees on shorts held since the previous session, at the
		// previous closes, ACT/365 over the calendar days in the gap (#256).
		// Splits in the gap apply after this debit; shares×price is invariant
		// under them, so the accrual is the same either way.
		var borrowFee *big.Rat
		if len(borrowRates) > 0 && prior != nil {
			days := int(s.day.Sub(*prior).Hours() / 24)
			if days > 0 {
				borrowFee = new(big.Rat)
				for _, a := range assets {
					held := shares[a]
					rate, ok := borrowRates[a]
					if !ok || held == nil || held.Sign() >= 0 || last[a] == nil {
						continue
					}
					fee := new(big.Rat).Mul(new(big.Rat).Abs(held), last[a])
					fee.Mul(fee, rate)
					fee.Mul(fee, big.NewRat(int64(days), 365))
					borrowFee.Add(borrowFee, quantize(fee))
				}
				if borrowFee.Sign() > 0 {
					funds.AddCash(new(big.Rat).Neg(borrowFee))
				} else {
					borrowFee = nil
				}
			}
		}
		// Financing interest on a debit settled balance, ACT/365 over the
		// gap since the previous session, after borrow debits (#257).
		var financingFee *big.Rat
		if financingRate != nil && prior != nil {
			fee := new(big.Rat).Mul(funds.DebitDays(*prior, s.day), financingRate)
			fee.Mul(fee, big.NewRat(1, 365))
			if financingFee = quantize(fee); financingFee.Sign() > 0 {
				funds.AddCash(new(big.Rat).Neg(financingFee))
			} else {
				financingFee = nil
			}
		}
		funds.Advance(s.day)
		// Corporate actions since the previous session, in ex-date order with
		// dividends first on a shared date: a dividend is earned on the shares
		// held before its ex-date, which includes any earlier split in the gap.
		// Nothing is held before the first session.
		for _, a := range assets {
			for _, c := range actions[a] {
				if prior == nil || !c.ex.After(*prior) || c.ex.After(s.day) {
					continue
				}
				held := shares[a]
				switch {
				case c.kind == "cash_dividend" && held != nil:
					dividends = append(dividends, owed{c.pay, quantize(new(big.Rat).Mul(held, c.amount))})
				case c.kind == "split":
					if held != nil {
						shares[a] = quantize(held.Mul(held, c.ratio))
					}
					if l := last[a]; l != nil {
						last[a] = quantize(l.Quo(l, c.ratio))
					}
				}
			}
		}
		kept := dividends[:0]
		for _, d := range dividends {
			if d.pay.After(s.day) {
				kept = append(kept, d)
				continue
			}
			funds.AddCash(d.cash)
		}
		dividends = kept
		receivable := new(big.Rat)
		for _, d := range dividends {
			receivable.Add(receivable, d.cash)
		}
		cash = funds.Cash()

		// Deposits due by this session's open arrive first, as settled cash.
		// Each scheduled deposit is applied once, at the first session open at
		// or after its scheduled time, and keeps that time as its effective
		// time.
		deposited := new(big.Rat)
		for len(scheduled) > 0 && !scheduled[0].EffectiveAt.After(openTime(s.day)) {
			d := scheduled[0]
			scheduled = scheduled[1:]
			amount, _ := decimal(d.Amount)
			deposited.Add(deposited, amount)
			d.AppliedOn = s.date
			out.Deposits = append(out.Deposits, d)
		}
		// The book's value at the open, before the deposits, priced with opens
		// where available. It splits the session's return at the deposit.
		atOpen := new(big.Rat).Set(cash)
		for _, a := range assets {
			if held := shares[a]; held != nil {
				p := last[a]
				if b, ok := bars[a][s.date]; ok {
					p = b.open
				}
				atOpen.Add(atOpen, new(big.Rat).Mul(held, p))
			}
		}
		funds.AddCash(deposited)
		cash = funds.Cash()
		// Earned dividends are assets/liabilities from ex-date. They enter TWR
		// valuation before a deposit, but cannot fund orders until payment.
		valuationOpen := new(big.Rat).Add(atOpen, receivable)

		// Fill the previous decision at this session's open, sized from the
		// equity at the open including the deposits.
		if len(pending) > 0 {
			open := new(big.Rat).Add(atOpen, deposited)
			if fillAt := openTime(s.day); !fillAt.After(decidedAt) {
				return Result{}, fmt.Errorf("fill at %s is not after its decision at %s", fillAt, decidedAt)
			}
			settlesOn := settlementDate(s.day)
			if !settlesOn.After(s.day) || !settlesOn.Equal(time.Date(settlesOn.Year(), settlesOn.Month(), settlesOn.Day(), 0, 0, 0, 0, time.UTC)) {
				return Result{}, fmt.Errorf("%w: settlement date", ErrInvalidConfig)
			}
			// Reduce existing positions before opening new ones. Ties use asset
			// order. Cash sales still cannot fund another buy until settlement.
			fillOrder := slices.Clone(assets)
			slices.SortStableFunc(fillOrder, func(a, b string) int {
				return cmp.Compare(reductionOrder(a, pending, shares, bars, s.date, open), reductionOrder(b, pending, shares, bars, s.date, open))
			})
			for _, a := range fillOrder {
				w, want := pending[a]
				b, ok := bars[a][s.date]
				if !want || !ok {
					continue
				}
				delete(pending, a)
				retry := false
				held := shares[a]
				if held == nil {
					held = new(big.Rat)
				}
				target := truncateShares(new(big.Rat).Quo(new(big.Rat).Mul(w, open), b.open))
				delta := new(big.Rat).Sub(target, held)
				if delta.Sign() == 0 {
					continue
				}
				price := executioncost.Price(b.open, slip, delta.Sign() > 0)
				notional := new(big.Rat).Mul(delta, price)
				if cfg.Unlevered && delta.Sign() > 0 {
					available := funds.Settled()
					unitCost := new(big.Rat).Mul(price, new(big.Rat).Add(big.NewRat(1, 1), fee))
					affordable := truncateShares(new(big.Rat).Quo(available, unitCost))
					// A buy that unsettled cash, rather than costs or the whole
					// balance, cuts short keeps its target for the next session.
					if delta.Cmp(affordable) > 0 && truncateShares(new(big.Rat).Quo(funds.Cash(), unitCost)).Cmp(affordable) > 0 {
						pending[a], retry = w, true
						out.Refusals = append(out.Refusals, Refusal{Date: s.date, DecidedOn: decidedOn, Asset: a, Shares: render(new(big.Rat).Sub(delta, max0(affordable))), Code: account.UnsettledFunds})
					}
					if affordable.Sign() <= 0 {
						out.Diagnostics.ClippedBuys++
						continue
					}
					if delta.Cmp(affordable) > 0 {
						out.Diagnostics.ClippedBuys++
						delta = affordable
						target = new(big.Rat).Add(held, delta)
						notional.Mul(delta, price)
					}
				}
				cost := quantize(new(big.Rat).Mul(new(big.Rat).Abs(notional), fee))
				positions := markedPositions(assets, shares, last, bars, s.date)
				// Short-increasing fills need declared borrow terms (#256);
				// reductions of an existing short always proceed to Execute.
				if cfg.BorrowRates != nil && account.IncreasesShort(held, delta) {
					if _, ok := borrowRates[a]; !ok {
						if retry {
							delete(pending, a)
						}
						out.Refusals = append(out.Refusals, Refusal{Date: s.date, DecidedOn: decidedOn, Asset: a, Shares: render(delta), Code: account.BorrowUnavailable})
						continue
					}
				}
				// Declared gross leverage ceiling (#257): refuse fills that
				// increase gross exposure above the ceiling × equity at the
				// open. Reductions that lower gross always proceed.
				if maxGross != nil && open.Sign() > 0 {
					grossBefore, grossAfter := new(big.Rat), new(big.Rat)
					for _, p := range positions {
						v := new(big.Rat).Abs(new(big.Rat).Mul(p.Quantity, p.Price))
						grossBefore.Add(grossBefore, v)
						if p.Asset != a {
							grossAfter.Add(grossAfter, v)
						}
					}
					grossAfter.Add(grossAfter, new(big.Rat).Abs(new(big.Rat).Mul(target, price)))
					if grossAfter.Cmp(grossBefore) > 0 && grossAfter.Cmp(new(big.Rat).Mul(open, maxGross)) > 0 {
						if retry {
							delete(pending, a)
						}
						out.Refusals = append(out.Refusals, Refusal{Date: s.date, DecidedOn: decidedOn, Asset: a, Shares: render(delta), Code: account.GrossLeverageExceeded})
						continue
					}
				}
				trade := account.Trade{Asset: a, Quantity: delta, Price: price, Fee: cost}
				// Reserve unpaid short-dividend liabilities during admission.
				// Positive receivables never grant buying power before payment.
				if receivable.Sign() < 0 {
					funds.AddCash(receivable)
				}
				code := funds.Execute(positions, trade, account.Overnight, s.day, settlesOn)
				if receivable.Sign() < 0 {
					funds.AddCash(new(big.Rat).Neg(receivable))
				}
				if code != "" {
					if retry {
						delete(pending, a)
					}
					out.Refusals = append(out.Refusals, Refusal{Date: s.date, DecidedOn: decidedOn, Asset: a, Shares: render(delta), Code: code})
					continue
				}
				cash = funds.Cash()
				shares[a] = target
				traded.Add(traded, new(big.Rat).Abs(notional))
				slippage := new(big.Rat).Abs(new(big.Rat).Mul(delta, new(big.Rat).Sub(price, b.open)))
				costPaid.Add(costPaid, slippage.Add(slippage, cost))
				out.Fills = append(out.Fills, Fill{Date: s.date, DecidedOn: decidedOn, Asset: a, Shares: render(delta), Open: render(b.open), Price: render(price), Fee: render(cost)})
				book.Fills = append(book.Fills, strategy.Fill{Asset: a, Time: openTime(s.day), Quantity: render(delta), Price: render(price)})
			}
		}

		// Mark the book at the close.
		for _, a := range assets {
			if b, ok := bars[a][s.date]; ok {
				last[a] = new(big.Rat).Set(b.close)
			}
		}
		next := new(big.Rat).Set(cash)
		next.Add(next, receivable)
		positions := []Position{}
		exposure := new(big.Rat)
		for _, a := range assets {
			if held := shares[a]; held != nil && held.Sign() != 0 {
				value := new(big.Rat).Mul(held, last[a])
				next.Add(next, value)
				exposure.Add(exposure, value.Abs(value))
				positions = append(positions, Position{Asset: a, Shares: render(held)})
			}
		}
		// Time-weighted: the return from the previous close to the open,
		// before the deposits, chained with the return from the open, with the
		// deposits, to the close.
		growthToday := big.NewRat(1, 1)
		if equity.Sign() > 0 {
			growthToday.Quo(valuationOpen, equity)
		}
		if base := new(big.Rat).Add(valuationOpen, deposited); base.Sign() > 0 {
			growthToday.Mul(growthToday, new(big.Rat).Quo(next, base))
		}
		ret := quantize(growthToday.Sub(growthToday, big.NewRat(1, 1)))
		growth = quantize(growth.Mul(growth, new(big.Rat).Add(ret, big.NewRat(1, 1))))
		equity = next
		twr := new(big.Rat).Sub(growth, big.NewRat(1, 1))
		day := Day{Date: s.date, DecidedAt: s.at.UTC(), Cash: render(cash), Equity: render(equity), Deposited: render(deposited), Return: render(ret), TWR: render(twr), Positions: positions}
		out.Diagnostics.Sessions++
		if len(positions) == 0 {
			out.Diagnostics.CashDays++
		}
		if worst == nil || ret.Cmp(worst) < 0 {
			worst, out.Diagnostics.WorstDate = new(big.Rat).Set(ret), s.date
		}
		if equity.Sign() > 0 {
			grossSum.Add(grossSum, exposure.Quo(exposure, equity))
		}
		equitySum.Add(equitySum, equity)
		day.Receivable = render(receivable)
		if interest != nil {
			day.Interest = render(interest)
		}
		if borrowFee != nil {
			day.BorrowFees = render(borrowFee)
		}
		if financingFee != nil {
			day.FinancingInterest = render(financingFee)
		}
		if receivable.Sign() < 0 {
			funds.AddCash(receivable)
		}
		status := funds.Status(markedPositions(assets, shares, last, nil, ""))
		if receivable.Sign() < 0 {
			funds.AddCash(new(big.Rat).Neg(receivable))
		}
		day.Account = AccountStatus{EffectiveType: status.EffectiveType, SettledCash: render(funds.Settled()), UnsettledCash: render(new(big.Rat).Sub(cash, funds.Settled())), OvernightBuyingPower: render(status.OvernightBuyingPower), Maintenance: render(status.Maintenance), MarginExcess: render(status.Excess), MaintenanceShortfall: render(status.Shortfall)}

		if record != nil {
			if err := record(day); err != nil {
				return Result{}, err
			}
		}

		// Decide for the next session, once the warm-up is covered.
		book.Positions = book.Positions[:0]
		for _, p := range positions {
			book.Positions = append(book.Positions, strategy.Position{Asset: p.Asset, Quantity: p.Shares})
		}
		view, err := strategy.Build(ctx, spec, cfg.Source, s.at, assets, book)
		if err != nil {
			return Result{}, fmt.Errorf("view for %s: %w", s.date, err)
		}
		if warm(view, assets, spec.Warmup) {
			// A declared leverage ceiling widens the decision bound to the
			// margin intraday outer limit (4x equity in the account rules);
			// the ceiling itself is enforced per fill below (#257).
			var decideBound *big.Rat
			if maxGross != nil {
				decideBound = big.NewRat(4, 1)
			}
			d, err := strategy.DecideBounded(cfg.Strategy, view, decideBound)
			if err != nil {
				return Result{}, fmt.Errorf("decision for %s: %w", s.date, err)
			}
			if d.KeepPositions {
				book.State = d.State
				day.Decided = true
				out.Days = append(out.Days, day)
				p := s.day
				prior = &p
				continue
			}
			// A decision is the complete target set: held assets it leaves out
			// go to zero.
			pending = map[string]*big.Rat{}
			for _, a := range assets {
				if held := shares[a]; held != nil && held.Sign() != 0 {
					pending[a] = new(big.Rat)
				}
			}
			for _, t := range d.Targets {
				w, _ := new(big.Rat).SetString(t.Weight)
				pending[t.Asset] = w
			}
			if cfg.Unlevered {
				gross := new(big.Rat)
				for _, w := range pending {
					if w.Sign() < 0 {
						return Result{}, fmt.Errorf("%w: unlevered short target", ErrInvalidConfig)
					}
					gross.Add(gross, w)
				}
				if gross.Cmp(big.NewRat(1, 1)) > 0 {
					return Result{}, fmt.Errorf("%w: unlevered target gross exceeds one", ErrInvalidConfig)
				}
			}
			book.State = d.State
			decidedOn, decidedAt, day.Decided = s.date, s.at, true
		}
		out.Days = append(out.Days, day)
		p := s.day
		prior = &p
	}
	for _, a := range assets {
		if w, ok := pending[a]; ok {
			out.Pending = append(out.Pending, strategy.Target{Asset: a, Weight: render(w)})
		}
	}
	out.Diagnostics.WorstReturn, out.Diagnostics.Turnover, out.Diagnostics.AverageGross = "0", "0", "0"
	out.Diagnostics.CostPaid = render(costPaid)
	if n := out.Diagnostics.Sessions; n > 0 {
		out.Diagnostics.WorstReturn = render(worst)
		out.Diagnostics.AverageGross = render(grossSum.Quo(grossSum, big.NewRat(int64(n), 1)))
		if equitySum.Sign() > 0 {
			mean := equitySum.Quo(equitySum, big.NewRat(int64(n), 1))
			out.Diagnostics.Turnover = render(traded.Quo(traded, mean))
		}
	}
	return out, nil
}

func max0(r *big.Rat) *big.Rat {
	if r.Sign() < 0 {
		return new(big.Rat)
	}
	return r
}

func markedPositions(assets []string, shares, last map[string]*big.Rat, bars map[string]map[string]bar, date string) []account.Position {
	positions := make([]account.Position, 0, len(assets))
	for _, a := range assets {
		q, p := shares[a], last[a]
		if q == nil {
			q = new(big.Rat)
		}
		if b, ok := bars[a][date]; ok {
			p = b.open
		}
		// A never-held asset without a bar has no value or requirement.
		if p == nil {
			p = big.NewRat(1, 1)
		}
		positions = append(positions, account.Position{Asset: a, Quantity: q, Price: p})
	}
	return positions
}

func reductionOrder(a string, pending, shares map[string]*big.Rat, bars map[string]map[string]bar, date string, equity *big.Rat) int {
	w, want := pending[a]
	b, available := bars[a][date]
	held := shares[a]
	if !want || !available || held == nil || held.Sign() == 0 {
		return 1
	}
	target := truncateShares(new(big.Rat).Quo(new(big.Rat).Mul(w, equity), b.open))
	if target.Sign()*held.Sign() >= 0 && new(big.Rat).Abs(target).Cmp(new(big.Rat).Abs(held)) < 0 {
		return 0
	}
	return 1
}

// warm reports whether every asset has at least the warm-up number of bars.
func warm(v strategy.View, assets []string, n int) bool {
	for _, a := range assets {
		if len(v.Bars(a)) < max(n, 1) {
			return false
		}
	}
	return true
}

func parseActions(in []marketdata.CorporateAction) ([]action, error) {
	out := []action{}
	for _, c := range in {
		ex, err := time.Parse(time.DateOnly, c.ExDate)
		if err != nil {
			return nil, err
		}
		a := action{kind: c.Kind, ex: ex}
		switch c.Kind {
		case "cash_dividend":
			pay, err := time.Parse(time.DateOnly, c.PayDate)
			amount, ok := decimal(c.Amount)
			if err != nil || !ok {
				return nil, errors.New("invalid dividend")
			}
			a.pay, a.amount = pay, amount
		case "split":
			from, ok1 := decimal(c.From)
			to, ok2 := decimal(c.To)
			if !ok1 || !ok2 || from.Sign() == 0 {
				return nil, errors.New("invalid split")
			}
			a.ratio = to.Quo(to, from)
		default:
			return nil, fmt.Errorf("unsupported action %q", c.Kind)
		}
		out = append(out, a)
	}
	// Ex-date order, with dividends before splits on the same date.
	slices.SortStableFunc(out, func(a, b action) int {
		return cmp.Or(a.ex.Compare(b.ex), cmp.Compare(kindOrder(a.kind), kindOrder(b.kind)))
	})
	return out, nil
}

func kindOrder(kind string) int {
	if kind == "cash_dividend" {
		return 0
	}
	return 1
}

// decisionHour and decisionMinute set when a session's decision is made: 16:30 New York, half an
// hour after the regular close and past the SIP feed's 15-minute embargo. A
// fixed clock keeps decision times independent of later bar corrections. A bar
// that becomes available after this time is not in that session's view.
const decisionHour, decisionMinute = 16, 30

// DecisionClock is the decision time of the session dated date: 16:30
// America/New_York. Cash-rate reads for a session use this clock.
func DecisionClock(date string) time.Time {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}
	}
	return decisionTime(day)
}

func decisionTime(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), decisionHour, decisionMinute, 0, 0, newYork).UTC()
}

// openTime is the session's 09:30 New York open, when its fills happen.
func openTime(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, newYork).UTC()
}

func decimal(s string) (*big.Rat, bool) {
	if !plainDecimal.MatchString(s) {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// stateScale is the fixed precision of the engine's own state: cash, shares,
// prices after splits and the chained return are rounded to 18 places after
// every step, half away from zero. Exact fractions would grow without bound
// over a long run; 18 places stay far below the 12 places results render to.
var stateScale = new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)

func quantize(r *big.Rat) *big.Rat {
	n := new(big.Int).Mul(r.Num(), stateScale)
	q, m := new(big.Int).QuoRem(n, r.Denom(), new(big.Int))
	if new(big.Int).Abs(new(big.Int).Lsh(m, 1)).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(int64(n.Sign())))
	}
	return new(big.Rat).SetFrac(q, stateScale)
}

// render rounds to Scale places, half away from zero, without trailing zeros.
func render(r *big.Rat) string {
	s := r.FloatString(Scale)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

// Truncate order quantities toward zero so rounding cannot create a cash debit
// on an otherwise fully funded, zero-cost buy.
func truncateShares(r *big.Rat) *big.Rat {
	n := new(big.Int).Mul(r.Num(), stateScale)
	return new(big.Rat).SetFrac(n.Quo(n, r.Denom()), stateScale)
}
