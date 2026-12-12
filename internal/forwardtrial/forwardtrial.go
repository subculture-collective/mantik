// Package forwardtrial admits history-check leads to forward paper trials
// (research loop step 4). Admission is code: it ranks leads, enforces the
// trial and symbol limits, and generates each trial's gate, forward
// declaration and assessment plan before the trial can trade. Nothing here
// places an order or reads a model.
package forwardtrial

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

const (
	// TrialSchema, RunSchema and OutcomeSchema name the stored records.
	TrialSchema   = "mantik-forward-trial-v1"
	RunSchema     = "mantik-forward-trial-run-v1"
	OutcomeSchema = "mantik-forward-trial-outcome-v1"
	// MaxRunning is how many trials may run at once.
	MaxRunning = 8
	// MaxSymbols is the trial book's symbol limit: the safety worker watches
	// at most 64 symbols, and it must keep watching every symbol the book has
	// ever ordered.
	MaxSymbols = 64
	// MaxDecisions bounds one run's decision log.
	MaxDecisions = 2000
)

// Decision outcomes.
const (
	Admitted = "admitted"
	Skipped  = "skipped"
)

// Skip reasons. Each is a fixed sentence, so an unchanged skip is recorded
// once rather than every day.
const (
	ReasonUniverse = "it reads a stock universe; a trial trades only its own stocks"
	ReasonCompile  = "its spec no longer compiles to the strategy the history check recorded"
	ReasonOwned    = "another trial already trades this strategy"
	ReasonFull     = "8 trials are running"
	ReasonSymbols  = "its stocks would take the trial book past the safety worker's 64 symbols"
	ReasonAdmitted = "highest-ranked waiting lead"
)

var (
	ErrInvalid = errors.New("invalid forward trial record")
	// ErrBook refuses admission to a book that is not funded from its
	// account balance; trials never share the rehearsal's book.
	ErrBook = errors.New("forward trials need a capped book funded from its account balance")
)

// Lead is a history-check lead and the kept theory it checked.
type Lead struct {
	Check  theory.Check  `json:"check"`
	Theory theory.Theory `json:"theory"`
}

// Decision is one admission run's verdict on one lead.
type Decision struct {
	SetID      string   `json:"set_id"`
	Number     int      `json:"number"`
	Attempt    int      `json:"attempt"`
	StrategyID string   `json:"strategy_id"`
	Symbols    []string `json:"symbols"`
	Score      *float64 `json:"score,omitempty"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason"`
	TrialID    string   `json:"trial_id,omitempty"`
}

// Run is one day's admission run on one trial book. Decisions holds every
// admission and every skip that is new or changed since the lead's last
// recorded decision. Symbols is the book's covered symbol set after the run.
type Run struct {
	Schema string    `json:"schema"`
	ID     string    `json:"id"`
	BookID string    `json:"book_id"`
	At     time.Time `json:"at"`
	// WindowStart is the open of the next session, when admitted trials'
	// windows start. CalendarSHA256 names the calendar read that found it.
	WindowStart    time.Time  `json:"window_start"`
	CalendarSHA256 string     `json:"calendar_sha256"`
	Leads          int        `json:"leads"`
	Running        int        `json:"running"`
	Symbols        []string   `json:"symbols"`
	Decisions      []Decision `json:"decisions"`
}

// Trial is an admitted lead and the records generated for it. It never
// changes; the book's journal and the forward record say what it did.
type Trial struct {
	Schema     string          `json:"schema"`
	ID         string          `json:"id"`
	RunID      string          `json:"run_id"`
	BookID     string          `json:"book_id"`
	SetID      string          `json:"set_id"`
	Number     int             `json:"number"`
	Attempt    int             `json:"attempt"`
	Symbol     string          `json:"symbol"`
	StrategyID string          `json:"strategy_id"`
	Name       string          `json:"name"`
	Symbols    []string        `json:"symbols"`
	Definition json.RawMessage `json:"definition"`
	Score      *float64        `json:"score,omitempty"`
	// Family, SleeveID, GateID, DeclarationID and PlanID name the trial's
	// search family, sleeve and generated records.
	Family          string    `json:"family"`
	SleeveID        string    `json:"sleeve_id"`
	GateID          string    `json:"gate_id"`
	DeclarationID   string    `json:"declaration_id"`
	PlanID          string    `json:"plan_id"`
	WindowStart     time.Time `json:"window_start"`
	WindowEnd       time.Time `json:"window_end"`
	OutcomeDeadline time.Time `json:"outcome_deadline"`
	AdmittedAt      time.Time `json:"admitted_at"`
}

