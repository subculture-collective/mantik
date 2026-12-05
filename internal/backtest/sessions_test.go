package backtest

import (
	"testing"
	"time"
)

func TestPayLagCountsExchangeSessions(t *testing.T) {
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	if got := sessionsAfter(day(2017, time.December, 31), day(2018, time.December, 31)); got != 251 {
		t.Fatalf("2018 has %d sessions", got)
	}
	// Thursday 2016-03-24 plus two sessions skips Good Friday and the weekend.
	if got := addSessions(day(2016, time.March, 24), 2).Format(time.DateOnly); got != "2016-03-29" {
		t.Fatalf("addSessions %s", got)
	}
	if got := addSessions(day(2016, time.March, 24), 0).Format(time.DateOnly); got != "2016-03-24" {
		t.Fatalf("zero lag %s", got)
	}
}
