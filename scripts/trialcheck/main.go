// Command trialcheck reads one private day's operating samples on stdin.
// It reports gaps without printing book identities, orders or credentials.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

type day struct {
	Date    string
	Book    string
	Samples map[string]sample
}

type sample struct {
	Operations           domain.OperationsSnapshot
	TimersOK, Reconciled bool
	// Exposed includes pending orders. Fresh contains independently checked quotes.
	Exposed, Fresh []string
}

type result struct {
	Gaps                       []string
	Successful, Failed, Missed int
}

func check(d day) result {
	r := result{Gaps: []string{}}
	date, err := time.Parse(time.DateOnly, d.Date)
	open, close, ok := exchangecalendar.RegularWindow(date.Add(16 * time.Hour))
	if err != nil || !ok || d.Book == "" {
		return result{Gaps: []string{"invalid session or missing book"}}
	}
	slots := []struct {
		name string
		at   time.Time
	}{
		{"before", open.Add(-10 * time.Minute)}, {"early", open.Add(25 * time.Minute)},
		{"middle", open.Add(210 * time.Minute)}, {"after", close.Add(10 * time.Minute)},
	}
	if !slots[2].at.Before(close) {
		slots[2].at = open.Add(close.Sub(open) / 2)
	}
	previous := map[string]domain.BookReviewSession{}
	for _, slot := range slots {
		s, found := d.Samples[slot.name]
		gap := func(reason string) { r.Gaps = append(r.Gaps, slot.name+" "+reason) }
		if !found {
			gap("missing sample")
			continue
		}
		at := s.Operations.Readiness.At
		if at.Before(slot.at) || at.Sub(slot.at) > 5*time.Minute {
			gap("outside sample window")
			continue
		}
		if !s.TimersOK {
			gap("timers unconfirmed")
		}
		if !s.Reconciled || s.Exposed == nil {
			gap("broker reconciliation unconfirmed")
		}
		if !s.Operations.Readiness.Ready {
			gap("service unavailable")
		}
		regular := !at.Before(open) && at.Before(close)
		if regular && !s.Operations.Readiness.Capabilities["book_protective_monitoring"].Ready {
			gap("book protection unavailable")
		}
		for _, name := range []string{"protective_monitoring", "action_delivery"} {
			var rows []domain.BookWorkerStatus
			for _, b := range s.Operations.BookWorkers {
				if b.Book == d.Book && b.Capability == name {
					rows = append(rows, b)
				}
			}
			if len(rows) != 1 {
				gap(name + " missing or duplicate")
				continue
			}
			b := rows[0]
			w := b.Worker
			if w.Book != d.Book || w.Capability != name || w.Stopped || w.At.After(at) || w.IntervalMillis <= 0 || w.IntervalMillis > 60000 || at.Sub(w.At) > 10*time.Second+3*time.Duration(w.IntervalMillis)*time.Millisecond {
				gap(name + " invalid heartbeat")
			}
			if regular {
				if !b.Readiness.Ready || len(w.UncoveredSymbols) > 0 {
					gap(name + " degraded")
				}
				for _, sym := range s.Exposed {
					if !slices.Contains(w.CoveredSymbols, sym) || !slices.Contains(s.Fresh, sym) {
						gap(name + " incomplete quote coverage")
						break
					}
				}
			}
			if at.Before(open) {
				continue
			}
			session := w.Session
			if session == nil || session.Date != d.Date || session.Successful <= 0 || session.LastSuccessAt.Before(open) || session.LastSuccessAt.After(at) || !session.LastSuccessAt.Before(close) {
				gap(name + " missing session success")
				continue
			}
			prev := previous[name]
			if session.Successful <= prev.Successful || !session.LastSuccessAt.After(prev.LastSuccessAt) || session.Failed < prev.Failed || session.Missed < prev.Missed {
				gap(name + " stalled or reset counts")
			}
			if session.Failed != 0 || session.Missed != 0 {
				gap(name + " failed or missed reviews")
			}
			previous[name] = *session
			// Both capabilities report the same supervisor cycle.
			if name == "protective_monitoring" {
				r.Successful, r.Failed, r.Missed = session.Successful, session.Failed, session.Missed
			}
		}
	}
	return r
}

func main() {
	var d day
	dec := json.NewDecoder(os.Stdin)
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF {
		fmt.Fprintln(os.Stderr, "invalid trial sample document")
		os.Exit(2)
	}
	r := check(d)
	if json.NewEncoder(os.Stdout).Encode(r) != nil {
		os.Exit(2)
	}
	if len(r.Gaps) > 0 {
		os.Exit(1)
	}
}
