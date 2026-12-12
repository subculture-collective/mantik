// Package theory checks the trading theories an investigation proposes
// (research loop step 2). A theory is a typed strategy spec, the stocks it
// trades and the reason for it in one sentence. It is research only: it
// cannot place an order, set a size or activate anything. Later steps test
// the kept theories on history and then forward on paper.
package theory

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Schema names the stored theory set.
const Schema = "mantik-theory-set-v1"

const (
	// MaxTheories is how many theories one investigation may keep.
	MaxTheories = 3
	// MaxProposals is how many proposals a submission may carry. Those past
	// MaxTheories are kept as dropped, so the record shows the model went
	// over.
	MaxProposals = 6
	// MaxSymbols is how many stocks one theory may trade.
	MaxSymbols = 20
	// MaxSpecBytes bounds one proposed spec.
	MaxSpecBytes = 8 << 10
	// MaxFacts bounds the evidence of one investigation.
	MaxFacts = 200
	// MaxBytes bounds one submission and one stored set.
	MaxBytes = 384 << 10
)

// Theory statuses.
const (
	Kept    = "kept"
	Dropped = "dropped"
)

// ErrInvalid marks a submission that cannot be recorded at all. A proposal
// that fails its checks is not an error; it is recorded as dropped.
var ErrInvalid = errors.New("invalid theory submission")

