package marketdata

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// AlpacaSIPDaily2015NY is the owner-reviewed publication assumption for
// historical Alpaca SIP daily bars: the final bar for session D counts as
// available at 20:15 America/New_York on D, half-day sessions included.
const AlpacaSIPDaily2015NY = "alpaca-sip-daily-2015-ny-v1"

// TiingoEODDaily2015NY is the owner-accepted publication rule for Tiingo
// end-of-day rows (#160): the same 20:15 America/New_York clock on the
// session date, after Tiingo's documented 20:00 end of corrections, so the
// clock does not change where Tiingo and Alpaca meet. Only raw fields are
// used. A gate declaring it reads Tiingo bars and Tiingo actions; see
// backtest.TiingoGateActions.
const TiingoEODDaily2015NY = "tiingo-eod-daily-2015-ny-v1"

var ErrPublicationRule = errors.New("publication rule refused")

// PublicationClock returns the rule's availability clock for one session date.
func PublicationClock(rule, date string) (time.Time, error) {
	if rule != AlpacaSIPDaily2015NY && rule != TiingoEODDaily2015NY {
		return time.Time{}, fmt.Errorf("%w: unknown rule %q", ErrPublicationRule, rule)
	}
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: session %q", ErrPublicationRule, date)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 20, 15, 0, 0, newYork).UTC(), nil
}

// ApplyPublicationRule returns a derived view of retained first-revision bars.
// A bar whose retained receipt is later than the rule clock takes the rule
// clock as its publication, observation and availability time; an earlier
// receipt is already proof and stays. The inputs are not changed.
//
// The rule covers only the first revision: a correction's publication is
// unknown, so it is refused. A receipt before 16:00 New York on the session
// date may be a partial bar and is refused too, which is conservative for
// half days that closed at 13:00. The result is never earlier than the close.
func ApplyPublicationRule(rule string, bars []storage.DailyBar) ([]storage.DailyBar, int, error) {
	out := slices.Clone(bars)
	rewritten := 0
	for i := range out {
		b := &out[i]
		clock, err := PublicationClock(rule, b.Date)
		if err != nil {
			return nil, 0, err
		}
		if b.Revision > 1 {
			return nil, 0, fmt.Errorf("%w: %s %s is correction revision %d", ErrPublicationRule, b.AssetID, b.Date, b.Revision)
		}
		day, _ := time.Parse(time.DateOnly, b.Date)
		closed := time.Date(day.Year(), day.Month(), day.Day(), 16, 0, 0, 0, newYork)
		if b.AvailableAt.IsZero() || b.AvailableAt.Before(closed) || b.ObservedAt.Before(closed) || b.PublishedAt.Before(closed) || b.AvailableAt.Before(b.ObservedAt) || b.AvailableAt.Before(b.PublishedAt) {
			return nil, 0, fmt.Errorf("%w: %s %s receipt precedes the session close", ErrPublicationRule, b.AssetID, b.Date)
		}
		if clock.Before(b.AvailableAt) {
			b.PublishedAt, b.ObservedAt, b.AvailableAt = clock, clock, clock
			rewritten++
		}
	}
	return out, rewritten, nil
}

// Coverage counts a computed bar coverage check.
type Coverage struct {
	Sessions int `json:"sessions"`
	Assets   int `json:"assets"`
	Bars     int `json:"bars"`
	// Delisting accounting (#261), populated only by
	// CheckCoverageWithDelistings: how many declared assets left mid-window
	// with an observed terminal return vs an unavailable one.
	DelistedObserved    int `json:"delisted_observed,omitempty"`
	DelistedUnavailable int `json:"delisted_unavailable,omitempty"`
}

