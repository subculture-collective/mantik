package backtest

import "time"

// exchangeSession reports whether d (a date at UTC midnight) is a regular
// NYSE trading day: a weekday that is not an exchange holiday or one of the
// unscheduled full-day closures since 2001. The pay-lag rule counts sessions
// with it, because the dividends it reads can lie outside the gate calendar.
func exchangeSession(d time.Time) bool {
	if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		return false
	}
	switch d.Format(time.DateOnly) {
	case "2001-09-11", "2001-09-12", "2001-09-13", "2001-09-14", "2004-06-11",
		"2007-01-02", "2012-10-29", "2012-10-30", "2018-12-05", "2025-01-09":
		return false
	}
	y := d.Year()
	for _, h := range []time.Time{
		utcDate(y, time.January, 1), // a Saturday New Year's Day is not observed
		nthWeekday(y, time.January, time.Monday, 3),
		nthWeekday(y, time.February, time.Monday, 3),
		goodFriday(y),
		nthWeekday(y, time.June, time.Monday, 1).AddDate(0, 0, -7),
		observedHoliday(y, time.July, 4),
		nthWeekday(y, time.September, time.Monday, 1),
		nthWeekday(y, time.November, time.Thursday, 4),
		observedHoliday(y, time.December, 25),
	} {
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

// sessionsAfter counts exchange sessions s with from < s <= to.
func sessionsAfter(from, to time.Time) int {
	n := 0
	for d := from.AddDate(0, 0, 1); !d.After(to); d = d.AddDate(0, 0, 1) {
		if exchangeSession(d) {
			n++
		}
	}
	return n
}

// addSessions returns the n-th exchange session after from, or from when n is 0.
func addSessions(from time.Time, n int) time.Time {
	d := from
	for n > 0 {
		d = d.AddDate(0, 0, 1)
		if exchangeSession(d) {
			n--
		}
	}
	return d
}
