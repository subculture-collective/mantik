package alpaca

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/feedcollector"
)

type loopScript struct {
	at     time.Time
	runs   []CollectorSpec
	stops  []string
	errs   []error
	waits  []time.Duration
	cancel context.CancelFunc
}

func (s *loopScript) loop() CollectorLoop {
	return CollectorLoop{
		Session: SessionSpec{ID: "spy", Count: 16, IntervalSeconds: 30}, WindowSeconds: 480,
		Binding: Binding{APIURL: "http://127.0.0.1:1", ReceiverID: "receiver", CollectorRegistrationID: "spy-iex"},
		Now:     func() time.Time { return s.at },
		Wait: func(_ context.Context, d time.Duration) error {
			s.waits = append(s.waits, d)
			s.at = s.at.Add(max(d, time.Second))
			return nil
		},
		Run: func(_ context.Context, spec CollectorSpec) (CollectorStatus, error) {
			s.runs = append(s.runs, spec)
			i := len(s.runs) - 1
			if i >= len(s.stops) {
				s.cancel()
				return CollectorStatus{StopCode: "cancelled"}, context.Canceled
			}
			var err error
			if i < len(s.errs) {
				err = s.errs[i]
			}
			return CollectorStatus{StopCode: s.stops[i]}, err
		},
	}
}

// Monday 10:00 New York.
var loopOpenClock = time.Date(2026, 11, 9, 15, 0, 0, 0, time.UTC)

func TestCollectorLoopRepeatsRunsWithFreshIdentities(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &loopScript{at: loopOpenClock, cancel: cancel, stops: []string{"declared_count_completed", "window_deadline"}}
	if err := s.loop().RunCollectorLoop(ctx); err != nil {
		t.Fatal(err)
	}
	if len(s.runs) != 3 || s.waits[0] != 0 {
		t.Fatal(len(s.runs), s.waits)
	}
	seen := map[string]bool{}
	for _, spec := range s.runs {
		if seen[spec.Session.ID] || spec.OwnerID != spec.Session.ID || spec.RegularSession.MaxDurationSeconds != 480 || !strings.HasPrefix(spec.Session.ID, "spy-") || len(spec.Session.ID) > 31 {
			t.Fatal(spec)
		}
		seen[spec.Session.ID] = true
	}
}

// A closed market reads the calendar every closedCalendarRefresh and never
// waits past the next open.
func TestCollectorLoopRefreshesTheCalendarUntilTheNextOpen(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		start   time.Time
		waits   []time.Duration
		reopens time.Time
	}{
		{"before the open", time.Date(2026, 11, 9, 6, 0, 0, 0, zone), []time.Duration{3 * time.Hour, 30 * time.Minute}, time.Date(2026, 11, 9, 9, 30, 0, 0, zone)},
		{"after the close", time.Date(2026, 11, 9, 17, 0, 0, 0, zone), []time.Duration{3 * time.Hour, 3 * time.Hour, 3 * time.Hour, 3 * time.Hour, 3 * time.Hour, 90 * time.Minute}, time.Date(2026, 11, 10, 9, 30, 0, 0, zone)},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stops := make([]string, len(c.waits))
			for i := range stops {
				stops[i] = "regular_session_closed"
			}
			s := &loopScript{at: c.start.UTC(), cancel: cancel, stops: stops}
			if err := s.loop().RunCollectorLoop(ctx); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(s.waits[:len(c.waits)], c.waits) || !s.at.Equal(c.reopens) {
				t.Fatal(s.waits, s.at)
			}
		})
	}
}

