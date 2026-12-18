package service

import (
	"testing"
	"time"
)

func TestPortfolioRecurringWindows(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s := PortfolioSchedule{Start: start, End: start.AddDate(0, 1, 0), Recurrence: &PortfolioRecurrence{Stock: true, Kalshi: true}}
	tests := []struct {
		name, venue            string
		at, wantStart, wantEnd time.Time
		ok                     bool
	}{
		{"stock regular", "stock", time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC), time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC), time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC), true},
		{"stock before open", "stock", time.Date(2026, 12, 18, 14, 29, 0, 0, time.UTC), time.Time{}, time.Time{}, false},
		{"stock weekend", "stock", time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC), time.Time{}, time.Time{}, false},
		{"kalshi New York day", "kalshi", time.Date(2026, 12, 18, 23, 59, 0, 0, time.UTC), time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC), time.Date(2026, 12, 19, 5, 0, 0, 0, time.UTC), true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotStart, gotEnd, gotOK := s.window(test.at, test.venue)
			if gotOK != test.ok || gotOK && (!gotStart.Equal(test.wantStart) || !gotEnd.Equal(test.wantEnd)) {
				t.Fatal(gotStart, gotEnd, gotOK)
			}
		})
	}
}

func TestPortfolioRecurringWindowEarlyCloseAndLegacyWindow(t *testing.T) {
	outerStart := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	outerEnd := time.Date(2026, 11, 27, 17, 30, 0, 0, time.UTC)
	s := PortfolioSchedule{Start: outerStart, End: outerEnd, Recurrence: &PortfolioRecurrence{Stock: true}}
	start, end, ok := s.window(time.Date(2026, 11, 27, 16, 30, 0, 0, time.UTC), "stock")
	if !ok || !start.Equal(outerStart) || !end.Equal(outerEnd) {
		t.Fatal(start, end, ok)
	}
	legacy := PortfolioSchedule{Start: outerStart, End: outerEnd}
	start, end, ok = legacy.window(outerStart.Add(time.Second), "stock")
	if !ok || !start.Equal(outerStart) || !end.Equal(outerEnd) || !legacy.validRecurrence() {
		t.Fatal(start, end, ok)
	}
}

func TestPortfolioRecurringKalshiClipsEntryAtNewYorkMidnight(t *testing.T) {
	s := PortfolioSchedule{Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Recurrence: &PortfolioRecurrence{Kalshi: true}}
	at := time.Date(2026, 12, 19, 4, 59, 0, 0, time.UTC) // 23:59 New York
	expires, ok := s.entryExpiry(at, at.Add(10*time.Minute), "kalshi")
	if !ok || !expires.Equal(time.Date(2026, 12, 19, 5, 0, 0, 0, time.UTC)) {
		t.Fatal(expires, ok)
	}
}