// Outcome is a trial's concluded forward-only assessment: passed, failed or
// aborted_operational. It names the theory (SetID and Number), the history
// check that made it a lead (Attempt) and the trial, and keeps the whole
// assessment with its reason. It is written once, with the book's
// qualification event, and never changes. A pass is forward evidence on
// paper, not proof that the rule makes money.
type Outcome struct {
	Schema     string             `json:"schema"`
	TrialID    string             `json:"trial_id"`
	BookID     string             `json:"book_id"`
	SetID      string             `json:"set_id"`
	Number     int                `json:"number"`
	Attempt    int                `json:"attempt"`
	StrategyID string             `json:"strategy_id"`
	PlanID     string             `json:"plan_id"`
	Status     string             `json:"status"`
	Reason     string             `json:"reason"`
	At         time.Time          `json:"at"`
	Assessment forward.Assessment `json:"assessment"`
}

// NewOutcome records a trial's concluded assessment.
func NewOutcome(t Trial, a forward.Assessment) (Outcome, error) {
	o := Outcome{Schema: OutcomeSchema, TrialID: t.ID, BookID: t.BookID, SetID: t.SetID, Number: t.Number, Attempt: t.Attempt, StrategyID: t.StrategyID, PlanID: t.PlanID, Status: a.Status, Reason: a.Reason, At: a.At, Assessment: a}
	return o, o.Validate()
}

// Validate checks that an outcome is a concluded forward-only assessment of
// its own trial.
func (o Outcome) Validate() error {
	a := o.Assessment
	if o.Schema != OutcomeSchema || !strategytrial.ValidID(o.TrialID) || a.TrialID != o.TrialID || a.PlanID != o.PlanID || a.StrategyID != o.StrategyID || a.Status != o.Status || a.Reason != o.Reason || !a.At.Equal(o.At) ||
		a.Policy != forward.AssessmentPolicyForwardOnly || o.Status != "passed" && o.Status != "failed" && o.Status != "aborted_operational" || a.QualificationCredit != (o.Status == "passed") ||
		o.SetID == "" || o.Number < 1 || o.Attempt < 1 || !validTime(o.At) {
		return ErrInvalid
	}
	return nil
}

// Running reports whether a trial still counts against the limits at at: its
// outcome is open, or its sleeve still holds shares or an open order.
func (t Trial) Running(at time.Time, active map[string]bool) bool {
	return at.Before(t.OutcomeDeadline) || active[t.SleeveID]
}

// Key names a lead by its theory set and number.
func Key(set string, number int) string { return set + "/" + strconv.Itoa(number) }

// hash is the short, stable name of a lead's theory.
func hash(set string, number int) string {
	h := sha256.Sum256([]byte(Key(set, number)))
	return hex.EncodeToString(h[:8])
}

// IDs are the deterministic names of a lead's generated records. The
// declaration and plan carry the window's start date, so a retry on a later
// day declares a fresh window instead of reusing one that already began.
type IDs struct{ Trial, Family, Sleeve, Gate, Declaration, Plan string }

// TrialIDs names the records generated for a lead with a window starting at start.
func TrialIDs(set string, number int, start time.Time) IDs {
	h, day := hash(set, number), start.UTC().Format("20060102")
	return IDs{Trial: "ft-" + h, Family: "forward-trial-" + h, Sleeve: "trial-" + h, Gate: "ftg-" + h, Declaration: "ftd-" + h + "-" + day, Plan: "ftp-" + h + "-" + day}
}

// RunID names a book's admission run for the New York date of at.
func RunID(book string, at time.Time) (string, error) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(book))
	return "ftr-" + at.In(zone).Format(time.DateOnly) + "-" + hex.EncodeToString(h[:6]), nil
}

