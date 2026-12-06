package marketdata

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// FREDDTB3SecondWeekday is the reviewed availability rule for FRED's DTB3
// series (#157). The rate dated D counts as known at 17:00 America/New_York on
// the second weekday after D.
//
// DTB3 is FRED's copy of the Board's H.15 3-month Treasury bill
// secondary-market rate. H.15 is posted at 16:15 on business days with the
// previous business day's rates, and FRED updates DTB3 shortly after. So the
// rate for D normally appears on the next business day at about 16:15. The
// rule allows one extra weekday so that a single Federal Reserve holiday after
// D, such as Columbus Day or Veterans Day when stock markets trade, never makes
// a rate visible before it was posted. It needs no holiday calendar. The cost
// is that the rate a reader sees is one to four days older than the newest
// posted one, which matters little for a rate that moves a few basis points a
// week.
//
// Mantik no longer fetches DTB3 (#198). The rule stays so that retained DTB3
// rows and the gate runs that used them can still be read and checked.
const FREDDTB3SecondWeekday = "fred-dtb3-second-weekday-1700-ny-v1"

// FRBH15TB3SecondWeekday is the reviewed availability rule for the Board's
// H.15 3-month Treasury bill rate, RIFSGFSM03_N.B (#198). It uses the same
// clock and refusals as FREDDTB3SecondWeekday: the rate dated D counts as known
// at 17:00 America/New_York on the second weekday after D.
//
// The clock is the same on purpose. FRED's DTB3 is a copy of this series, so
// where the Board's values equal the retained DTB3 values, a gate's cash input
// is unchanged and only its provenance moves from FRED to the Board.
//
// Known limit, shared with the FRED rule: two Board closures in a row after D,
// such as a holiday next to another closure (December 24 and 25), can make a
// rate count as known a day before it was posted.
const FRBH15TB3SecondWeekday = "frb-h15-tb3-second-weekday-1700-ny-v1"

// secondWeekdayRules are the reviewed rules that date a rate by the
// second-weekday clock.
var secondWeekdayRules = []string{FREDDTB3SecondWeekday, FRBH15TB3SecondWeekday}

// CashSeriesRules maps each retained series that reads may use to its reviewed
// rule. Only the Board's series is fetched (BoardSeries); DTB3 stays readable.
var CashSeriesRules = map[string]string{"DTB3": FREDDTB3SecondWeekday, H15TB3: FRBH15TB3SecondWeekday}

// MaxCashRateAge is the oldest a rate may be, in calendar days from its date
// to the read clock, before a read refuses it. It bounds the gap a missing
// stretch of retained rates can hide: the rule alone adds up to four days, and
// a holiday weekend up to three more.
const MaxCashRateAge = 10 * 24 * time.Hour

var ErrCashRate = errors.New("cash rate refused")

// CashRateClock returns the rule's availability clock for one rate date.
func CashRateClock(rule, date string) (time.Time, error) {
	if !slices.Contains(secondWeekdayRules, rule) {
		return time.Time{}, fmt.Errorf("%w: unknown rule %q", ErrCashRate, rule)
	}
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: date %q", ErrCashRate, date)
	}
	for n := 0; n < 2; {
		day = day.AddDate(0, 0, 1)
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			n++
		}
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 17, 0, 0, 0, newYork).UTC(), nil
}

// CashRate is one dated rate in percent per year with the clock from which a
// reader may use it.
type CashRate struct {
	Date    string    `json:"date"`
	Percent string    `json:"percent"`
	KnownAt time.Time `json:"known_at"`
}

// CashRates is a derived, point-in-time view of one retained series, in date
// order. Build it with ApplyCashRateRule.
type CashRates struct {
	Series string     `json:"series"`
	Rule   string     `json:"rule"`
	Rates  []CashRate `json:"rates"`
}

// ApplyCashRateRule derives a series view from retained first-revision rates,
// read from storage as of a fixed clock. A rate received after the rule clock
// takes the rule clock; an earlier receipt is already proof and stays. A
// receipt before 16:00 New York on the first weekday after the rate's date
// precedes any H.15 posting and is refused, as is any correction: the rule
// does not cover a correction's publication. It returns the view and how many
// clocks came from the rule.
func ApplyCashRateRule(rule, series string, retained []storage.CashRate) (CashRates, int, error) {
	out := CashRates{Series: series, Rule: rule, Rates: []CashRate{}}
	fromRule := 0
	for i, r := range retained {
		clock, err := CashRateClock(rule, r.Date)
		if err != nil {
			return CashRates{}, 0, err
		}
		if r.Series != series || r.Revision != 1 {
			return CashRates{}, 0, fmt.Errorf("%w: %s %s revision %d is not a first revision of %s", ErrCashRate, r.Series, r.Date, r.Revision, series)
		}
		if i > 0 && r.Date <= retained[i-1].Date {
			return CashRates{}, 0, fmt.Errorf("%w: rates are not in date order", ErrCashRate)
		}
		if _, err := ratePercent(r.Percent); err != nil {
			return CashRates{}, 0, err
		}
		day, _ := time.Parse(time.DateOnly, r.Date)
		next := day.AddDate(0, 0, 1)
		for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
			next = next.AddDate(0, 0, 1)
		}
		if r.ReceivedAt.Before(time.Date(next.Year(), next.Month(), next.Day(), 16, 0, 0, 0, newYork)) {
			return CashRates{}, 0, fmt.Errorf("%w: %s %s receipt precedes its posting", ErrCashRate, series, r.Date)
		}
		known := r.ReceivedAt.UTC()
		if clock.Before(known) {
			known = clock
			fromRule++
		}
		out.Rates = append(out.Rates, CashRate{Date: r.Date, Percent: r.Percent, KnownAt: known})
	}
	return out, fromRule, nil
}

