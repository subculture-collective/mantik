package operational

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// Scopes are independently inspectable; fixture readiness excludes real feeds.
var Scopes = []string{"process", "daily_bars", "storage", "feed_coverage", "action_delivery", "protective_monitoring", "book_protective_monitoring", "paper_outcome_collection", "paper_evaluation_assessment", "social_research_dispatch", "social_bluesky_intake", "sec_copy_intake", "sec_market_intake", "copy_follow_exit", "market_scan", "theory_check", "kalshi_weather", "kalshi_claims", "kalshi_collection", "kalshi_cycle", "paper_execution", "paper_decision", "paper_retention", "fixture_operation"}

// Readiness derives current availability without mutating persisted evidence.
func Readiness(state domain.State, now time.Time, storageOK bool, scope string) domain.ReadinessReport {
	report := domain.ReadinessReport{Scope: scope, At: now.UTC(), Mode: "paper_fixture", Capabilities: map[string]domain.CapabilityReadiness{}}
	cap := func(ready bool, status, code string, refs ...string) domain.CapabilityReadiness {
		return domain.CapabilityReadiness{Ready: ready, Status: status, Code: code, EvidenceRefs: refs}
	}
	report.Capabilities["process"] = cap(true, "ready", "http_process_up")
	report.Capabilities["storage"] = cap(storageOK, "ready", "snapshot_available")
	report.Capabilities["feed_coverage"] = cap(false, "not_configured", "real_feed_not_configured")
	report.Capabilities["social_bluesky_intake"] = cap(false, "not_configured", "social_bluesky_not_configured")
	report.Capabilities["sec_copy_intake"] = cap(false, "not_configured", "sec_copy_not_configured")
	report.Capabilities["sec_market_intake"] = cap(false, "not_configured", "sec_market_not_configured")
	report.Capabilities["copy_follow_exit"] = cap(false, "not_configured", "follow_exit_not_configured")
	report.Capabilities["market_scan"] = cap(false, "not_configured", "market_scan_not_configured")
	report.Capabilities["theory_check"] = cap(false, "not_configured", "theory_check_not_configured")
	report.Capabilities["kalshi_weather"] = cap(false, "not_configured", "kalshi_weather_not_configured")
	report.Capabilities["kalshi_claims"] = cap(false, "not_configured", "kalshi_claims_not_configured")
	report.Capabilities["kalshi_collection"] = cap(false, "not_configured", "kalshi_collection_not_configured")
	report.Capabilities["kalshi_cycle"] = cap(false, "not_configured", "kalshi_cycle_not_configured")
	if !storageOK {
		report.Capabilities["storage"] = cap(false, "unavailable", "storage_unavailable")
		report.Capabilities["action_delivery"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["protective_monitoring"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["paper_outcome_collection"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["paper_evaluation_assessment"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["social_research_dispatch"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["paper_execution"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["paper_decision"] = cap(false, "unknown", "storage_unavailable")
		report.Capabilities["paper_retention"] = cap(false, "unknown", "storage_unavailable")
	} else {
		// A copied state detects missing protection/stalled work immediately, even
		// before the worker persists its next observation of that condition.
		raw, err := json.Marshal(state)
		var observed domain.State
		if err == nil {
			err = json.Unmarshal(raw, &observed)
		}
		if err == nil {
			Sync(&observed, now)
		}
		for _, name := range []string{"action_delivery", "protective_monitoring", "paper_outcome_collection", "paper_evaluation_assessment", "social_research_dispatch", "paper_execution", "paper_decision", "paper_retention"} {
			value := cap(false, "not_configured", "worker_not_observed")
			if state.Operations != nil {
				w, ok := state.Operations.Workers[name]
				if ok {
					value = WorkerReadiness(w, now)
				}
			}
			if err != nil {
				value = cap(false, "unknown", "state_unreadable")
			} else {
				ids := make([]string, 0, len(observed.Routing.Timers.Exceptions))
				for id := range observed.Routing.Timers.Exceptions {
					ids = append(ids, id)
				}
				slices.Sort(ids)
				for _, id := range ids {
					e := observed.Routing.Timers.Exceptions[id]
					if e.Status == "open" && e.Capability == name {
						value = cap(false, "degraded", e.Code, "exception:"+id)
						break
					}
				}
			}
			report.Capabilities[name] = value
		}
	}
	report.Capabilities["book_protective_monitoring"] = bookProtectionReadiness(state, now, storageOK)
	report.Capabilities["fixture_operation"] = cap(report.Capabilities["storage"].Ready && report.Capabilities["action_delivery"].Ready && report.Capabilities["protective_monitoring"].Ready, "ready", "fixture_capabilities_available")
	if !report.Capabilities["fixture_operation"].Ready {
		report.Capabilities["fixture_operation"] = cap(false, "degraded", "fixture_capability_unavailable")
	}
	report.Ready = report.Capabilities[scope].Ready
	report.Status = "not_ready"
	if report.Ready {
		report.Status = "ready"
	}
	return report
}

// bookProtectionReadiness is deliberately distinct from the service worker.
// Include books reporting from ten minutes before the open so a worker
// that stops at the bell still counts. Operators must separately check
// configured books that never report.
func bookProtectionReadiness(state domain.State, now time.Time, storageOK bool) domain.CapabilityReadiness {
	cap := func(ready bool, status, code string, refs ...string) domain.CapabilityReadiness {
		return domain.CapabilityReadiness{Ready: ready, Status: status, Code: code, EvidenceRefs: refs}
	}
	open, close, inSession := exchangecalendar.RegularWindow(now)
	if !inSession || now.Before(open) || !now.Before(close) {
		return cap(false, "not_applicable", "regular_session_closed")
	}
	if !storageOK {
		return cap(false, "unknown", "storage_unavailable")
	}
	if state.Operations == nil {
		return cap(false, "not_configured", "book_worker_not_observed")
	}
	books := map[string]bool{}
	for _, w := range state.Operations.BookWorkers {
		if w.Book == "" || (w.Capability != "protective_monitoring" && w.Capability != "action_delivery") {
			continue
		}
		if !w.At.Before(open.Add(-10 * time.Minute)) {
			books[w.Book] = true
		}
	}
	if len(books) == 0 {
		return cap(false, "not_configured", "book_worker_not_observed")
	}
	names := make([]string, 0, len(books))
	for book := range books {
		names = append(names, book)
	}
	slices.Sort(names)
	for _, book := range names {
		for _, capability := range []string{"protective_monitoring", "action_delivery"} {
			w, ok := state.Operations.BookWorkers[BookWorkerKey(book, capability)]
			if !ok {
				return cap(false, "degraded", "book_worker_not_observed", "book:"+book, "capability:"+capability)
			}
			ready := WorkerReadiness(w, now)
			if !ready.Ready {
				return cap(false, "degraded", ready.Code, "book:"+book, "worker:"+w.WorkerID)
			}
			if w.LastSuccessAt.Before(open) {
				return cap(false, "degraded", "book_worker_not_started", "book:"+book, "worker:"+w.WorkerID)
			}
			if capability == "protective_monitoring" && len(w.UncoveredSymbols) > 0 {
				return cap(false, "degraded", "protected_symbol_uncovered", "book:"+book, "worker:"+w.WorkerID)
			}
		}
	}
	return cap(true, "ready", "book_safety_cycles_observed")
}

// WorkerReadiness derives what one persisted worker record shows at now.
func WorkerReadiness(w domain.WorkerHealth, now time.Time) domain.CapabilityReadiness {
	cap := func(ready bool, status, code string) domain.CapabilityReadiness {
		return domain.CapabilityReadiness{Ready: ready, Status: status, Code: code, EvidenceRefs: []string{"worker:" + w.WorkerID}}
	}
	limit := 10*time.Second + 3*time.Duration(w.IntervalMillis)*time.Millisecond
	switch {
	case now.Before(w.At):
		return cap(false, "degraded", "clock_backwards")
	case w.Stopped:
		return cap(false, "stopped", "worker_stopped")
	case now.Sub(w.At) > limit:
		return cap(false, "stale", "worker_heartbeat_stale")
	case w.ErrorCode != "":
		return cap(false, "degraded", w.ErrorCode)
	default:
		return cap(true, "ready", "worker_cycle_observed")
	}
}

// Inspect combines persisted exception records with fresh readiness derivation.
func Inspect(state domain.State, now time.Time) domain.OperationsSnapshot {
	workers := map[string]domain.WorkerHealth{}
	books := []domain.BookWorkerStatus{}
	if state.Operations != nil {
		workers = state.Operations.Workers
		for _, w := range state.Operations.BookWorkers {
			w.Session = bookSessionAt(w, now)
			ready := WorkerReadiness(w, now)
			status := domain.BookWorkerStatus{Book: w.Book, Capability: w.Capability, Readiness: ready, Worker: w}
			if !ready.Ready && !w.FailureSince.IsZero() && !now.Before(w.FailureSince) {
				status.DegradedSince = w.FailureSince
				status.DegradedForMillis = now.Sub(w.FailureSince).Milliseconds()
				status.AffectedSymbols = failedSymbols(w.LastFailureRefs)
			}
			books = append(books, status)
		}
	}
	slices.SortFunc(books, func(a, b domain.BookWorkerStatus) int {
		if c := strings.Compare(a.Book, b.Book); c != 0 {
			return c
		}
		return strings.Compare(a.Capability, b.Capability)
	})
	exceptions := []domain.OperationalException{}
	if state.Routing != nil && state.Routing.Timers != nil {
		for _, e := range state.Routing.Timers.Exceptions {
			exceptions = append(exceptions, e)
		}
	}
	slices.SortFunc(exceptions, func(a, b domain.OperationalException) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return domain.OperationsSnapshot{Readiness: Readiness(state, now, true, "storage"), Workers: workers, BookWorkers: books, Exceptions: exceptions}
}

// failedSymbols returns only explicit, bounded symbol references retained by a
// safety worker. All other references stay on WorkerHealth for inspection.
func failedSymbols(refs []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, ref := range refs {
		symbol, ok := strings.CutPrefix(ref, "symbol:")
		if !ok || symbol == "" || len(symbol) > 16 || seen[symbol] {
			continue
		}
		valid := true
		for _, c := range symbol {
			if (c < 'A' || c > 'Z') && c != '.' && c != '-' {
				valid = false
				break
			}
		}
		if valid {
			seen[symbol] = true
			out = append(out, symbol)
		}
	}
	slices.Sort(out)
	return out
}
