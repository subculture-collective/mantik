// Package theorycheck checks the theories an investigation proposes: each
// spec must compile, trade listed-looking stocks, cite the investigation's
// evidence and read only data the history check has. It is separate from
// package theory so storage can hold theory records without the strategy
// packages.
package theorycheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// Build checks a submission and each of its proposals. It returns theory.ErrInvalid
// only when the submission itself is malformed.
func Build(sub theory.Submission, recordedAt time.Time) (theory.Set, error) {
	if err := sub.Validate(); err != nil {
		return theory.Set{}, err
	}
	noteAt := sub.NoteAt.UTC().Truncate(time.Second)
	s := theory.Set{
		ID: theory.SetID(sub.Symbol, noteAt), Schema: theory.Schema, Symbol: sub.Symbol, Question: sub.Question, NoteAt: noteAt,
		Proposer: sub.Proposer, Summary: sub.Summary, Evidence: slices.Clone(sub.Evidence), Theories: []theory.Theory{},
		RecordedAt: recordedAt.UTC().Truncate(time.Microsecond),
	}
	known := map[string]bool{}
	for _, f := range s.Evidence {
		known[f.ID] = true
	}
	ids, rules := map[string]int{}, map[string]int{}
	kept := 0
	for i, p := range sub.Proposals {
		t := check(p, i+1, known)
		if t.Status == theory.Kept {
			// A renamed copy compiles to another strategy but the same rule.
			rule, _ := Rule(t)
			first, repeated := ids[t.StrategyID]
			if same, ok := rules[rule]; !repeated && ok && rule != "" {
				first, repeated = same, true
			}
			switch {
			case repeated:
				t = drop(t, fmt.Sprintf("it is the same strategy as theory %d", first))
			case kept == theory.MaxTheories:
				t = drop(t, fmt.Sprintf("an investigation keeps at most %d theories", theory.MaxTheories))
			default:
				ids[t.StrategyID] = t.Number
				if rule != "" {
					rules[rule] = t.Number
				}
				kept++
			}
		}
		s.Theories = append(s.Theories, t)
	}
	return s, s.Validate()
}

// check turns one proposal into a kept or dropped theory.
func check(p theory.Proposal, number int, known map[string]bool) theory.Theory {
	t := theory.Theory{Number: number, Symbols: slices.Clone(p.Symbols), Reason: p.Reason, Evidence: []string{}, Status: theory.Kept}
	if t.Symbols == nil {
		t.Symbols = []string{}
	}
	for _, id := range p.Evidence {
		if known[id] && !slices.Contains(t.Evidence, id) {
			t.Evidence = append(t.Evidence, id)
		}
	}
	if len(p.Spec) > theory.MaxSpecBytes {
		return drop(t, fmt.Sprintf("its spec is longer than %d bytes", theory.MaxSpecBytes))
	}
	var compact bytes.Buffer
	if json.Compact(&compact, p.Spec) == nil {
		t.Spec = compact.Bytes()
	}
	switch {
	case len(t.Spec) == 0:
		return drop(t, "it has no spec")
	case !theory.Text(t.Reason, 1, 300):
		return drop(t, "it gives no one-sentence reason")
	case len(t.Evidence) == 0:
		return drop(t, "it cites none of the investigation's evidence")
	case len(t.Symbols) == 0 || len(t.Symbols) > theory.MaxSymbols:
		return drop(t, fmt.Sprintf("it must trade 1 to %d stocks", theory.MaxSymbols))
	}
	for i, s := range t.Symbols {
		if !theory.IsSymbol(s) || slices.Contains(t.Symbols[:i], s) {
			return drop(t, fmt.Sprintf("%q is not a stock symbol, or is repeated", truncate(s, 20)))
		}
	}
	var d spec.Definition
	decoder := json.NewDecoder(bytes.NewReader(t.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return drop(t, "its spec is not a strategy definition: "+truncate(err.Error(), 200))
	}
	c, err := spec.CompileFor(d, len(t.Symbols))
	if err != nil {
		return drop(t, "its spec does not compile: "+truncate(err.Error(), 200))
	}
	meta := c.Spec()
	// The history check has stored daily bars, and uses the theory's own
	// stocks as a fixed universe.
	if other := slices.DeleteFunc(slices.Clone(meta.Data), func(k string) bool { return k == strategy.KindDailyBars || k == strategy.KindStockUniverse }); len(other) > 0 {
		slices.Sort(other)
		return drop(t, "it reads data the history check does not have: "+strings.Join(slices.Compact(other), ", "))
	}
	id, err := meta.ID()
	if err != nil {
		return drop(t, "its spec has no strategy identity: "+truncate(err.Error(), 200))
	}
	t.StrategyID, t.Name, t.Warmup = id, d.Name, meta.Warmup
	t.Kind, t.Cadence = "expression", d.Cadence
	if t.Cadence == "" {
		t.Cadence = "daily"
	}
	if d.Library != nil {
		t.Kind, t.Cadence = d.Library.Kind, d.Library.Cadence
	}
	return t
}

func drop(t theory.Theory, why string) theory.Theory {
	t.Status, t.Dropped = theory.Dropped, why
	t.StrategyID, t.Name, t.Kind, t.Cadence, t.Warmup = "", "", "", "", 0
	return t
}

func truncate(s string, n int) string {
	if r := []rune(strings.ToValidUTF8(s, "")); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return strings.ToValidUTF8(s, "")
}
