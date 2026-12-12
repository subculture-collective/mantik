// Package theoryrecord joins each theory's whole record (research loop step
// 6): the investigation that proposed it, its history checks, and its forward
// trial and outcome. It also decides when a new theory repeats one already
// tried. It reads records and never changes them; it cannot place an order,
// size a position or admit a trial.
package theoryrecord

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
)

// Stages say where a theory stands.
const (
	// NotKept: dropped when it was proposed, for a reason other than a
	// repeat.
	NotKept = "not_kept"
	// Repeat: dropped because an earlier theory has the same rule on the
	// same stocks, when it was proposed or by the history check.
	Repeat = "repeat"
	// Waiting: kept, and not checked yet.
	Waiting = "waiting"
	// Checking: its latest history check failed and attempts remain.
	Checking = "checking"
	// Unchecked: it got no verdict, because every history-check attempt
	// failed or the check dropped it for its data, not its rule.
	Unchecked = "unchecked"
	// Dropped: the history check dropped it.
	Dropped = "dropped"
	// Lead: the history check kept it as a lead; no trial yet.
	Lead = "lead"
	// InTrial: admitted to a forward trial whose outcome is open.
	InTrial = "trial"
	// Passed, Failed and Aborted are the forward trial's outcome. Aborted
	// is aborted_operational: an outage ended the trial, not a verdict.
	Passed  = "passed"
	Failed  = "failed"
	Aborted = "aborted"
)