// CheckCoverage requires exactly one bar per declared session for every
// declared asset. A bar dated inside the calendar's range but outside it means
// the calendar omits a session, so it fails too. Bars outside the range are
// ignored; the caller drops them before use.
func CheckCoverage(calendar, assets []string, bars map[string][]storage.DailyBar) (Coverage, error) {
	out := Coverage{Sessions: len(calendar), Assets: len(assets)}
	if len(calendar) == 0 || len(assets) == 0 {
		return out, errors.New("coverage requires a calendar and assets")
	}
	sessions := map[string]bool{}
	for i, d := range calendar {
		if _, err := time.Parse(time.DateOnly, d); err != nil || i > 0 && d <= calendar[i-1] {
			return out, errors.New("coverage calendar must contain ordered unique sessions")
		}
		sessions[d] = true
	}
	first, last := calendar[0], calendar[len(calendar)-1]
	var problems []string
	for _, asset := range assets {
		seen := map[string]int{}
		for _, b := range bars[asset] {
			if b.AssetID != asset {
				return out, fmt.Errorf("coverage: %s bar belongs to %s", asset, b.AssetID)
			}
			if b.Date < first || b.Date > last {
				continue
			}
			seen[b.Date]++
			if !sessions[b.Date] {
				problems = append(problems, asset+" "+b.Date+" undeclared session")
			}
		}
		for _, d := range calendar {
			switch n := seen[d]; {
			case n == 0:
				problems = append(problems, asset+" "+d+" missing")
			case n > 1:
				problems = append(problems, fmt.Sprintf("%s %s has %d bars", asset, d, n))
			default:
				out.Bars++
			}
		}
	}
	if len(problems) > 0 {
		shown := problems[:min(len(problems), 10)]
		return out, fmt.Errorf("coverage failed with %d problems: %s", len(problems), strings.Join(shown, "; "))
	}
	return out, nil
}

// CheckCoverageWithDelistings is CheckCoverage for gates carrying retained
// delisting facts (#261). An asset with a delisting fact is required to
// have bars only through its LeaveDate; sessions after LeaveDate are not
// missing bars. A delisting inside the calendar must carry an observed
// terminal return (basis cash/stock/cash_stock/zero_recovery) — an
// unavailable return is counted in DelistedUnavailable and still passes
// bar coverage, so the gate report can name the gap instead of hiding it.
// Delistings after the calendar end do not affect coverage. Duplicate or
// unbound facts fail.
func CheckCoverageWithDelistings(calendar, assets []string, bars map[string][]storage.DailyBar, delistings []Delisting) (Coverage, error) {
	out := Coverage{Sessions: len(calendar), Assets: len(assets)}
	if len(calendar) == 0 || len(assets) == 0 {
		return out, errors.New("coverage requires a calendar and assets")
	}
	sessions := map[string]bool{}
	for i, d := range calendar {
		if _, err := time.Parse(time.DateOnly, d); err != nil || i > 0 && d <= calendar[i-1] {
			return out, errors.New("coverage calendar must contain ordered unique sessions")
		}
		sessions[d] = true
	}
	first, last := calendar[0], calendar[len(calendar)-1]
	leave := map[string]Delisting{}
	for _, d := range delistings {
		if err := d.Validate(); err != nil {
			return out, err
		}
		if _, dup := leave[d.AssetID]; dup {
			return out, fmt.Errorf("coverage: duplicate delisting for %s", d.AssetID)
		}
		leave[d.AssetID] = d
	}
	var problems []string
	for _, asset := range assets {
		fact, leaving := leave[asset]
		seen := map[string]int{}
		for _, b := range bars[asset] {
			if b.AssetID != asset {
				return out, fmt.Errorf("coverage: %s bar belongs to %s", asset, b.AssetID)
			}
			if b.Date < first || b.Date > last {
				continue
			}
			seen[b.Date]++
			if !sessions[b.Date] {
				problems = append(problems, asset+" "+b.Date+" undeclared session")
			}
			if leaving && b.Date > fact.LeaveDate {
				problems = append(problems, asset+" "+b.Date+" after delisting "+fact.LeaveDate)
			}
		}
		for _, d := range calendar {
			switch n := seen[d]; {
			case n == 0:
				if leaving && d > fact.LeaveDate {
					continue
				}
				problems = append(problems, asset+" "+d+" missing")
			case n > 1:
				problems = append(problems, fmt.Sprintf("%s %s has %d bars", asset, d, n))
			default:
				out.Bars++
			}
		}
		if leaving && fact.LeaveDate < last {
			if fact.ReturnBasis == "unavailable" {
				out.DelistedUnavailable++
			} else {
				out.DelistedObserved++
			}
		}
	}
	if len(problems) > 0 {
		shown := problems[:min(len(problems), 10)]
		return out, fmt.Errorf("coverage failed with %d problems: %s", len(problems), strings.Join(shown, "; "))
	}
	return out, nil
}
