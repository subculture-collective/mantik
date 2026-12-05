package backtest

import (
	"testing"
	"time"
)

// Published NYSE session counts, including the 2018-12-05 and 2025-01-09
// closures and Juneteenth from 2022.
func TestExchangeSessionsMatchPublishedYearCounts(t *testing.T) {
	want := map[int]int{2012: 250, 2016: 252, 2017: 251, 2018: 251, 2019: 252, 2020: 253, 2021: 252, 2022: 251, 2023: 250, 2024: 252, 2025: 250}
	for y, n := range want {
		if got := sessionsAfter(utcDate(y-1, time.December, 31), utcDate(y, time.December, 31)); got != n {
			t.Errorf("%d: %d sessions, want %d", y, got, n)
		}
	}
	// Thursday 2016-03-24 plus two sessions skips Good Friday and the weekend.
	if got := addSessions(utcDate(2016, time.March, 24), 2).Format(time.DateOnly); got != "2016-03-29" {
		t.Fatalf("addSessions %s", got)
	}
	if got := addSessions(utcDate(2016, time.March, 24), 0).Format(time.DateOnly); got != "2016-03-24" {
		t.Fatalf("zero lag %s", got)
	}
}
