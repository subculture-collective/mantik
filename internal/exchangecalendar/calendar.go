// Package exchangecalendar is the NYSE session calendar: weekdays without the
// exchange's scheduled holidays or its unscheduled full-day closures. It is
// checked from 1993, the year SPY began trading.
//
// The exchange publishes its holiday schedule years ahead, so a scheduled
// holiday is known long before it falls. An unscheduled closure (a national
// day of mourning, a storm, September 2001) is not. At gives the calendar as
// it stood at one instant: it counts an unscheduled closure only from that
// closure's own date, although most were announced one to six days earlier.
// Nothing here reads a bar or a price.
package exchangecalendar

import (
	"slices"
	"time"
	_ "time/tzdata"
)

// Version names these rules. A strategy that reads the calendar binds this
// version into its identity, so a corrected calendar gives a new strategy ID.
const Version = "nyse-sessions-v1"

// From is the first date the calendar is checked against published session
// counts. Calendar values for earlier dates are unavailable.
var From = time.Date(1993, time.January, 1, 0, 0, 0, 0, time.UTC)

// closures are the unscheduled full-day closures since From.
var closures = []string{
	"1994-04-27",                                           // President Nixon's funeral
	"2001-09-11", "2001-09-12", "2001-09-13", "2001-09-14", // September 11 attacks
	"2004-06-11",               // President Reagan's funeral
	"2007-01-02",               // President Ford's funeral
	"2012-10-29", "2012-10-30", // Hurricane Sandy
	"2018-12-05", // President George H. W. Bush's funeral
	"2025-01-09", // President Carter's funeral
}

var newYork = func() *time.Location {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return zone
}()

// NewYork returns the exchange-local clock, including daylight saving time.
func NewYork(t time.Time) time.Time { return t.In(newYork) }

// Session reports whether day (a civil date at UTC midnight) was a regular
// NYSE session, counting every listed closure.
func Session(day time.Time) bool { return session(day, "9999-12-31") }

// AsOf is the calendar as it stood on one New York date: every scheduled
// holiday, and the unscheduled closures dated on or before that date.
type AsOf struct{ known string }

// At is the calendar as it stood at t.
func At(t time.Time) AsOf { return AsOf{t.In(newYork).Format(time.DateOnly)} }

// Session reports whether day was a session as the calendar stood.
func (c AsOf) Session(day time.Time) bool { return session(day, c.known) }

// NextOpen is the first session whose 09:30 New York open is after t, as the
// calendar stood at t: the session at whose open a decision made at t fills.
// It is false before From.
func NextOpen(t time.Time) (time.Time, bool) {
	c := At(t)
	local := t.In(newYork)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if day.Before(From) {
		return time.Time{}, false
	}
	for range 31 {
		open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, newYork)
		if open.After(t) && c.Session(day) {
			return day, true
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}, false
}

// Phase names the part of the trading day at one instant.
type Phase string

const (
	Closed     Phase = "closed"
	Overnight  Phase = "overnight"
	PreMarket  Phase = "pre-market"
	Regular    Phase = "regular hours"
	AfterHours Phase = "after hours"
)

// PhaseAt is the part of the trading day at t. Since 6 December 2026 Nasdaq,
// NYSE Arca and Cboe EDGX trade 23 hours a day: from 21:00 New York time on
// the night before a session to 20:00 on it. It does not know the half days
// that end regular hours at 13:00.
func PhaseAt(t time.Time) Phase {
	local := t.In(newYork)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	minute := local.Hour()*60 + local.Minute()
	c := At(t)
	switch {
	case minute >= 21*60:
		if c.Session(day.AddDate(0, 0, 1)) {
			return Overnight
		}
		return Closed
	case minute >= 20*60 || !c.Session(day):
		return Closed
	case minute < 4*60:
		return Overnight
	case minute < 9*60+30:
		return PreMarket
	case minute < 16*60:
		return Regular
	}
	return AfterHours
}

