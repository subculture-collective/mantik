package main

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
)

func TestSessionSamples(t *testing.T) {
	d := day{Date: "2026-12-18", Book: "trial", Samples: map[string]sample{}}
	if got := check(d); len(got.Gaps) != 4 {
		t.Fatal(got)
	}
	ready := domain.CapabilityReadiness{Ready: true}
	for i, name := range []string{"before", "early", "middle", "after"} {
		at := time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC).Add(time.Duration([]int{-10, 25, 210, 400}[i]) * time.Minute)
		s := sample{TimersOK: true, Reconciled: true, Exposed: []string{"CRM"}, Fresh: []string{"CRM"}}
		s.Operations.Readiness = domain.ReadinessReport{At: at, Ready: true, Capabilities: map[string]domain.CapabilityReadiness{"book_protective_monitoring": ready}}
		for _, capability := range []string{"protective_monitoring", "action_delivery"} {
			reviewed := at
			if i == 3 {
				reviewed = at.Add(-11 * time.Minute)
			}
			w := domain.WorkerHealth{Book: d.Book, Capability: capability, IntervalMillis: 60000, At: at, CoveredSymbols: s.Exposed, Session: &domain.BookReviewSession{Date: d.Date, Successful: []int{0, 25, 210, 389}[i], LastSuccessAt: reviewed, LastReviewAt: reviewed}}
			s.Operations.BookWorkers = append(s.Operations.BookWorkers, domain.BookWorkerStatus{Book: d.Book, Capability: capability, Readiness: ready, Worker: w})
		}
		d.Samples[name] = s
	}
	if got := check(d); len(got.Gaps) != 0 || got.Successful != 389 {
		t.Fatal(got)
	}
	s := d.Samples["early"]
	s.Fresh = nil
	s.TimersOK = false
	s.Reconciled = false
	d.Samples["early"] = s
	d.Samples["after"].Operations.BookWorkers[0].Worker.Session.Failed = 3
	d.Samples["after"].Operations.BookWorkers[0].Worker.Session.Missed = 1
	if got := check(d); got.Failed != 3 || got.Missed != 1 || len(got.Gaps) != 5 {
		t.Fatal(got)
	}
}
