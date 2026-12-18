// Package operational retains structured faults without granting action authority.
package operational

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/actions"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/library"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
)

// NewState initializes bounded capability worker records.
func NewState() *domain.OperationalState {
	return &domain.OperationalState{Workers: map[string]domain.WorkerHealth{}}
}

// Normalize upgrades existing exception metadata without rewriting audit events.
func Normalize(s *domain.State) {
	if s.Operations == nil {
		s.Operations = NewState()
	}
	if s.Operations.Workers == nil {
		s.Operations.Workers = map[string]domain.WorkerHealth{}
	}
	if s.Routing == nil {
		s.Routing = routing.NewState()
	}
	if s.Routing.Timers == nil {
		s.Routing.Timers = routing.NewTimers()
	}
	for id, e := range s.Routing.Timers.Exceptions {
		if e.Capability == "" {
			e.Capability = "protective_monitoring"
		}
		if e.Severity == "" {
			e.Severity = "critical"
		}
		if len(e.EvidenceRefs) == 0 {
			e.EvidenceRefs = []string{"case:" + e.CaseID, "timer:" + e.DefinitionID}
		}
		if e.LastObservedAt.IsZero() {
			e.LastObservedAt = e.At
		}
		if e.Status == "resolved" && e.TerminalOutcome == "" {
			e.TerminalOutcome = "protective_exit_applied"
		}
		s.Routing.Timers.Exceptions[id] = e
	}
}

func faultID(capability, code, subject string) string {
	hash := sha256.Sum256([]byte(capability + "/" + code + "/" + subject))
	return fmt.Sprintf("exception-%x", hash[:16])
}

// MaxWorkerFailureRefs bounds the identities one worker report carries, and
// MaxExceptionRefs the identities an open exception accumulates across cycles.
const (
	MaxWorkerFailureRefs = 16
	MaxExceptionRefs     = 64
)

