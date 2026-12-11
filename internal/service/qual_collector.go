package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Qualification-cycle collector (#168): assembles one cycle's reviewed
// incubation input from retained bars, live quotes and a benchmark index
// computed from retained bars, then submits it through the normal runner.
// Assembly is pure; all I/O (bars, quotes, calendar, submission) lives in
// the CLI wiring so this stays unit-testable.

// QualCycleRecord is one collector attempt. Missed cycles are recorded with
// their reason and are never back-filled.
type QualCycleRecord struct {
	At            time.Time `json:"at"`
	Status        string    `json:"status"` // collected | missed | failed
	Reason        string    `json:"reason,omitempty"`
	DeclarationID string    `json:"declaration_id"`
	PlanID        string    `json:"plan_id"`
	CycleID       string    `json:"cycle_id,omitempty"`
	Orders        int       `json:"orders,omitempty"`
}

// AppendQualCycleRecord appends one attempt to <dir>/qual-cycles.jsonl
// (0700 dir, 0600 file), creating the journal directory if needed.
func AppendQualCycleRecord(dir string, rec QualCycleRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "qual-cycles.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(rec)
}

// QualSessionOpen reports whether at falls inside a calendar session.
func QualSessionOpen(cal *IncubationCalendar, at time.Time) bool {
	if cal == nil {
		return false
	}
	for _, s := range cal.Sessions {
		if !at.Before(s.OpenAt) && at.Before(s.CloseAt) {
			return true
		}
	}
	return false
}

// QualCycleData carries the assembled external evidence for one cycle.
type QualCycleData struct {
	Bars            map[string][]storage.DailyBar
	Actions         map[string][]marketdata.CorporateAction
	Quotes          map[string]account.IncubationQuote
	Calendar        *IncubationCalendar
	BenchmarkSymbol string
	BenchmarkIndex  string
	Limits          map[string]string
	Fees            map[string]string
}

// AssembleQualificationCycle builds the reviewed incubation input for one
// qualification cycle. The strategy template (compile config, sleeve, gate,
// risk) is operator-reviewed static config; everything time-varying comes
// from retained bars and the live observations supplied in data.
func AssembleQualificationCycle(planID, benchStrategyID string, tmpl IncubationStrategyInput, data QualCycleData, decidedAt, executeAt time.Time) (IncubationInput, error) {
	if tmpl.SleeveID == "" || tmpl.GateID == "" || len(tmpl.Assets) == 0 {
		return IncubationInput{}, fmt.Errorf("strategy template requires sleeve, gate and assets")
	}
	if len(data.Quotes) == 0 || data.Calendar == nil {
		return IncubationInput{}, fmt.Errorf("collector requires quotes and calendar")
	}
	if !QualSessionOpen(data.Calendar, decidedAt) {
		return IncubationInput{}, fmt.Errorf("decision time outside session (missed cycle, never back-filled)")
	}
	for symbol, q := range data.Quotes {
		if err := account.ValidateIncubationQuote(q, decidedAt, executeAt); err != nil {
			return IncubationInput{}, fmt.Errorf("quote %s: %w", symbol, err)
		}
	}
	bq, ok := data.Quotes[data.BenchmarkSymbol]
	if !ok {
		return IncubationInput{}, fmt.Errorf("benchmark quote %q missing", data.BenchmarkSymbol)
	}
	raw, err := json.Marshal(struct {
		StrategyID, Index, EvidenceClass string
		ObservedAt, ReceivedAt           time.Time
	}{benchStrategyID, data.BenchmarkIndex, bq.EvidenceClass, bq.OccurredAt, bq.ReceivedAt})
	if err != nil {
		return IncubationInput{}, err
	}
	obs := forward.BenchmarkObservation{
		StrategyID:    benchStrategyID,
		Index:         data.BenchmarkIndex,
		EvidenceClass: bq.EvidenceClass,
		ObservedAt:    bq.OccurredAt,
		ReceivedAt:    bq.ReceivedAt,
		Raw:           raw,
		SourceSHA256:  forward.SourceDigest(raw),
	}
	if err := obs.Validate(executeAt); err != nil {
		return IncubationInput{}, fmt.Errorf("benchmark observation: %w", err)
	}
	entry := tmpl
	entry.Bars = data.Bars
	entry.Actions = data.Actions
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", planID, tmpl.SleeveID, decidedAt.Unix())))
	cycleID := fmt.Sprintf("qual-%s-%s", hex.EncodeToString(sum[:])[:12], decidedAt.UTC().Format("20060102T150405Z"))
	return IncubationInput{
		Qualification: &forward.Collection{PlanID: planID, Benchmark: obs},
		Calendar:      data.Calendar,
		ID:            cycleID,
		DecidedAt:     decidedAt,
		ExecuteAt:     executeAt,
		At:            decidedAt,
		Quotes:        data.Quotes,
		Limits:        data.Limits,
		Fees:          data.Fees,
		Strategies:    []IncubationStrategyInput{entry},
	}, nil
}