// A weekend and a holiday weekend stay far from the journal's 256 captures
// and the registry's 4096 commands. A closed run reads one calendar and sends
// four commands: claim, two renewals and stop.
func TestCollectorLoopClosedRunsFitAWeekendAndAHoliday(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	const commandsPerClosedRun = 4
	for name, c := range map[string]struct {
		start time.Time
		after time.Time
	}{
		"weekend": {time.Date(2026, 11, 13, 16, 0, 0, 0, zone), time.Date(2026, 11, 16, 9, 30, 0, 0, zone)},
		// Thursday close to Monday open, as around Good Friday.
		"holiday weekend": {time.Date(2027, 3, 25, 16, 0, 0, 0, zone), time.Date(2027, 3, 29, 9, 30, 0, 0, zone)},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &loopScript{at: c.start.UTC(), cancel: cancel, stops: slices.Repeat([]string{"regular_session_closed"}, 200)}
			loop := s.loop()
			stopAtOpen := loop.Wait
			loop.Wait = func(ctx context.Context, d time.Duration) error {
				if err := stopAtOpen(ctx, d); err != nil {
					return err
				}
				if !s.at.Before(c.after) {
					cancel()
				}
				return ctx.Err()
			}
			if err := loop.RunCollectorLoop(ctx); err != nil {
				t.Fatal(err)
			}
			if !s.at.Equal(c.after) {
				t.Fatal("loop did not stop at the open", s.at)
			}
			// 90 hours is 30 refreshes, so a run's captures and commands stay
			// under an eighth of the journal and the retention worker's limits.
			if len(s.runs) > 31 || len(s.runs) > MaxCaptures/8 || len(s.runs)*commandsPerClosedRun > feedcollector.MaxCommands/16 {
				t.Fatal(len(s.runs))
			}
			// A calendar read stays well inside the 24-hour freshness limit.
			for _, d := range s.waits {
				if d > closedCalendarRefresh {
					t.Fatal(d)
				}
			}
		})
	}
}

func TestNextRegularOpen(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ now, want time.Time }{
		{time.Date(2026, 11, 9, 8, 0, 0, 0, zone), time.Date(2026, 11, 9, 9, 30, 0, 0, zone)},
		{time.Date(2026, 11, 9, 9, 30, 0, 0, zone), time.Date(2026, 11, 10, 9, 30, 0, 0, zone)},
		{time.Date(2026, 11, 14, 12, 0, 0, 0, zone), time.Date(2026, 11, 16, 9, 30, 0, 0, zone)},
	} {
		if got := nextRegularOpen(c.now); !got.Equal(c.want) {
			t.Fatal(c.now, got, c.want)
		}
	}
}

func TestCollectorLoopStopsAfterRepeatedFailures(t *testing.T) {
	fault := errors.New("provider refused")
	s := &loopScript{at: loopOpenClock, cancel: func() {}, stops: []string{"", "", "", "", ""}, errs: []error{fault, fault, fault, fault, fault}}
	err := s.loop().RunCollectorLoop(t.Context())
	if !errors.Is(err, fault) || len(s.runs) != maxLoopFailures {
		t.Fatal(err, len(s.runs))
	}
	for _, d := range s.waits {
		if d != loopFailureDelay {
			t.Fatal(s.waits)
		}
	}
}

// A successful run clears the failure count.
func TestCollectorLoopRecoversBetweenFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fault := errors.New("transient")
	stops, errs := []string{}, []error{}
	for range 3 {
		stops, errs = append(stops, "", "", "", "", "declared_count_completed"), append(errs, fault, fault, fault, fault, nil)
	}
	s := &loopScript{at: loopOpenClock, cancel: cancel, stops: stops, errs: errs}
	if err := s.loop().RunCollectorLoop(ctx); err != nil || len(s.runs) != 16 {
		t.Fatal(err, len(s.runs))
	}
}

func TestCollectorLoopRejectsUnsafeConfiguration(t *testing.T) {
	s := &loopScript{at: loopOpenClock}
	for name, change := range map[string]func(*CollectorLoop){
		"long prefix": func(l *CollectorLoop) { l.Session.ID = strings.Repeat("a", 16) },
		"no window":   func(l *CollectorLoop) { l.WindowSeconds = 0 },
	} {
		l := s.loop()
		change(&l)
		if err := l.RunCollectorLoop(t.Context()); err == nil {
			t.Fatal(name)
		}
	}
	if len(s.runs) != 0 {
		t.Fatal("run started from invalid configuration")
	}
}
