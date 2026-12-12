// Package forward declares prospective evidence windows for canonical strategies.
// These records grant neither qualification credit nor execution authority.
package forward

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategyidentity"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

const Schema = "mantik-forward-declaration-v1"

// SchemaV2 marks a declaration with a positive ExitLeadSeconds. Declarations
// without an exit lead keep the v1 schema and their original bytes and hashes.
const SchemaV2 = "mantik-forward-declaration-v2"

// SchemaV3 marks a declaration that declares ExpectedMaxCycleGapSeconds.
// Declarations without it keep their v1/v2 schema, bytes and hashes.
const SchemaV3 = "mantik-forward-declaration-v3"

// SchemaV4 marks a rehearsal declaration (#169): labelled non-qualifying
// windows that may use operational probes. They earn no qualification
// credit and can never promote.
const SchemaV4 = "mantik-forward-declaration-v4"

// SchemaV5 marks a declaration that holds to its window's end: positions are
// held as the rule says, with no limit per position, and all are sold before
// the window ends. Declarations without it keep their schema and bytes.
const SchemaV5 = "mantik-forward-declaration-v5"
const MaxSeconds int64 = 90 * 24 * 60 * 60

var (
	decimal     = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,18})?$`)
	ErrInvalid  = errors.New("invalid forward declaration")
	ErrConflict = errors.New("forward declaration conflicts with retained source")
	ErrNotFound = errors.New("forward declaration not found")
)

// Benchmark pins a separately versioned strategy, including its own parameters.
// A cash benchmark can be represented by a strategy returning empty targets.
type Benchmark struct {
	StrategyID string                `json:"strategy_id"`
	Spec       strategyidentity.Spec `json:"spec"`
}

// Declaration freezes evidence requirements, not caller-supplied results.
// EligibilityTTLSeconds starts at WindowStart; decision eligibility ends at the
// earlier of that expiry and WindowEnd. Holds may continue into the outcome tail.
// A window long enough for the v2 policy may keep entries open past 90 days.
type Declaration struct {
	ID                      string                `json:"id"`
	Family                  string                `json:"family"`
	GateID                  string                `json:"gate_id"`
	BookID                  string                `json:"book_id"`
	SleeveID                string                `json:"sleeve_id"`
	StrategyID              string                `json:"strategy_id"`
	Spec                    strategyidentity.Spec `json:"spec"`
	Benchmark               Benchmark             `json:"benchmark"`
	WindowStart             time.Time             `json:"window_start"`
	WindowEnd               time.Time             `json:"window_end"`
	OutcomeDeadline         time.Time             `json:"outcome_deadline"`
	MaxHoldingSeconds       int64                 `json:"max_holding_seconds"`
	EligibilityTTLSeconds   int64                 `json:"eligibility_ttl_seconds"`
	MinSessions             int                   `json:"min_sessions"`
	MinIndependentDecisions int                   `json:"min_independent_decisions"`
	MinimumNetExcess        string                `json:"minimum_net_excess"`
	MaximumDrawdown         string                `json:"maximum_drawdown"`
	MaxSearchTrials         int64                 `json:"max_search_trials"`
	// ExitLeadSeconds makes the runner request its code-driven flat this long
	// before the holding limit, so the exit can fill inside the declared bound.
	// Zero keeps the v1 behaviour: the exit is requested at the limit itself.
	ExitLeadSeconds int64 `json:"exit_lead_seconds,omitempty"`
	// ExpectedMaxCycleGapSeconds is the longest expected gap between runner
	// cycles. When positive, ExitLeadSeconds must exceed it, so at least one
	// cycle is expected to land inside the lead window before the hard limit
	// (#165). Zero declares no gap expectation (legacy behaviour).
	ExpectedMaxCycleGapSeconds int64 `json:"expected_max_cycle_gap_seconds,omitempty"`
	// Rehearsal marks a labelled, non-qualifying forward window (#169). It
	// may use operational probe strategies; its assessments never pass and
	// never promote. False keeps all prior schemas and bytes.
	Rehearsal bool `json:"rehearsal,omitempty"`
	// HoldToWindowEnd replaces the limit per position with the window's end:
	// a position may be held as long as the rule says until WindowEnd, the
	// exit is due ExitLeadSeconds before it, and entries close then too.
	// MaxHoldingSeconds must be zero. False keeps all prior schemas and bytes.
	HoldToWindowEnd bool `json:"hold_to_window_end,omitempty"`
}

// RecordSchema names the schema a record of this declaration carries.
func (d Declaration) RecordSchema() string {
	if d.Rehearsal {
		return SchemaV4
	}
	if d.HoldToWindowEnd {
		return SchemaV5
	}
	if d.ExpectedMaxCycleGapSeconds > 0 {
		return SchemaV3
	}
	if d.ExitLeadSeconds > 0 {
		return SchemaV2
	}
	return Schema
}

func validTime(at time.Time) bool { return !at.IsZero() && at.Year() >= 1900 && at.Year() <= 9998 }

// Validate checks the new contract without changing legacy threshold semantics.
func (d Declaration) Validate() error {
	sid, se := d.Spec.ID()
	bid, be := d.Benchmark.Spec.ID()
	excess, ex := new(big.Rat).SetString(d.MinimumNetExcess)
	drawdown, dd := new(big.Rat).SetString(d.MaximumDrawdown)
	holding := d.MaxHoldingSeconds >= 1 && d.MaxHoldingSeconds <= MaxSeconds && d.ExitLeadSeconds < d.MaxHoldingSeconds
	if d.HoldToWindowEnd {
		// The exit is due before the window ends and after it opens.
		holding = d.MaxHoldingSeconds == 0 && !d.Rehearsal && d.ExitLeadSeconds > 0 && d.WindowEnd.Add(-time.Duration(d.ExitLeadSeconds)*time.Second).After(d.WindowStart)
	}
	if !strategytrial.ValidID(d.ID) || !strategytrial.ValidID(d.GateID) || !strategytrial.ValidID(d.BookID) || !strategytrial.ValidID(d.SleeveID) || len(d.SleeveID) > 64 || !strategytrial.ValidFamily(d.Family) || se != nil || be != nil || sid != d.StrategyID || bid != d.Benchmark.StrategyID || !validTime(d.WindowStart) || !validTime(d.WindowEnd) || !validTime(d.OutcomeDeadline) || !d.WindowEnd.After(d.WindowStart) || d.WindowEnd.Sub(d.WindowStart) > time.Duration(MaxSeconds)*time.Second && d.MinSessions < AssessmentPolicyV2Sessions || !holding || d.EligibilityTTLSeconds < 1 || d.EligibilityTTLSeconds > MaxSeconds && (d.MinSessions < AssessmentPolicyV2Sessions || d.EligibilityTTLSeconds > int64(d.WindowEnd.Sub(d.WindowStart)/time.Second)) || !d.OutcomeDeadline.After(d.WindowEnd) || d.OutcomeDeadline.Before(d.WindowEnd.Add(time.Duration(d.MaxHoldingSeconds)*time.Second)) || d.OutcomeDeadline.Sub(d.WindowEnd) > time.Duration(MaxSeconds)*time.Second || d.MinSessions < 2 || d.MinSessions > 1000000 || d.MinIndependentDecisions < 2 || d.MinIndependentDecisions > 1000000 || d.MaxSearchTrials < 1 || d.MaxSearchTrials > 1000000 || len(d.MinimumNetExcess) > 32 || len(d.MaximumDrawdown) > 32 || !decimal.MatchString(d.MinimumNetExcess) || !decimal.MatchString(d.MaximumDrawdown) || !ex || !dd || excess.Cmp(big.NewRat(-1, 1)) < 0 || excess.Cmp(big.NewRat(1, 1)) > 0 || drawdown.Sign() < 0 || drawdown.Cmp(big.NewRat(1, 1)) > 0 || d.ExitLeadSeconds < 0 || d.ExpectedMaxCycleGapSeconds < 0 || d.ExpectedMaxCycleGapSeconds > 0 && d.ExitLeadSeconds <= d.ExpectedMaxCycleGapSeconds {
		return ErrInvalid
	}
	return nil
}

// Record retains the exact family starts and gate/book source binding. Outcomes
// are deliberately absent: failed and unfinished attempts count equally.
type Record struct {
	Schema              string                `json:"schema"`
	Declaration         Declaration           `json:"declaration"`
	DeclaredAt          time.Time             `json:"declared_at"`
	SearchStarts        []strategytrial.Start `json:"search_starts"`
	SearchTotal         int64                 `json:"search_total"`
	SourceSHA256        string                `json:"source_sha256"`
	QualificationCredit bool                  `json:"qualification_credit"`
	SHA256              string                `json:"sha256"`
}

// Eligibility describes current clocks and registry coverage. It is not a
// qualification assessment, admission, promotion, or a return calculation.
type Eligibility struct {
	DeclarationID string    `json:"declaration_id"`
	At            time.Time `json:"at"`
	SearchTotal   int64     `json:"search_total"`
	EntryEligible bool      `json:"entry_eligible"`
	OutcomeOpen   bool      `json:"outcome_open"`
	HoldExpired   bool      `json:"hold_expired"`
	// ExitDue is true from the holding limit minus the declared exit lead. The
	// runner flattens then; HoldExpired stays the hard limit for safety workers.
	// Both use HoldLimit, the window's end for a declaration that holds to it.
	ExitDue             bool `json:"exit_due,omitempty"`
	QualificationCredit bool `json:"qualification_credit"`
}

// HoldLimit is when a position opened at opened must have been sold:
// MaxHoldingSeconds after it opened, or the window's end for a declaration
// that holds to it.
func (d Declaration) HoldLimit(opened time.Time) time.Time {
	if d.HoldToWindowEnd {
		return d.WindowEnd
	}
	return opened.Add(time.Duration(d.MaxHoldingSeconds) * time.Second)
}

// EntryEnd is when entry closes: the earlier of the eligibility expiry and
// the window's end, and for a declaration that holds to its window's end, no
// later than its exit.
func (d Declaration) EntryEnd() time.Time {
	end := d.WindowStart.Add(time.Duration(d.EligibilityTTLSeconds) * time.Second)
	if d.WindowEnd.Before(end) {
		end = d.WindowEnd
	}
	if exit := d.WindowEnd.Add(-time.Duration(d.ExitLeadSeconds) * time.Second); d.HoldToWindowEnd && exit.Before(end) {
		end = exit
	}
	return end
}

// Clocks uses half-open entry/holding/outcome intervals. Equality at an expiry
// fails closed; equality at WindowStart permits a new decision.
func (r Record) Clocks(at time.Time, n int64, opened time.Time) Eligibility {
	d := r.Declaration
	end := d.EntryEnd()
	limit := d.HoldLimit(opened)
	out := Eligibility{DeclarationID: d.ID, At: at.UTC(), SearchTotal: n}
	out.HoldExpired = !opened.IsZero() && !at.Before(limit)
	out.ExitDue = !opened.IsZero() && !at.Before(limit.Add(-time.Duration(d.ExitLeadSeconds)*time.Second))
	out.OutcomeOpen = !at.Before(d.WindowStart) && at.Before(d.OutcomeDeadline) && n >= r.SearchTotal && n <= d.MaxSearchTrials
	out.EntryEligible = out.OutcomeOpen && at.Before(end) && !out.ExitDue
	return out
}

// Store supplies retry-safe declarations and current, storage-derived eligibility.
type Store interface {
	DeclareForward(context.Context, Declaration, func() time.Time) (Record, error)
	ForwardDeclaration(context.Context, string) (Record, error)
	ForwardEligibility(context.Context, string, time.Time) (Eligibility, error)
}
