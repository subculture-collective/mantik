package backtest

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// The pay-lag rule counts NYSE sessions with exchangecalendar.Session,
// because the dividends it reads can lie outside the gate calendar.

// sessionsAfter counts exchange sessions s with from < s <= to.
func sessionsAfter(from, to time.Time) int {
	n := 0
	for d := from.AddDate(0, 0, 1); !d.After(to); d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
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
		if exchangecalendar.Session(d) {
			n--
		}
	}
	return d
}