// Check is one history-check attempt, without its inputs and runs.
type Check struct {
	Attempt int         `json:"attempt"`
	Status  string      `json:"status"`
	Reason  string      `json:"reason"`
	Score   *float64    `json:"score,omitempty"`
	Repeats *theory.Ref `json:"repeats,omitempty"`
	// DataDrop marks a drop for the theory's data, not its rule.
	DataDrop  bool      `json:"data_drop,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// Trial is the forward trial a lead was admitted to.
type Trial struct {
	ID              string    `json:"id"`
	BookID          string    `json:"book_id"`
	Attempt         int       `json:"attempt"`
	WindowStart     time.Time `json:"window_start"`
	WindowEnd       time.Time `json:"window_end"`
	OutcomeDeadline time.Time `json:"outcome_deadline"`
	AdmittedAt      time.Time `json:"admitted_at"`
}

// Outcome is a forward trial's concluded assessment: passed, failed or
// aborted_operational, and why. A pass is forward evidence on paper, not
// proof that the rule makes money.
type Outcome struct {
	Status string    `json:"status"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Record is one theory from proposal to outcome.
type Record struct {
	SetID  string `json:"set_id"`
	Number int    `json:"number"`
	// Symbol, Question, NoteAt and Summary are the investigation's: the
	// stock investigated, the question asked, when, and the write-up's
	// summary. The note file is named after SetID.
	Symbol   string          `json:"symbol"`
	Question string          `json:"question,omitempty"`
	NoteAt   time.Time       `json:"note_at"`
	Summary  string          `json:"summary,omitempty"`
	Proposer theory.Proposer `json:"proposer"`
	Theory   theory.Theory   `json:"theory"`
	// Rule names a kept theory's rule on its stocks; see theorycheck.Rule.
	Rule  string `json:"rule,omitempty"`
	Stage string `json:"stage"`
	// Failed is true when the history check dropped the theory or its
	// forward trial failed. Neither a check that could not run nor a trial
	// ended by an outage is a failure.
	Failed bool `json:"failed"`
	// Reason says why the theory stands where it does.
	Reason string `json:"reason"`
	// Repeats names the earlier theory a repeat repeats.
	Repeats *theory.Ref `json:"repeats,omitempty"`
	Checks  []Check     `json:"checks"`
	Trial   *Trial      `json:"trial,omitempty"`
	Outcome *Outcome    `json:"outcome,omitempty"`
}

// Ref names the record's theory.
func (r Record) Ref() theory.Ref { return theory.Ref{SetID: r.SetID, Number: r.Number} }

// Blocks reports whether a later theory with the same rule on the same
// stocks is a repeat of this one. Every kept theory blocks while it waits,
// is checked, leads or trades, and after any verdict. A theory whose every
// history check failed, or that the check dropped for its data, got no
// verdict, so a later copy may try again; a theory dropped when proposed,
// or as a repeat, was never tried.
//
// A trial ended by an outage (aborted_operational) is not a failure, but it
// still blocks: a strategy gets one forward trial, and admission would
// refuse a second.
func (r Record) Blocks() bool {
	return r.Rule != "" && r.Stage != NotKept && r.Stage != Repeat && r.Stage != Unchecked
}

// earlier orders records as they were proposed: by note, set and number.
func earlier(a, b Record) int {
	return cmp.Or(a.NoteAt.Compare(b.NoteAt), cmp.Compare(a.SetID, b.SetID), cmp.Compare(a.Number, b.Number))
}

// Self is the record of theory t, number number of set set, as far as
// ordering and rules need: its note time comes from the set ID, the note's
// time to the second.
func Self(set string, number int, t theory.Theory) Record {
	at, _ := time.Parse("20060102T150405Z", set[:min(len(set), 16)])
	return Record{SetID: set, Number: number, NoteAt: at, Theory: t}
}

// Before reports whether a was proposed before b.
func Before(a, b Record) bool { return earlier(a, b) < 0 }

// Build joins sets, their checks, trials and outcomes into one record per
// theory, the latest note first and each set's theories in order. checks
// may hold every attempt; trials and outcomes may hold every trial.
func Build(sets []theory.Set, checks []theory.Check, trials []forwardtrial.Trial, outcomes []forwardtrial.Outcome) []Record {
	attempts := map[theory.Ref][]Check{}
	for _, c := range checks {
		k := theory.Ref{SetID: c.SetID, Number: c.Number}
		attempts[k] = append(attempts[k], Check{Attempt: c.Attempt, Status: c.Status, Reason: c.Reason, Score: c.Score, Repeats: c.Repeats, DataDrop: c.DataDrop, CheckedAt: c.CheckedAt})
	}
	admitted := map[theory.Ref]forwardtrial.Trial{}
	for _, t := range trials {
		admitted[theory.Ref{SetID: t.SetID, Number: t.Number}] = t
	}
	concluded := map[string]forwardtrial.Outcome{}
	for _, o := range outcomes {
		concluded[o.TrialID] = o
	}
	out := []Record{}
	for _, s := range sets {
		for _, t := range s.Theories {
			r := Record{SetID: s.ID, Number: t.Number, Symbol: s.Symbol, Question: s.Question, NoteAt: s.NoteAt, Summary: s.Summary, Proposer: s.Proposer, Theory: t, Checks: []Check{}}
			if have := attempts[r.Ref()]; have != nil {
				r.Checks = have
				slices.SortFunc(r.Checks, func(a, b Check) int { return cmp.Compare(a.Attempt, b.Attempt) })
			}
			if trial, ok := admitted[r.Ref()]; ok {
				r.Trial = &Trial{ID: trial.ID, BookID: trial.BookID, Attempt: trial.Attempt, WindowStart: trial.WindowStart, WindowEnd: trial.WindowEnd, OutcomeDeadline: trial.OutcomeDeadline, AdmittedAt: trial.AdmittedAt}
				if o, ok := concluded[trial.ID]; ok {
					r.Outcome = &Outcome{Status: o.Status, Reason: o.Reason, At: o.At}
				}
			}
			if t.Status == theory.Kept {
				r.Rule, _ = theorycheck.Rule(t)
			}
			stage(&r)
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b Record) int {
		return cmp.Or(b.NoteAt.Compare(a.NoteAt), cmp.Compare(b.SetID, a.SetID), cmp.Compare(a.Number, b.Number))
	})
	return out
}

// stage says where a record stands, from its latest record.
func stage(r *Record) {
	t := r.Theory
	last := Check{}
	if len(r.Checks) > 0 {
		last = r.Checks[len(r.Checks)-1]
	}
	switch {
	case t.Status == theory.Dropped && t.Repeats != nil:
		r.Stage, r.Reason, r.Repeats = Repeat, t.Dropped, t.Repeats
	case t.Status != theory.Kept:
		r.Stage, r.Reason = NotKept, t.Dropped
	case r.Outcome != nil:
		r.Reason = r.Outcome.Reason
		switch r.Outcome.Status {
		case "passed":
			r.Stage = Passed
		case "failed":
			r.Stage, r.Failed = Failed, true
		default:
			r.Stage = Aborted
		}
	case r.Trial != nil:
		r.Stage = InTrial
		r.Reason = fmt.Sprintf("in forward trial %s from %s to %s", r.Trial.ID, r.Trial.WindowStart.UTC().Format(time.DateOnly), r.Trial.WindowEnd.UTC().Format(time.DateOnly))
	case len(r.Checks) == 0:
		r.Stage, r.Reason = Waiting, "kept; waiting for its history check"
	case last.Status == theory.Lead:
		r.Stage, r.Reason = Lead, last.Reason
	case last.Status == theory.Dropped && last.Repeats != nil:
		r.Stage, r.Reason, r.Repeats = Repeat, last.Reason, last.Repeats
	case last.Status == theory.Dropped && last.DataDrop:
		r.Stage, r.Reason = Unchecked, last.Reason
	case last.Status == theory.Dropped:
		r.Stage, r.Reason, r.Failed = Dropped, last.Reason, true
	case len(r.Checks) >= theory.MaxCheckAttempts:
		r.Stage, r.Reason = Unchecked, last.Reason
	default:
		r.Stage, r.Reason = Checking, last.Reason
	}
}

// RepeatReason says why a theory with r's rule is a repeat of r. It fits a
// stored reason: plain text of at most 600 characters.
func RepeatReason(r Record) string {
	prefix := "it repeats theory " + r.Ref().String() + ", the same rule on the same stocks, "
	var why string
	switch r.Stage {
	case Dropped:
		why = "which the history check dropped: " + r.Reason
	case Failed:
		why = "whose forward trial failed: " + r.Reason
	case Waiting, Checking:
		why = "which is waiting for its history check"
	case Lead:
		why = "which is a lead"
	case InTrial:
		why = "which is in a forward trial"
	case Passed:
		why = "whose forward trial passed"
	case Aborted:
		why = "whose forward trial an outage ended; a rule gets one forward trial"
	default:
		why = "which was tried"
	}
	return clip(plain(prefix+why), 600)
}

// FirstBlocking returns the earliest record with rule that blocks a repeat
// and that ok accepts, if any.
func FirstBlocking(rule string, records []Record, ok func(Record) bool) (Record, bool) {
	if rule == "" {
		return Record{}, false
	}
	var found Record
	seen := false
	for _, r := range records {
		if r.Rule == rule && r.Blocks() && (ok == nil || ok(r)) && (!seen || Before(r, found)) {
			found, seen = r, true
		}
	}
	return found, seen
}

// MarkRepeats drops each kept theory of a new set that repeats a theory in
// prior, the stored records, with the reason and a reference to the earlier
// theory. The set is not stored yet, so no stored record changes.
func MarkRepeats(s theory.Set, prior []Record) theory.Set {
	s.Theories = slices.Clone(s.Theories)
	for i, t := range s.Theories {
		if t.Status != theory.Kept {
			continue
		}
		rule, err := theorycheck.Rule(t)
		if err != nil {
			continue
		}
		first, ok := FirstBlocking(rule, prior, func(r Record) bool { return r.SetID != s.ID })
		if !ok {
			continue
		}
		ref := first.Ref()
		t.Status, t.Dropped, t.Repeats = theory.Dropped, RepeatReason(first), &ref
		t.StrategyID, t.Name, t.Kind, t.Cadence, t.Warmup = "", "", "", "", 0
		s.Theories[i] = t
	}
	return s
}

// plain makes s plain text as theory.Text accepts it: control characters
// become spaces, format characters go, and the ends are trimmed.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.TrimSpace(s)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
