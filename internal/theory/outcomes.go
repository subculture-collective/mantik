package theory

import (
	"fmt"
	"regexp"
	"time"
)

// OutcomesSchema versions Outcomes.
const OutcomesSchema = "mantik-theory-outcomes-v1"

// MaxOutcomeRows bounds each list in Outcomes.
const MaxOutcomeRows = 32

var outcomeValue = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Outcomes counts how kept theories fared, by kind, signal and cadence
// (research loop step 6). It holds counts only, built in code from the
// immutable theory records, and no text a model wrote. The research desk may
// read it as context; it is not evidence, and a pass is forward evidence on
// paper, not proof that a rule makes money.
type Outcomes struct {
	Schema string    `json:"schema"`
	AsOf   time.Time `json:"as_of"`
	// Investigations is how many theory sets were read, the latest first.
	// Limited says older sets were left out.
	Investigations int  `json:"investigations"`
	Limited        bool `json:"limited"`
	// Proposed counts every theory; NotKept those dropped when proposed and
	// Repeats those dropped as repeats. The rest are Kept.
	Proposed int           `json:"proposed"`
	NotKept  int           `json:"not_kept"`
	Repeats  int           `json:"repeats"`
	Kept     OutcomeCounts `json:"kept"`
	// Kinds counts kept theories by kind: expression or a library recipe.
	Kinds []OutcomeRow `json:"kinds"`
	// Signals counts kept expression theories by what their score reads;
	// one theory may count under several signals.
	Signals []OutcomeRow `json:"signals"`
	// Cadences counts kept theories by how often they trade.
	Cadences []OutcomeRow `json:"cadences"`
}

// OutcomeCounts are kept theories by stage. Tried is their sum.
type OutcomeCounts struct {
	Tried int `json:"tried"`
	// Waiting counts theories waiting for or in their history check.
	Waiting int `json:"waiting"`
	// Unchecked counts theories with no verdict: their three check attempts
	// all failed, or the check dropped them for their data.
	Unchecked    int `json:"unchecked"`
	CheckDropped int `json:"check_dropped"`
	Leads        int `json:"leads"`
	InTrial      int `json:"in_trial"`
	TrialPassed  int `json:"trial_passed"`
	TrialFailed  int `json:"trial_failed"`
	TrialAborted int `json:"trial_aborted"`
}

// OutcomeRow is the counts of one kind, signal or cadence.
type OutcomeRow struct {
	Value string `json:"value"`
	OutcomeCounts
}

func (c OutcomeCounts) valid() bool {
	parts := []int{c.Waiting, c.Unchecked, c.CheckDropped, c.Leads, c.InTrial, c.TrialPassed, c.TrialFailed, c.TrialAborted}
	sum := 0
	for _, n := range parts {
		if n < 0 {
			return false
		}
		sum += n
	}
	return sum == c.Tried
}

// Validate checks that the counts add up and the lists are bounded.
func (o Outcomes) Validate() error {
	fail := func(what string) error { return fmt.Errorf("%w: theory outcomes: %s", ErrInvalid, what) }
	if o.Schema != OutcomesSchema || o.AsOf.IsZero() || o.Investigations < 0 || o.NotKept < 0 || o.Repeats < 0 || !o.Kept.valid() || o.Proposed != o.NotKept+o.Repeats+o.Kept.Tried {
		return fail("counts")
	}
	for name, rows := range map[string][]OutcomeRow{"kinds": o.Kinds, "signals": o.Signals, "cadences": o.Cadences} {
		if rows == nil || len(rows) > MaxOutcomeRows {
			return fail(name)
		}
		for i, r := range rows {
			if !outcomeValue.MatchString(r.Value) || i > 0 && rows[i-1].Value >= r.Value || !r.valid() || r.Tried < 1 || r.Tried > o.Kept.Tried {
				return fail(name)
			}
		}
	}
	return nil
}
