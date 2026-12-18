package domain

import "time"

// OperationalState retains worker observations independently of liveness.
type OperationalState struct {
	LastClock time.Time               `json:"last_clock"`
	Workers   map[string]WorkerHealth `json:"workers"`
	// BookWorkers holds each paper book's own safety workers, keyed by book and
	// capability, apart from the service's records so neither overwrites the other.
	BookWorkers map[string]WorkerHealth `json:"book_workers,omitempty"`
}

// WorkerHealth is the latest persisted cycle result for one capability. Book
// names the paper book whose own safety worker reported it, if any.
type WorkerHealth struct {
	Capability     string    `json:"capability"`
	WorkerID       string    `json:"worker_id"`
	Book           string    `json:"book,omitempty"`
	At             time.Time `json:"at"`
	LastSuccessAt  time.Time `json:"last_success_at"`
	IntervalMillis int64     `json:"interval_millis"`
	EvidenceRef    string    `json:"evidence_ref,omitempty"`
	// EvidenceRefs names what a failed cycle failed on, up to a bound.
	// FailureCount counts all of them, including any past the bound.
	EvidenceRefs     []string           `json:"evidence_refs,omitempty"`
	FailureCount     int                `json:"failure_count,omitempty"`
	ErrorCode        string             `json:"error_code,omitempty"`
	Stopped          bool               `json:"stopped"`
	SuccessfulCycles int64              `json:"successful_cycles,omitempty"`
	FailedCycles     int64              `json:"failed_cycles,omitempty"`
	LastFailureAt    time.Time          `json:"last_failure_at,omitzero"`
	FailureSince     time.Time          `json:"failure_since,omitzero"`
	LastFailureCode  string             `json:"last_failure_code,omitempty"`
	LastFailureRefs  []string           `json:"last_failure_refs,omitempty"`
	LastFailureCount int                `json:"last_failure_count,omitempty"`
	Session          *BookReviewSession `json:"session,omitempty"`
	CoveredSymbols   []string           `json:"covered_symbols,omitempty"`
	UncoveredSymbols []string           `json:"uncovered_symbols,omitempty"`
}

// WorkerReport includes a locally retained failure if storage was unavailable.
type WorkerReport struct {
	WorkerHealth
	PriorFailureAt time.Time `json:"prior_failure_at,omitzero"`
	PriorErrorCode string    `json:"prior_error_code,omitempty"`
}

// RecoveryAttempt retains one immutable operator request and its bounded result.
type RecoveryAttempt struct {
	RequestID string    `json:"request_id"`
	Operation string    `json:"operation"`
	At        time.Time `json:"at"`
	Outcome   string    `json:"outcome"`
	ActionID  string    `json:"action_id,omitempty"`
}

// RecoveryReceipt reports an attempt without treating it as execution success.
type RecoveryReceipt struct {
	ExceptionID string          `json:"exception_id"`
	Attempt     RecoveryAttempt `json:"attempt"`
	Duplicate   bool            `json:"duplicate"`
}

// CapabilityReadiness separates availability from evidence qualification.
type CapabilityReadiness struct {
	Ready        bool     `json:"ready"`
	Status       string   `json:"status"`
	Code         string   `json:"code"`
	EvidenceRefs []string `json:"evidence_refs"`
}

// ReadinessReport makes its requested scope explicit even when other scopes fail.
type ReadinessReport struct {
	Scope        string                         `json:"scope"`
	Ready        bool                           `json:"ready"`
	Status       string                         `json:"status"`
	At           time.Time                      `json:"at"`
	Mode         string                         `json:"mode"`
	Capabilities map[string]CapabilityReadiness `json:"capabilities"`
}

// OperationsSnapshot exposes persisted evidence together with current readiness.
type OperationsSnapshot struct {
	Readiness   ReadinessReport         `json:"readiness"`
	Workers     map[string]WorkerHealth `json:"workers"`
	BookWorkers []BookWorkerStatus      `json:"book_workers"`
	Exceptions  []OperationalException  `json:"exceptions"`
}

// BookWorkerStatus is one paper book's own safety worker record and what it
// currently shows. It does not change the service's readiness.
type BookWorkerStatus struct {
	Book              string              `json:"book"`
	Capability        string              `json:"capability"`
	Readiness         CapabilityReadiness `json:"readiness"`
	Worker            WorkerHealth        `json:"worker"`
	DegradedSince     time.Time           `json:"degraded_since,omitzero"`
	DegradedForMillis int64               `json:"degraded_for_millis,omitempty"`
	AffectedSymbols   []string            `json:"affected_symbols,omitempty"`
}
