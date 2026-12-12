package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// An investigation's prompt lists at most triedTheoryLimit theories already
// tried on its stock, in at most triedTheoryBytes. A spec longer than
// triedSpecBytes is left out of its line, and a reason is cut to
// triedReasonRunes.
const (
	triedTheoryLimit = 10
	triedTheoryBytes = 6 << 10
	triedSpecBytes   = 600
	triedReasonRunes = 240
)

// triedTheoryStage says, for the model, where a tried theory ended up.
var triedTheoryStage = map[string]string{
	theoryrecord.NotKept:   "not kept when proposed",
	theoryrecord.Waiting:   "waiting for its history check",
	theoryrecord.Checking:  "in its history check",
	theoryrecord.Unchecked: "no verdict, because its history check could not run or its data could not test it; it may be proposed again",
	theoryrecord.Dropped:   "FAILED the history check",
	theoryrecord.Lead:      "a lead from the history check, waiting for a forward paper trial",
	theoryrecord.InTrial:   "in a forward paper trial",
	theoryrecord.Passed:    "passed its forward paper trial",
	theoryrecord.Failed:    "FAILED its forward paper trial",
	theoryrecord.Aborted:   "its forward paper trial was ended by an outage",
}

// triedTheories fits the theories already tried on a stock into a few
// bounded lines for its next investigation (research loop step 6): failures
// first, then theories still being tested or with a result, then those with
// no verdict, then those not kept, each group newest first. Repeats are left
// out, since the theory they repeat is listed. The lines are a record, not
// evidence: a model may not cite them.
func triedTheories(records []theoryrecord.Record) []string {
	group := func(r theoryrecord.Record) int {
		switch {
		case r.Failed:
			return 0
		case r.Stage == theoryrecord.Unchecked:
			return 2
		case r.Stage == theoryrecord.NotKept:
			return 3
		}
		return 1
	}
	pick := []theoryrecord.Record{}
	for _, r := range records {
		if r.Stage != theoryrecord.Repeat && triedTheoryStage[r.Stage] != "" {
			pick = append(pick, r)
		}
	}
	slices.SortStableFunc(pick, func(a, b theoryrecord.Record) int {
		return cmp.Or(cmp.Compare(group(a), group(b)), b.NoteAt.Compare(a.NoteAt))
	})
	out, size := []string{}, 0
	for _, r := range pick {
		line := triedTheoryLine(r)
		if len(out) == triedTheoryLimit || size+len(line)+1 > triedTheoryBytes {
			break
		}
		out, size = append(out, line), size+len(line)+1
	}
	return out
}

// triedTheoryLine is one tried theory in plain text, without angle brackets.
func triedTheoryLine(r theoryrecord.Record) string {
	spec := "not shown, it is too long"
	var b bytes.Buffer
	if json.Compact(&b, r.Theory.Spec) == nil && b.Len() <= triedSpecBytes {
		spec = b.String()
	}
	line := r.NoteAt.UTC().Format("2006-01-02") + " trading " + strings.Join(r.Theory.Symbols, ",") + ": " + triedTheoryStage[r.Stage]
	if reason := plainText(r.Reason); reason != "" {
		line += " (" + truncateRunes(reason, triedReasonRunes) + ")"
	}
	line += ". Spec: " + plainText(spec)
	return strings.NewReplacer("<", "(", ">", ")").Replace(line)
}
