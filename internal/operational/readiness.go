package operational

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
)

// Scopes are independently inspectable; fixture readiness excludes real feeds.
var Scopes = []string{"process", "daily_bars", "storage", "feed_coverage", "action_delivery", "protective_monitoring", "paper_outcome_collection", "paper_evaluation_assessment", "social_research_dispatch", "social_bluesky_intake", "sec_copy_intake", "sec_market_intake", "copy_follow_exit", "market_scan", "theory_check", "kalshi_weather", "kalshi_claims", "kalshi_collection", "kalshi_cycle", "paper_execution", "paper_decision", "paper_retention", "fixture_operation"}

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
			books = append(books, domain.BookWorkerStatus{Book: w.Book, Capability: w.Capability, Readiness: WorkerReadiness(w, now), Worker: w})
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