var (
	symbolPattern = regexp.MustCompile(`^[A-Z][A-Z0-9.]{0,15}$`)
	factPattern   = regexp.MustCompile(`^[A-Z][0-9]{1,4}$`)
	modelPattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	hashPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	idPattern     = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[A-Z][A-Z0-9.]{0,15}$`)
)

// Fact is one numbered piece of evidence the model read: a price figure, a
// headline, a corporate action or a post.
type Fact struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	At     string `json:"at,omitempty"`
	Source string `json:"source"`
	Text   string `json:"text"`
	URL    string `json:"url,omitempty"`
}

// Proposer is the model that proposed the theories and the prompt it read.
// Model is the name research asked for; empty means the provider's default.
type Proposer struct {
	Provider     string `json:"provider"`
	Model        string `json:"model,omitempty"`
	PromptSHA256 string `json:"prompt_sha256"`
}

// Proposal is one theory as the model wrote it.
type Proposal struct {
	Spec     json.RawMessage `json:"spec"`
	Symbols  []string        `json:"symbols"`
	Reason   string          `json:"reason"`
	Evidence []string        `json:"evidence"`
}

// Submission is what research sends after an investigation: the note's
// evidence, the write-up's summary and the model's proposals.
type Submission struct {
	Symbol    string     `json:"symbol"`
	Question  string     `json:"question,omitempty"`
	NoteAt    time.Time  `json:"note_at"`
	Proposer  Proposer   `json:"proposer"`
	Summary   string     `json:"summary,omitempty"`
	Evidence  []Fact     `json:"evidence"`
	Proposals []Proposal `json:"proposals"`
}

// Theory is one checked proposal. A kept theory compiled and reads only
// daily bars and its own stocks as a universe, which the history check has;
// a dropped one says why not.
type Theory struct {
	Number   int             `json:"number"`
	Spec     json.RawMessage `json:"spec,omitempty"`
	Symbols  []string        `json:"symbols"`
	Reason   string          `json:"reason"`
	Evidence []string        `json:"evidence"`
	Status   string          `json:"status"`
	Dropped  string          `json:"dropped,omitempty"`
	// The fields below are set only for a kept theory.
	StrategyID string `json:"strategy_id,omitempty"`
	Name       string `json:"name,omitempty"`
	// Kind is "expression" or the library recipe's kind.
	Kind    string `json:"kind,omitempty"`
	Cadence string `json:"cadence,omitempty"`
	// Warmup is the number of sessions the spec reads before its first
	// decision.
	Warmup int `json:"warmup,omitempty"`
	// Repeats, on a dropped theory, names the earlier theory with the same
	// rule on the same stocks that made this one a repeat. Theories stored
	// before research loop step 6 have none.
	Repeats *Ref `json:"repeats,omitempty"`
}

// Ref names one theory: its set and its number in the set.
type Ref struct {
	SetID  string `json:"set_id"`
	Number int    `json:"number"`
}

// String writes the reference as set/number.
func (r Ref) String() string { return r.SetID + "/" + strconv.Itoa(r.Number) }

func (r *Ref) valid() bool {
	return r == nil || idPattern.MatchString(r.SetID) && r.Number >= 1 && r.Number <= MaxProposals
}

// Set is the stored record of one investigation's theories. Its ID is the
// note's time and stock, so sending the same note again stores nothing new.
type Set struct {
	ID         string    `json:"id"`
	Schema     string    `json:"schema"`
	Symbol     string    `json:"symbol"`
	Question   string    `json:"question,omitempty"`
	NoteAt     time.Time `json:"note_at"`
	Proposer   Proposer  `json:"proposer"`
	Summary    string    `json:"summary,omitempty"`
	Evidence   []Fact    `json:"evidence"`
	Theories   []Theory  `json:"theories"`
	RecordedAt time.Time `json:"recorded_at"`
}

// SetID names the set of the note taken at noteAt about symbol. It matches
// the note's file name.
func SetID(symbol string, noteAt time.Time) string {
	return noteAt.UTC().Format("20060102T150405Z") + "-" + symbol
}

// Validate checks the submission itself. Its proposals are checked one by
// one and, when they fail, recorded as dropped.
func (sub Submission) Validate() error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
	}
	switch {
	case !symbolPattern.MatchString(sub.Symbol):
		return fail("symbol must be a stock symbol")
	case sub.NoteAt.IsZero() || sub.NoteAt.Year() < 2020:
		return fail("note_at is required")
	case sub.Question != "" && !Text(sub.Question, 1, 600):
		return fail("question must be plain text of at most 600 characters")
	case sub.Summary != "" && !Text(sub.Summary, 1, 1500):
		return fail("summary must be plain text of at most 1500 characters")
	case len(sub.Proposals) == 0 || len(sub.Proposals) > MaxProposals:
		return fail("a submission carries 1 to %d proposals", MaxProposals)
	case len(sub.Evidence) == 0 || len(sub.Evidence) > MaxFacts:
		return fail("a submission carries 1 to %d facts", MaxFacts)
	}
	if err := sub.Proposer.validate(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, f := range sub.Evidence {
		if !factPattern.MatchString(f.ID) || seen[f.ID] || !slices.Contains([]string{"price", "news", "event", "post"}, f.Kind) ||
			!Text(f.Source, 1, 200) || !Text(f.Text, 1, 2000) || f.At != "" && !Text(f.At, 1, 40) || f.URL != "" && !Text(f.URL, 1, 2048) {
			return fail("fact %q is malformed", truncate(f.ID, 8))
		}
		seen[f.ID] = true
	}
	for _, p := range sub.Proposals {
		if len(p.Symbols) > 4*MaxSymbols || len(p.Evidence) > MaxFacts || len(p.Reason) > 4000 {
			return fail("a proposal is too large")
		}
		for _, s := range p.Symbols {
			if len(s) > 64 {
				return fail("a proposal is too large")
			}
		}
	}
	return nil
}

func (p Proposer) validate() error {
	if p.Provider != "claude" && p.Provider != "codex" || p.Model != "" && !modelPattern.MatchString(p.Model) || !hashPattern.MatchString(p.PromptSHA256) {
		return fmt.Errorf("%w: proposer needs provider claude or codex, a model name and the prompt's SHA-256", ErrInvalid)
	}
	return nil
}

// Validate checks a set before it is stored or after it is read.
func (s Set) Validate() error {
	if s.Schema != Schema || !idPattern.MatchString(s.ID) || s.ID != SetID(s.Symbol, s.NoteAt) || s.RecordedAt.IsZero() || len(s.Theories) == 0 || len(s.Theories) > MaxProposals {
		return fmt.Errorf("%w: theory set header", ErrInvalid)
	}
	kept := 0
	for i, t := range s.Theories {
		if t.Number != i+1 || t.Symbols == nil || t.Evidence == nil || !t.Repeats.valid() || t.Repeats != nil && (t.Status != Dropped || t.Repeats.SetID == s.ID) {
			return fmt.Errorf("%w: theory %d", ErrInvalid, i+1)
		}
		switch t.Status {
		case Kept:
			kept++
			if t.StrategyID == "" || t.Dropped != "" {
				return fmt.Errorf("%w: kept theory %d", ErrInvalid, t.Number)
			}
		case Dropped:
			if t.Dropped == "" || t.StrategyID != "" {
				return fmt.Errorf("%w: dropped theory %d", ErrInvalid, t.Number)
			}
		default:
			return fmt.Errorf("%w: theory %d status", ErrInvalid, t.Number)
		}
	}
	if kept > MaxTheories {
		return fmt.Errorf("%w: more than %d kept theories", ErrInvalid, MaxTheories)
	}
	if raw, err := json.Marshal(s); err != nil || len(raw) > MaxBytes {
		return fmt.Errorf("%w: a theory set is at most %d bytes", ErrInvalid, MaxBytes)
	}
	return nil
}

// Summary is a set without its evidence, for listings.
type Summary struct {
	ID         string    `json:"id"`
	Symbol     string    `json:"symbol"`
	Question   string    `json:"question,omitempty"`
	NoteAt     time.Time `json:"note_at"`
	Proposer   Proposer  `json:"proposer"`
	Theories   []Theory  `json:"theories"`
	RecordedAt time.Time `json:"recorded_at"`
}

// Summarize drops the evidence and the summary text.
func (s Set) Summarize() Summary {
	return Summary{ID: s.ID, Symbol: s.Symbol, Question: s.Question, NoteAt: s.NoteAt, Proposer: s.Proposer, Theories: s.Theories, RecordedAt: s.RecordedAt}
}

// Text reports whether s is plain text of min to max runes: valid UTF-8,
// no control or format characters, and no space at either end.
func Text(s string, min, max int) bool {
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n < min || n > max || strings.TrimSpace(s) != s {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func truncate(s string, n int) string {
	if r := []rune(strings.ToValidUTF8(s, "")); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return strings.ToValidUTF8(s, "")
}

// IsSymbol reports whether s looks like a US stock symbol.
func IsSymbol(s string) bool { return symbolPattern.MatchString(s) }