func ratePercent(text string) (*big.Rat, error) {
	canonical, ok := storage.CanonicalCashRate(text)
	if !ok || canonical != text {
		return nil, fmt.Errorf("%w: percent %q", ErrCashRate, text)
	}
	r, _ := new(big.Rat).SetString(text)
	return r, nil
}

// KnownAt returns the newest-dated rate a reader at t could have used. It
// never returns a rate before its clock, and refuses when that rate is older
// than MaxCashRateAge.
func (c CashRates) KnownAt(t time.Time) (CashRate, error) {
	best := -1
	for i, r := range c.Rates {
		if !r.KnownAt.After(t) && (best < 0 || r.Date > c.Rates[best].Date) {
			best = i
		}
	}
	if best < 0 {
		return CashRate{}, fmt.Errorf("%w: %s has no rate known at %s", ErrCashRate, c.Series, t.UTC().Format(time.RFC3339))
	}
	r := c.Rates[best]
	day, _ := time.Parse(time.DateOnly, r.Date)
	if t.Sub(day) > MaxCashRateAge {
		return CashRate{}, fmt.Errorf("%w: %s newest rate known at %s is from %s", ErrCashRate, c.Series, t.UTC().Format(time.RFC3339), r.Date)
	}
	return r, nil
}

// BillDays is the term, in days, of the 3-month bill the cash series quote.
const BillDays = 91

// MoneyMarketYield converts a bill discount rate d, in percent, to the
// money-market (ACT/360 simple) yield y of the same bill, in percent:
//
//	y = 360·d / (360 − 91·d)   with d and y as fractions,
//
// which in percent is 36000·d / (36000 − 91·d). A bill bought at a discount d
// costs 1 − d·91/360 and pays 1, so its simple return over 91 days is
// d·91/360 divided by that price. For example, d = 5.00% gives y ≈ 5.0640%.
func MoneyMarketYield(discount *big.Rat) (*big.Rat, error) {
	den := new(big.Rat).Sub(big.NewRat(36000, 1), new(big.Rat).Mul(big.NewRat(BillDays, 1), discount))
	if den.Sign() <= 0 {
		return nil, fmt.Errorf("%w: discount %s has no yield", ErrCashRate, discount.FloatString(4))
	}
	y := new(big.Rat).Mul(big.NewRat(36000, 1), discount)
	return y.Quo(y, den), nil
}

// Accrual is the simple return idle cash earns from the close of session from
// to the close of session to: the money-market yield of the rate known at
// known (MoneyMarketYield), times the calendar days between, over 360. The
// bill rate is quoted on a discount basis with a 360-day year; the discount
// rate itself
// understates the bill's return by about 10–15 basis points a year at 4–5%,
// so it is converted first (#158).
func (c CashRates) Accrual(from, to string, known time.Time) (*big.Rat, error) {
	start, e1 := time.Parse(time.DateOnly, from)
	end, e2 := time.Parse(time.DateOnly, to)
	if e1 != nil || e2 != nil || !end.After(start) {
		return nil, fmt.Errorf("%w: accrual from %q to %q", ErrCashRate, from, to)
	}
	r, err := c.KnownAt(known)
	if err != nil {
		return nil, err
	}
	p, err := ratePercent(r.Percent)
	if err != nil {
		return nil, err
	}
	y, err := MoneyMarketYield(p)
	if err != nil {
		return nil, err
	}
	days := int64(end.Sub(start) / (24 * time.Hour))
	return y.Mul(y, big.NewRat(days, 36000)), nil
}

// SessionReturns is the cash return for each session in dates: zero for the
// first, then the accrual from the previous session using the rate known at
// that session's clock, so no return uses a rate posted after it began.
func (c CashRates) SessionReturns(dates []string, clock func(string) time.Time) ([]*big.Rat, error) {
	out := make([]*big.Rat, 0, len(dates))
	for i, d := range dates {
		if i == 0 {
			out = append(out, new(big.Rat))
			continue
		}
		r, err := c.Accrual(dates[i-1], d, clock(dates[i-1]))
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// ExcessReturns subtracts each session's cash return from the matching total
// return. Both are decimal text; dates must match one for one.
func (c CashRates) ExcessReturns(dates, returns []string, clock func(string) time.Time) ([]*big.Rat, error) {
	if len(dates) != len(returns) {
		return nil, fmt.Errorf("%w: %d dates and %d returns", ErrCashRate, len(dates), len(returns))
	}
	cash, err := c.SessionReturns(dates, clock)
	if err != nil {
		return nil, err
	}
	out := make([]*big.Rat, len(returns))
	for i, text := range returns {
		r, ok := new(big.Rat).SetString(text)
		if !ok {
			return nil, fmt.Errorf("%w: return %q on %s", ErrCashRate, text, dates[i])
		}
		out[i] = r.Sub(r, cash[i])
	}
	return out, nil
}

// ReadCashRates reads a retained series as of a fixed clock and applies its
// reviewed rule.
func ReadCashRates(ctx context.Context, store interface {
	CashRatesAsOf(context.Context, string, time.Time) ([]storage.CashRate, error)
}, series string, asOf time.Time) (CashRates, int, error) {
	rule, ok := CashSeriesRules[series]
	if !ok {
		return CashRates{}, 0, fmt.Errorf("%w: series %q has no reviewed rule", ErrCashRate, series)
	}
	retained, err := store.CashRatesAsOf(ctx, series, asOf)
	if err != nil {
		return CashRates{}, 0, err
	}
	return ApplyCashRateRule(rule, series, retained)
}