// Sync retains detected action, timer, and protection failures and their recovery.
// Its stable fault identities coalesce repeated observations rather than hiding them.
func Sync(s *domain.State, now time.Time) []domain.Event {
	Normalize(s)
	before := map[string]domain.OperationalException{}
	for id, e := range s.Routing.Timers.Exceptions {
		before[id] = e
	}
	active := map[string]bool{}
	upsert := func(capability, code, subject, severity, actionID, definitionID string, at time.Time, refs []string) {
		id := faultID(capability, code, subject)
		e, exists := s.Routing.Timers.Exceptions[id]
		if !exists {
			e = domain.OperationalException{ID: id, CaseID: s.Case.ID, At: at, Code: code, Capability: capability, Severity: severity, ActionID: actionID, DefinitionID: definitionID, EvidenceRefs: refs}
		}
		for _, ref := range refs {
			if len(e.EvidenceRefs) < MaxExceptionRefs && !slices.Contains(e.EvidenceRefs, ref) {
				e.EvidenceRefs = append(e.EvidenceRefs, ref)
			}
		}
		e.Status, e.LastObservedAt, e.TerminalOutcome = "open", now.UTC(), ""
		e.ResolvedAt = time.Time{}
		s.Routing.Timers.Exceptions[id] = e
		active[id] = true
	}
	if s.Actions != nil {
		for id, a := range s.Actions.Items {
			code := ""
			switch a.Status {
			case "expired", "rejected":
				code = "action_" + a.Status
			case "accepted", "partial":
				code = "action_" + a.Status
			case "unknown":
				if !now.Before(a.LeaseUntil) {
					code = "action_outcome_unknown"
				}
			}
			if code != "" {
				if a.Intent.Decision.Action == "exit" && s.Case.Exit != nil && (a.Status == "expired" || a.Status == "rejected") {
					continue
				}
				cap, severity := "action_delivery", "warning"
				if a.Intent.Decision.Action == "exit" {
					cap, severity = "protective_monitoring", "critical"
				}
				// A bounded reconciliation can acknowledge a terminal result. It cannot
				// claim an unfulfilled protective exit is now safe.
				idFault := faultID(cap, code, id)
				old := s.Routing.Timers.Exceptions[idFault]
				if (a.Status == "expired" || a.Status == "rejected") && old.TerminalOutcome == "terminal_action_acknowledged" {
					continue
				}
				upsert(cap, code, id, severity, id, a.Intent.TimerID, a.UpdatedAt, []string{"action:" + id, "decision:" + a.Intent.Decision.ID, "quote:" + a.Intent.Quote.ID})
			}
		}
	}
	if s.Case.Status == "open" && s.Case.Entry != nil && s.Case.Exit == nil {
		if _, err := library.ResolveStrategy(s.Strategy); err != nil {
			upsert("protective_monitoring", "invalid_strategy_authority", s.Case.ID, "critical", "", "", now, []string{"case:" + s.Case.ID, "strategy:" + s.Strategy.ID})
		}
		protected, stop, target := false, false, false
		for _, d := range s.Routing.Definitions {
			if d.Behavior != "act" || d.SubjectCaseID != s.Case.ID || d.SourceDecisionID != s.Case.Entry.DecisionID || routing.ValidateDefinition(d) != nil {
				continue
			}
			if d.Condition.Kind == "threshold" && d.Condition.Comparison == "at_or_below" && d.Condition.PriceCents == s.Strategy.Safety.StopCents {
				stop = true
			}
			if d.Condition.Kind == "threshold" && d.Condition.Comparison == "at_or_above" && d.Condition.PriceCents == s.Strategy.Safety.TargetCents {
				target = true
			}
			if d.Condition.Kind != "deadline" || !d.Condition.DueAt.Equal(s.Case.ExitBy) {
				continue
			}
			job, ok := s.Routing.Timers.Jobs[d.ID]
			if !ok {
				continue
			}
			protected = true
			if job.Status != "completed" && now.Sub(job.DueAt) > 15*time.Second {
				upsert("protective_monitoring", "timer_overdue", d.ID, "critical", "", d.ID, job.DueAt, []string{"timer:" + d.ID, "case:" + s.Case.ID})
			}
			if job.Status == "completed" && job.Receipt != nil && job.Receipt.Status == "queued" {
				fulfilled := false
				if s.Actions != nil {
					for _, a := range s.Actions.Items {
						decision := a.Intent.Decision
						if a.Intent.Version == "paper-action-v1" && a.Intent.TimerID == d.ID && a.Intent.Mode == "deadline" && !actions.Terminal(a.Status) && decision.Status == "finalized" && decision.Action == "exit" && decision.ReasonCode == "holding_deadline" && decision.CaseID == s.Case.ID && decision.StrategyVersionID == s.Strategy.ID && decision.Safety == s.Strategy.Safety && decision.Quantity == s.Strategy.Quantity && (a.Status != "pending" || now.Before(decision.ValidUntil)) {
							fulfilled = true
						}
					}
				}
				if !fulfilled {
					upsert("protective_monitoring", "protective_action_unfulfilled", d.ID, "critical", "", d.ID, job.CompletedAt, []string{"timer:" + d.ID, "case:" + s.Case.ID})
				}
			}
		}
		if !protected || !stop || !target {
			upsert("protective_monitoring", "missing_protection", s.Case.ID, "critical", "", "", now, []string{"case:" + s.Case.ID, "decision:" + s.Case.Entry.DecisionID})
		}
	}
	// A paper book's own safety worker fails every cycle while its market is
	// closed, so its records show in that book's health, not as service faults.
	for cap, w := range s.Operations.Workers {
		if w.ErrorCode != "" {
			refs := []string{"worker:" + w.WorkerID}
			if w.EvidenceRef != "" && !slices.Contains(w.EvidenceRefs, w.EvidenceRef) {
				refs = append(refs, w.EvidenceRef)
			}
			refs = append(refs, w.EvidenceRefs...)
			upsert(cap, "worker_"+w.ErrorCode, cap, "error", "", "", w.At, refs)
		}
	}
	for id, e := range s.Routing.Timers.Exceptions {
		if e.Status != "open" || active[id] || e.Code == "deadline_price_unavailable" {
			continue
		}
		if _, exists := before[id]; !exists {
			continue
		}
		e.Status, e.ResolvedAt, e.TerminalOutcome = "resolved", now.UTC(), "condition_recovered"
		s.Routing.Timers.Exceptions[id] = e
	}
	events := []domain.Event{}
	for id, e := range s.Routing.Timers.Exceptions {
		old, exists := before[id]
		if exists && old.Status == e.Status {
			continue
		}
		raw, _ := json.Marshal(struct {
			ID, Status string
			At         time.Time
		}{id, e.Status, now.UTC()})
		hash := sha256.Sum256(raw)
		copy := e
		events = append(events, domain.Event{ID: fmt.Sprintf("ops-%x", hash[:16]), Kind: "operations.exception." + e.Status, ExceptionID: id, At: now.UTC(), Exception: &copy})
	}
	slices.SortFunc(events, func(a, b domain.Event) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return events
}

// BookWorkerCapabilities are the capabilities a paper book's own safety worker reports.
var BookWorkerCapabilities = []string{"protective_monitoring", "action_delivery"}

// BookWorkerKey names a paper book's own record for one capability.
func BookWorkerKey(book, capability string) string { return book + "/" + capability }

// Report persists worker progress and previously unrecordable outage evidence.
// The service's workers and each paper book's safety worker keep separate
// records, so one process's report never stands for, or refuses, another's.
func Report(s *domain.State, r domain.WorkerReport) ([]domain.Event, error) {
	Normalize(s)
	if !slices.Contains([]string{"action_delivery", "protective_monitoring", "paper_outcome_collection", "paper_evaluation_assessment", "social_research_dispatch", "paper_execution", "paper_decision", "paper_retention"}, r.Capability) || r.WorkerID == "" || len(r.WorkerID) > 80 || r.At.IsZero() || r.IntervalMillis < 100 || r.IntervalMillis > 60000 || len(r.EvidenceRefs) > MaxWorkerFailureRefs {
		return nil, errors.New("invalid worker report")
	}
	records, key := s.Operations.Workers, r.Capability
	if r.Book != "" {
		if len(r.Book) > 80 || strings.Contains(r.Book, "/") || !slices.Contains(BookWorkerCapabilities, r.Capability) {
			return nil, errors.New("invalid worker report")
		}
		if s.Operations.BookWorkers == nil {
			s.Operations.BookWorkers = map[string]domain.WorkerHealth{}
		}
		records, key = s.Operations.BookWorkers, BookWorkerKey(r.Book, r.Capability)
	}
	// One record has one writer, so an older report means its own clock went back.
	if r.At.Before(records[key].At) {
		return nil, routing.ErrClockBackwards
	}
	events := []domain.Event{}
	if !r.PriorFailureAt.IsZero() && r.PriorErrorCode != "" {
		if r.PriorFailureAt.After(r.At) {
			return nil, errors.New("worker failure is after report")
		}
		previous := records[key]
		if r.PriorFailureAt.Before(r.At) && r.PriorFailureAt.After(previous.At) {
			prior := previous
			prior.Capability, prior.WorkerID, prior.Book = r.Capability, r.WorkerID, r.Book
			prior.At, prior.IntervalMillis, prior.ErrorCode, prior.Stopped = r.PriorFailureAt, r.IntervalMillis, r.PriorErrorCode, false
			prior.EvidenceRef, prior.EvidenceRefs, prior.FailureCount = "", nil, 0
			prior.FailedCycles++
			prior.LastFailureAt, prior.FailureSince, prior.LastFailureCode = prior.At, prior.At, prior.ErrorCode
			if previous.ErrorCode != "" && !previous.FailureSince.IsZero() {
				prior.FailureSince = previous.FailureSince
			}
			prior.LastFailureRefs, prior.LastFailureCount = nil, 0
			updateBookSession(&prior, previous)
			records[key] = prior
			events = append(events, Sync(s, r.At)...)
		}
	}
	previous := records[key]
	w := r.WorkerHealth
	w.LastSuccessAt = previous.LastSuccessAt
	w.SuccessfulCycles = previous.SuccessfulCycles
	w.FailedCycles = previous.FailedCycles
	w.LastFailureAt = previous.LastFailureAt
	w.FailureSince = previous.FailureSince
	w.LastFailureCode = previous.LastFailureCode
	w.LastFailureRefs = slices.Clone(previous.LastFailureRefs)
	w.LastFailureCount = previous.LastFailureCount
	if w.Stopped && w.ErrorCode == "" {
		w.ErrorCode = previous.ErrorCode
	}
	if w.ErrorCode == "" && !w.Stopped {
		w.LastSuccessAt = w.At
		if w.At.After(previous.At) {
			w.SuccessfulCycles++
		}
		w.FailureSince = time.Time{}
	} else if !w.Stopped {
		if w.At.After(previous.At) {
			w.FailedCycles++
		}
		w.LastFailureAt = w.At
		if w.FailureSince.IsZero() || previous.ErrorCode == "" {
			w.FailureSince = w.At
		}
		w.LastFailureCode = w.ErrorCode
		w.LastFailureRefs = slices.Clone(w.EvidenceRefs)
		w.LastFailureCount = w.FailureCount
	}
	updateBookSession(&w, previous)
	records[key] = w
	if r.At.After(s.Operations.LastClock) {
		s.Operations.LastClock = r.At.UTC()
	}
	events = append(events, Sync(s, r.At)...)
	return events, nil
}