// Previous is the last session before day, as the calendar stood. It is false
// before From.
func (c AsOf) Previous(day time.Time) (time.Time, bool) {
	for d := day.AddDate(0, 0, -1); !d.Before(From); d = d.AddDate(0, 0, -1) {
		if c.Session(d) {
			return d, true
		}
	}
	return time.Time{}, false
}

// InMonth gives a session's trading day of its calendar month, counted from
// the start (1 is the month's first session) and from the end (1 is its last
// session), as the calendar stood. Both are 0 when day is not a session or
// is before From.
func (c AsOf) InMonth(day time.Time) (fromStart, fromEnd int) {
	if day.Before(From) || !c.Session(day) {
		return 0, 0
	}
	first := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
	for d := first; d.Month() == day.Month(); d = d.AddDate(0, 0, 1) {
		if !c.Session(d) {
			continue
		}
		if !d.After(day) {
			fromStart++
		}
		if !d.Before(day) {
			fromEnd++
		}
	}
	return fromStart, fromEnd
}

func session(d time.Time, known string) bool {
	if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		return false
	}
	date := d.Format(time.DateOnly)
	if date <= known && slices.Contains(closures, date) {
		return false
	}
	y := d.Year()
	holidays := []time.Time{
		utcDate(y, time.January, 1), // a Saturday New Year's Day is not observed
		nthWeekday(y, time.February, time.Monday, 3),
		goodFriday(y),
		nthWeekday(y, time.June, time.Monday, 1).AddDate(0, 0, -7),
		observedHoliday(y, time.July, 4),
		nthWeekday(y, time.September, time.Monday, 1),
		nthWeekday(y, time.November, time.Thursday, 4),
		observedHoliday(y, time.December, 25),
	}
	// The exchange first closed for Martin Luther King Jr. Day in 1998.
	if y >= 1998 {
		holidays = append(holidays, nthWeekday(y, time.January, time.Monday, 3))
	}
	for _, h := range holidays {
		if d.Equal(h) || h.Weekday() == time.Sunday && d.Equal(h.AddDate(0, 0, 1)) {
			return false
		}
	}
	return y < 2022 || !d.Equal(observedHoliday(y, time.June, 19))
}

func utcDate(y int, m time.Month, day int) time.Time {
	return time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
}

// observedHoliday moves a Saturday holiday to Friday and a Sunday one to Monday.
func observedHoliday(y int, m time.Month, day int) time.Time {
	d := utcDate(y, m, day)
	switch d.Weekday() {
	case time.Saturday:
		return d.AddDate(0, 0, -1)
	case time.Sunday:
		return d.AddDate(0, 0, 1)
	}
	return d
}

func nthWeekday(y int, m time.Month, weekday time.Weekday, n int) time.Time {
	d := utcDate(y, m, 1)
	return d.AddDate(0, 0, (int(weekday)-int(d.Weekday())+7)%7+7*(n-1))
}

// goodFriday uses the Gregorian Easter computation (Meeus/Jones/Butcher).
func goodFriday(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e, f := b/4, b%4, (b+8)/25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	return utcDate(y, time.Month((h+l-7*m+114)/31), (h+l-7*m+114)%31+1).AddDate(0, 0, -2)
}

// EarlyClose covers the regularly published 13:00 New York closes. Full
// holidays remain excluded by exchangecalendar.Session.
func EarlyClose(day time.Time) bool {
	if day.Month() == time.December && day.Day() == 24 || day.Month() == time.July && day.Day() == 3 {
		return true
	}
	return day.Month() == time.November && day.Weekday() == time.Friday && day.Day() >= 23 && day.Day() <= 29
}

// RegularWindow returns the scheduled regular session for the New York
// civil date containing at. It is a reporting clock, never an order grant.
func RegularWindow(at time.Time) (open, close time.Time, ok bool) {
	local := NewYork(at)
	y, m, d := local.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if !At(at).Session(day) {
		return time.Time{}, time.Time{}, false
	}
	hour := 16
	if EarlyClose(day) {
		hour = 13
	}
	return time.Date(y, m, d, 9, 30, 0, 0, local.Location()).UTC(), time.Date(y, m, d, hour, 0, 0, 0, local.Location()).UTC(), true
}
