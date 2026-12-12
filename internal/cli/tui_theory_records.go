package cli

import (
	"fmt"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// theoryStageCell says where a theory stands, from proposal to its forward
// trial's outcome. Without its record it falls back to the history check.
func theoryStageCell(t theory.Theory, c *theory.Check, r *theoryrecord.Record) tuiCell {
	if r == nil {
		return theoryCheckCell(t, c)
	}
	switch r.Stage {
	case theoryrecord.Repeat:
		if r.Repeats != nil {
			return toneCell("repeat of "+r.Repeats.String(), toneDim)
		}
		return toneCell("repeat", toneDim)
	case theoryrecord.Unchecked:
		return toneCell("no verdict: every check failed", toneBad)
	case theoryrecord.InTrial:
		return toneCell("in forward trial", toneGood)
	case theoryrecord.Passed:
		return toneCell("trial passed", toneGood)
	case theoryrecord.Failed:
		return toneCell("trial failed", toneBad)
	case theoryrecord.Aborted:
		return toneCell("trial ended by an outage", toneWarn)
	}
	return theoryCheckCell(t, c)
}

// theoryRecordLines draws where a theory stands after its history check: a
// repeat, its forward trial and the trial's outcome.
func theoryRecordLines(r *theoryrecord.Record, width int) []string {
	if r == nil {
		return nil
	}
	out := []string{"", "RECORD"}
	facts := [][2]string{{"Stage", strings.ReplaceAll(r.Stage, "_", " ")}, {"Why", r.Reason}}
	if r.Repeats != nil {
		facts = append(facts, [2]string{"Repeats", "theory " + r.Repeats.String() + ", the same rule on the same stocks"})
	}
	if r.Rule != "" {
		facts = append(facts, [2]string{"Rule", r.Rule})
	}
	if n := len(r.Checks); n > 0 {
		facts = append(facts, [2]string{"Checks", fmt.Sprintf("%d of %d attempts", n, theory.MaxCheckAttempts)})
	}
	if tr := r.Trial; tr != nil {
		facts = append(facts, [2]string{"Forward trial", fmt.Sprintf("%s on %s, window %s to %s, outcome by %s", tr.ID, tr.BookID, tr.WindowStart.Format("2006-01-02"), tr.WindowEnd.Format("2006-01-02"), tr.OutcomeDeadline.Format("2006-01-02"))})
	}
	if o := r.Outcome; o != nil {
		facts = append(facts, [2]string{"Outcome", strings.ReplaceAll(o.Status, "_", " ") + " on " + o.At.Format("2006-01-02") + ": " + o.Reason})
	}
	out = append(out, factLines(facts, width)...)
	note := "A theory is tried once on its stocks: a later theory with the same rule is dropped as a repeat unless every history check of this one failed."
	if r.Stage == theoryrecord.Passed {
		note = "A pass is forward evidence on paper, not proof that the rule makes money. " + note
	}
	return append(append(out, ""), paragraph(toneDim, note, width)...)
}

// theoryRecordKey matches a record to its theory's row.
func theoryRecordKey(r theoryrecord.Record) string { return theoryCheckKey(r.SetID, r.Number) }
