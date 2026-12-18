package operational

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
)

func TestBookSessionCoverage(t *testing.T) {
	open := time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC)
	var w domain.WorkerHealth
	var state domain.State
	report := func(at time.Time, code string, stopped bool, prior time.Time) {
		t.Helper()
		next := domain.WorkerHealth{WorkerID: "supervisor", Book: "paper", Capability: "protective_monitoring", At: at, IntervalMillis: 60000, ErrorCode: code, Stopped: stopped}
		r := domain.WorkerReport{WorkerHealth: next, PriorFailureAt: prior}
		if !prior.IsZero() {
			r.PriorErrorCode = "storage_unavailable"
		}
		if _, err := Report(&state, r); err != nil {
			t.Fatal(err)
		}
		w = state.Operations.BookWorkers[BookWorkerKey(next.Book, next.Capability)]
	}
	report(open.Add(-time.Minute), "quote_unavailable", false, time.Time{})
	if bookSessionAt(w, open.Add(-time.Second)) != nil {
		t.Fatal("pre-open created a session")
	}
	report(open.Add(9*time.Second), "", false, time.Time{})
	first := w.Session
	failed := open.Add(69 * time.Second)
	report(failed, "quote_unavailable", false, failed)
	report(failed, "quote_unavailable", false, failed)
	if first.Failed != 0 || w.Session.Failed != 1 || w.FailedCycles != 2 { // one pre-open failure and one in-session failure
		t.Fatal("aliased counts or duplicated failure")
	}
	at := open.Add(4*time.Minute + 9*time.Second)
	report(at, "", false, at.Add(-time.Minute))
	s := w.Session
	if s.Successful != 2 || s.Failed != 2 || s.Missed != 1 || !s.LastReviewAt.Equal(at) || !s.LastSuccessAt.Equal(at) || !s.LastFailureAt.Equal(at.Add(-time.Minute)) {
		t.Fatal(s)
	}
	report(at.Add(time.Minute), "", true, time.Time{})
	got := bookSessionAt(w, at.Add(3*time.Minute))
	if got.Missed != 3 || s.Missed != 1 || got.Successful != 2 {
		t.Fatal("trailing outage or mutation", got)
	}
	report(open.Add(7*time.Hour), "quote_unavailable", false, time.Time{})
	friday := bookSessionAt(w, open.Add(7*time.Hour))
	sunday := bookSessionAt(w, open.AddDate(0, 0, 2))
	if *friday != *sunday || friday.Missed != 386 {
		t.Fatal("off-hours changed the session", friday, sunday)
	}
	monday := open.AddDate(0, 0, 3)
	if got := bookSessionAt(w, monday.Add(3*time.Minute)); got.Successful != 0 || got.Missed != 2 || got.Date != "2026-12-21" {
		t.Fatal(got)
	}
	report(monday.Add(30*time.Second), "", false, time.Time{})
	if w.Session.Successful != 1 || w.Session.Failed != 0 || w.Session.Missed != 0 {
		t.Fatal(w.Session)
	}
}

func TestBookSessionEarlyClose(t *testing.T) {
	at := time.Date(2026, 12, 24, 17, 59, 20, 0, time.UTC)
	w := domain.WorkerHealth{Book: "trial", At: at, IntervalMillis: 60000}
	updateBookSession(&w, domain.WorkerHealth{})
	if got := bookSessionAt(w, at.Add(time.Hour)); got == nil || got.Missed != w.Session.Missed {
		t.Fatal("missed reviews after the early close", got)
	}
}

func TestSessionDoesNotInventHistoryOnUpgrade(t *testing.T) {
	at := time.Date(2026, 12, 18, 23, 0, 0, 0, time.UTC)
	if got := bookSessionAt(domain.WorkerHealth{Book: "trial", At: at, IntervalMillis: 60000}, at); got != nil {
		t.Fatal(got)
	}
}