// Rank orders leads as admission takes them: highest deflated score first,
// then the oldest check. A lead without a score comes last.
func Rank(leads []Lead) {
	slices.SortStableFunc(leads, func(a, b Lead) int {
		switch sa, sb := a.Check.Score, b.Check.Score; {
		case sa != nil && sb == nil:
			return -1
		case sa == nil && sb != nil:
			return 1
		case sa != nil && sb != nil && *sa != *sb:
			return cmp.Compare(*sb, *sa)
		}
		return cmp.Or(a.Check.CheckedAt.Compare(b.Check.CheckedAt), cmp.Compare(a.Check.SetID, b.Check.SetID), cmp.Compare(a.Check.Number, b.Check.Number))
	})
}

// Covered is the union of every trial's symbols on the book, sorted. A trial
// that ended still counts: the safety worker must keep watching every symbol
// the book ever ordered.
func Covered(trials []Trial) []string {
	out := []string{}
	for _, t := range trials {
		out = append(out, t.Symbols...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// LastDecisions keys each lead's latest decision across runs, oldest run first.
func LastDecisions(runs []Run) map[string]Decision {
	runs = slices.Clone(runs)
	slices.SortStableFunc(runs, func(a, b Run) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
	out := map[string]Decision{}
	for _, r := range runs {
		for _, d := range r.Decisions {
			out[Key(d.SetID, d.Number)] = d
		}
	}
	return out
}

func validTime(t time.Time) bool { return !t.IsZero() && t.Year() >= 2000 && t.Year() <= 9998 }

func validSymbols(symbols []string, max int) bool {
	if len(symbols) > max {
		return false
	}
	for i, s := range symbols {
		if !theory.IsSymbol(s) || slices.Contains(symbols[:i], s) {
			return false
		}
	}
	return true
}

// Validate checks a run's shape.
func (r Run) Validate() error {
	if r.Schema != RunSchema || !strategytrial.ValidID(r.ID) || !strategytrial.ValidID(r.BookID) || !validTime(r.At) || !validTime(r.WindowStart) || !r.WindowStart.After(r.At) || len(r.CalendarSHA256) != 64 || r.Leads < 0 || r.Running < 0 || r.Running > MaxRunning || !validSymbols(r.Symbols, MaxSymbols) || !slices.IsSorted(r.Symbols) || r.Decisions == nil || len(r.Decisions) > MaxDecisions {
		return ErrInvalid
	}
	if _, err := hex.DecodeString(r.CalendarSHA256); err != nil {
		return ErrInvalid
	}
	for _, d := range r.Decisions {
		if d.SetID == "" || d.Number < 1 || d.Number > theory.MaxProposals || d.Attempt < 1 || !validSymbols(d.Symbols, theory.MaxSymbols) || d.Reason == "" ||
			d.Status == Admitted && d.TrialID == "" || d.Status == Skipped && d.TrialID != "" || d.Status != Admitted && d.Status != Skipped {
			return ErrInvalid
		}
	}
	return nil
}

// Validate checks a trial's shape and that its names follow from its lead.
func (t Trial) Validate() error {
	ids := TrialIDs(t.SetID, t.Number, t.WindowStart)
	if t.Schema != TrialSchema || t.ID != ids.Trial || t.Family != ids.Family || t.SleeveID != ids.Sleeve || t.GateID != ids.Gate || t.DeclarationID != ids.Declaration || t.PlanID != ids.Plan ||
		!strategytrial.ValidID(t.RunID) || !strategytrial.ValidID(t.BookID) || t.Number < 1 || t.Number > theory.MaxProposals || t.Attempt < 1 || t.StrategyID == "" ||
		len(t.Symbols) == 0 || !validSymbols(t.Symbols, theory.MaxSymbols) || !json.Valid(t.Definition) || len(t.Definition) > theory.MaxSpecBytes ||
		!validTime(t.AdmittedAt) || !t.WindowStart.After(t.AdmittedAt) || !t.WindowEnd.After(t.WindowStart) || !t.OutcomeDeadline.After(t.WindowEnd) {
		return ErrInvalid
	}
	return nil
}
