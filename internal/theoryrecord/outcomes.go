package theoryrecord

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"time"

	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// Count builds the outcome counts of records drawn from investigations sets,
// the latest first; limited says older sets were left out (research loop
// step 6). It reads only stages, kinds, cadences and the operators of each
// score, never a reason or a note.
func Count(records []Record, investigations int, limited bool, at time.Time) theory.Outcomes {
	o := theory.Outcomes{Schema: theory.OutcomesSchema, AsOf: at.UTC(), Investigations: investigations, Limited: limited}
	kinds, signals, cadences := map[string]*theory.OutcomeCounts{}, map[string]*theory.OutcomeCounts{}, map[string]*theory.OutcomeCounts{}
	for _, r := range records {
		switch r.Stage {
		case NotKept:
			o.NotKept++
			continue
		case Repeat:
			o.Repeats++
			continue
		case Waiting, Checking, Unchecked, Dropped, Lead, InTrial, Passed, Failed, Aborted:
		default:
			continue
		}
		add(&o.Kept, r.Stage)
		tally(kinds, tag(r.Theory.Kind), r.Stage)
		tally(cadences, tag(cmp.Or(r.Theory.Cadence, "daily")), r.Stage) // a spec's empty cadence is daily
		for _, s := range Signals(r.Theory) {
			tally(signals, s, r.Stage)
		}
	}
	o.Proposed = o.NotKept + o.Repeats + o.Kept.Tried
	o.Kinds, o.Signals, o.Cadences = rows(kinds), rows(signals), rows(cadences)
	return o
}

// tag is a value fit for an outcome row; an empty or unexpected one is
// "other".
func tag(v string) string {
	if v == "" || len(v) > 32 {
		return "other"
	}
	for i, c := range v {
		if !(c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '_')) {
			return "other"
		}
	}
	return v
}

func add(c *theory.OutcomeCounts, stage string) {
	c.Tried++
	switch stage {
	case Waiting, Checking:
		c.Waiting++
	case Unchecked:
		c.Unchecked++
	case Dropped:
		c.CheckDropped++
	case Lead:
		c.Leads++
	case InTrial:
		c.InTrial++
	case Passed:
		c.TrialPassed++
	case Failed:
		c.TrialFailed++
	case Aborted:
		c.TrialAborted++
	}
}

func tally(m map[string]*theory.OutcomeCounts, value, stage string) {
	if m[value] == nil && len(m) >= theory.MaxOutcomeRows-1 {
		value = "other"
	}
	if m[value] == nil {
		m[value] = &theory.OutcomeCounts{}
	}
	add(m[value], stage)
}

func rows(m map[string]*theory.OutcomeCounts) []theory.OutcomeRow {
	out := []theory.OutcomeRow{}
	for _, v := range slices.Sorted(maps.Keys(m)) {
		out = append(out, theory.OutcomeRow{Value: v, OutcomeCounts: *m[v]})
	}
	return out
}

// Signals names what a kept expression theory's score reads: return (return
// or lag), average (mean), volatility (std), volume, range (high or low),
// rank, condition (gt, lt or where), or level when it reads none of these.
// A library recipe has none; its kind says what it reads.
func Signals(t theory.Theory) []string {
	var d strategyspec.Definition
	if json.Unmarshal(t.Spec, &d) != nil || d.Score == nil {
		return nil
	}
	seen := map[string]bool{}
	var walk func(e *strategyspec.Expr, depth int)
	walk = func(e *strategyspec.Expr, depth int) {
		if e == nil || depth > 64 {
			return
		}
		switch e.Op {
		case "return", "lag":
			seen["return"] = true
		case "mean":
			seen["average"] = true
		case "std":
			seen["volatility"] = true
		case "rank":
			seen["rank"] = true
		case "gt", "lt", "where":
			seen["condition"] = true
		case "field":
			switch e.Field {
			case "volume":
				seen["volume"] = true
			case "high", "low":
				seen["range"] = true
			}
		}
		for _, a := range e.Args {
			walk(a, depth+1)
		}
	}
	walk(d.Score, 0)
	if len(seen) == 0 {
		return []string{"level"}
	}
	return slices.Sorted(maps.Keys(seen))
}
