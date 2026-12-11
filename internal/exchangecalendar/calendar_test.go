package exchangecalendar

import (
	"testing"
	"time"
)

func day(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func count(from, to string) int {
	n := 0
	for d := day(from); !d.After(day(to)); d = d.AddDate(0, 0, 1) {
		if Session(d) {
			n++
		}
	}
	return n
}

// Published NYSE session counts per year. 1993-1997 have no Martin Luther
// King Jr. Day closure; 1994 has the Nixon closure, 2001 four September days,
// and 2022 on Juneteenth.
func TestSessionsMatchPublishedYearCounts(t *testing.T) {
	want := map[int]int{1993: 253, 1994: 252, 1995: 252, 1996: 254, 1997: 253, 1998: 252, 1999: 252, 2000: 252, 2001: 248, 2004: 252, 2006: 251, 2007: 251, 2008: 253, 2012: 250, 2016: 252, 2017: 251, 2018: 251, 2019: 252, 2020: 253, 2021: 252, 2022: 251, 2023: 250, 2024: 252, 2025: 250}
	for y, n := range want {
		if got := count(time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)); got != n {
			t.Errorf("%d: %d sessions, want %d", y, got, n)
		}
	}
	// SPY's 8,521 Tiingo rows from 1993-01-29 to 2026-12-04, as counted in
	// docs/research/pre-2016-daily-history-source.md.
	if got := count("1993-01-29", "2026-12-04"); got != 8521 {
		t.Fatalf("SPY's history spans %d sessions, want 8521", got)
	}
	for date, open := range map[string]bool{"1997-01-20": true, "1998-01-19": false, "1994-04-27": false, "1993-12-31": true, "1993-12-24": false, "2012-10-31": true} {
		if Session(day(date)) != open {
			t.Errorf("%s session %t", date, !open)
		}
	}
}

// An unscheduled closure counts only from its own date; scheduled holidays
// always count.
func TestUnscheduledClosuresCountFromTheirOwnDate(t *testing.T) {
	at := func(s string) AsOf {
		return At(time.Date(day(s).Year(), day(s).Month(), day(s).Day(), 16, 30, 0, 0, newYork))
	}
	sandy := day("2012-10-29")
	if !at("2012-10-26").Session(sandy) || at("2012-10-29").Session(sandy) || Session(sandy) {
		t.Fatal("Sandy closure")
	}
	if at("2012-10-26").Session(day("2012-11-22")) {
		t.Fatal("Thanksgiving is published in advance")
	}
	// 16:30 New York on 2012-10-28 is 20:30 UTC, still the 28th there.
	if !At(time.Date(2012, 10, 28, 23, 0, 0, 0, time.UTC)).Session(sandy) {
		t.Fatal("closure known before its New York date")
	}
}

func TestNextOpenAndMonthPositions(t *testing.T) {
	ny := func(s string, h, m int) time.Time {
		d := day(s)
		return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, newYork)
	}
	for _, c := range []struct {
		at         time.Time
		next       string
		start, end int
	}{
		{ny("2026-01-29", 16, 30), "2026-01-30", 20, 1},  // Thursday: Friday is January's last session
		{ny("2026-01-30", 16, 30), "2026-02-02", 1, 19},  // over the weekend into February
		{ny("2026-02-02", 9, 29), "2026-02-02", 1, 19},   // before the open, the same day
		{ny("2026-02-02", 9, 30), "2026-02-03", 2, 18},   // at the open, the next day
		{ny("2026-02-13", 16, 30), "2026-02-17", 11, 9},  // over Presidents' Day
		{ny("2018-12-04", 16, 30), "2018-12-05", 3, 18},  // the Bush closure counts from its own date
		{ny("2012-10-25", 16, 30), "2012-10-26", 20, 4},  // Sandy was not known
		{ny("2012-10-31", 16, 30), "2012-11-01", 1, 21},  // known by then
		{ny("1994-04-26", 16, 30), "1994-04-27", 18, 3},  // the Nixon closure counts from its date
		{ny("1997-01-17", 16, 30), "1997-01-20", 13, 10}, // no King holiday before 1998
	} {
		next, ok := NextOpen(c.at)
		if !ok || next.Format(time.DateOnly) != c.next {
			t.Errorf("decision at %s fills on %s, want %s", c.at, next.Format(time.DateOnly), c.next)
			continue
		}
		if s, e := At(c.at).InMonth(next); s != c.start || e != c.end {
			t.Errorf("%s is trading day %d from the start and %d from the end, want %d and %d", c.next, s, e, c.start, c.end)
		}
	}
	if _, ok := NextOpen(ny("1992-12-31", 16, 30)); ok {
		t.Fatal("calendar before From")
	}
	if prev, ok := At(ny("2026-02-17", 16, 30)).Previous(day("2026-02-17")); !ok || prev.Format(time.DateOnly) != "2026-02-13" {
		t.Fatal("previous", prev)
	}
	if _, ok := At(ny("1993-01-05", 16, 30)).Previous(day("1993-01-04")); ok {
		t.Fatal("previous before From")
	}
	if s, e := At(ny("2026-02-13", 16, 30)).InMonth(day("2026-02-16")); s != 0 || e != 0 {
		t.Fatal("a holiday has no position")
	}
}

func TestPhaseAt(t *testing.T) {
	for at, want := range map[string]Phase{
		"2026-12-13 20:59": Closed, // Sunday
		"2026-12-13 21:00": Overnight,
		"2026-12-14 03:59": Overnight,
		"2026-12-14 04:00": PreMarket,
		"2026-12-14 09:29": PreMarket,
		"2026-12-14 09:30": Regular,
		"2026-12-14 15:59": Regular,
		"2026-12-14 16:00": AfterHours,
		"2026-12-14 20:00": Closed,
		"2026-12-14 21:00": Overnight,
		"2026-12-18 19:59": AfterHours, // Friday
		"2026-12-18 21:00": Closed,
		"2026-12-19 12:00": Closed,
		"2026-12-24 21:00": Closed, // Christmas is the next day
		"2026-12-25 10:00": Closed,
	} {
		local, err := time.ParseInLocation("2006-01-02 15:04", at, newYork)
		if err != nil {
			t.Fatal(err)
		}
		if got := PhaseAt(local); got != want {
			t.Errorf("%s is %s, want %s", at, got, want)
		}
	}
}
