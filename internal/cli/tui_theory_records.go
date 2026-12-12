package cli

import (
	"context"
	"fmt"
	"strconv"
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
		if n := len(r.Checks); n > 0 && r.Checks[n-1].DataDrop {
			return toneCell("no verdict: its data", toneBad)
		}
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

// loadTheoryOutcomes counts how kept theories fared, by kind, signal and
// cadence: the counts a research desk declaration may carry.
func loadTheoryOutcomes(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	o, err := tuiGet[theory.Outcomes](ctx, e, "/v1/theory-outcomes", tuiSlower)
	if err != nil {
		return tuiPane{}, err
	}
	number := func(n int) tuiCell { return textCell(strconv.Itoa(n)) }
	pane := tuiPane{columns: []tuiColumn{{title: "By", width: 8}, {title: "Value", width: 12}, {title: "Tried", width: 6, right: true}, {title: "Waiting", width: 8, right: true},
		{title: "No verdict", width: 10, right: true, optional: true}, {title: "Dropped", width: 8, right: true}, {title: "Leads", width: 6, right: true}, {title: "In trial", width: 9, right: true},
		{title: "Passed", width: 7, right: true}, {title: "Failed", width: 7, right: true}, {title: "Aborted", width: 8, right: true, optional: true}},
		empty: "No theory has been kept yet, so there is nothing to count."}
	add := func(by string, r theory.OutcomeRow) {
		c := r.OutcomeCounts
		pane.rows = append(pane.rows, tuiRow{key: by + "/" + r.Value, value: r,
			cells: []tuiCell{textCell(by), textCell(r.Value), number(c.Tried), number(c.Waiting), number(c.Unchecked), number(c.CheckDropped), number(c.Leads), number(c.InTrial), number(c.TrialPassed), number(c.TrialFailed), number(c.TrialAborted)},
			detail: func(width int) []string {
				facts := [][2]string{{"Tried", strconv.Itoa(c.Tried)}, {"Waiting", strconv.Itoa(c.Waiting)}, {"No verdict", strconv.Itoa(c.Unchecked)}, {"Check dropped", strconv.Itoa(c.CheckDropped)},
					{"Leads", strconv.Itoa(c.Leads)}, {"In trial", strconv.Itoa(c.InTrial)}, {"Trial passed", strconv.Itoa(c.TrialPassed)}, {"Trial failed", strconv.Itoa(c.TrialFailed)}, {"Trial aborted", strconv.Itoa(c.TrialAborted)}}
				out := append([]string{titleLine(by + ": " + r.Value), ""}, factLines(facts, width)...)
				return append(append(out, ""), paragraph(toneDim, "Waiting: for or in the history check. No verdict: all three check attempts failed. Check dropped: the history check dropped it. Trial aborted: an outage ended its forward trial.", width)...)
			}})
	}
	if o.Kept.Tried > 0 {
		add("all", theory.OutcomeRow{Value: "kept", OutcomeCounts: o.Kept})
	}
	for _, part := range []struct {
		by   string
		rows []theory.OutcomeRow
	}{{"kind", o.Kinds}, {"signal", o.Signals}, {"cadence", o.Cadences}} {
		for _, r := range part.rows {
			add(part.by, r)
		}
	}
	pane.head = func(width int) []string {
		older := ""
		if o.Limited {
			older = " Older investigations are left out."
		}
		return paragraph(toneDim, fmt.Sprintf("From the latest %s: %s proposed, %d kept, %d not kept when proposed and %d dropped as repeats.%s A signal is what a rule's score reads; one rule can count under several. Passed and failed are forward paper trials: a pass is forward evidence on paper, not proof that a rule makes money. `mantik theory-outcomes` prints these counts for a research desk declaration.",
			plural(o.Investigations, "investigation"), theoryCount(o.Proposed), o.Kept.Tried, o.NotKept, o.Repeats, older), width)
	}
	return pane, nil
}
