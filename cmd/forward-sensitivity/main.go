// Command forward-sensitivity compares retained evidence offline.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
)

const (
	blockLength  = 5
	familyBudget = 100
)

type input struct {
	Stocks      []forwardtrial.Trial
	Kalshi      []forwardtrial.KalshiTrial
	Assessments []forward.Assessment
	Outcomes    []forwardtrial.KalshiOutcome
}

type comparison struct {
	T                          *float64
	AtOriginalK, AtFixedBudget string
}

type row struct {
	TrialID, Status, Reason                              string
	At                                                   time.Time
	OriginalK, UniqueK, RegisteredK                      int
	MissingFromRecord, MissingFromRegistry, DuplicateIDs []string
	BudgetExceeded                                       bool
	RecordedT                                            string
	OriginalCritical, FixedCritical                      float64
	Observations, Blocks, Tail                           int
	Plain, Block                                         comparison
	DependenceEffect, BudgetEffect                       string
}

func main() {
	var in input
	data, err := io.ReadAll(os.Stdin)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	var rows []row
	if err == nil {
		rows, err = report(in)
	}
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(rows)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func report(in input) ([]row, error) {
	var rows []row
	for _, a := range in.Assessments {
		xs := make([]float64, len(a.Daily))
		for i, d := range a.Daily {
			x, err := strconv.ParseFloat(d.Excess, 64)
			if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || i > 0 && d.Date <= a.Daily[i-1].Date {
				return nil, fmt.Errorf("%s: invalid daily evidence at %d", a.TrialID, i)
			}
			xs[i] = x
		}
		level, err := strconv.ParseFloat(a.Level, 64)
		if err != nil && a.Level != "" {
			return nil, fmt.Errorf("%s: invalid level", a.TrialID)
		}
		rows = append(rows, in.analyze(row{TrialID: a.TrialID, At: a.At, Status: a.Status, Reason: a.Reason, OriginalK: a.ProgrammeTotal, RecordedT: a.AlphaT}, a.Programme, xs, level*float64(a.ProgrammeTotal)))
	}
	for _, o := range in.Outcomes {
		a := o.Assessment
		xs := make([]float64, len(a.Returns))
		for i, e := range a.Returns {
			xs[i] = e.Return
		}
		rows = append(rows, in.analyze(row{TrialID: o.TrialID, At: o.At, Status: o.Status, Reason: o.Reason, OriginalK: a.ProgrammeTotal, RecordedT: strconv.FormatFloat(a.T, 'g', -1, 64)}, a.Programme, xs, a.Level*float64(a.ProgrammeTotal)))
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no assessments or outcomes")
	}
	return rows, nil
}

func (in input) analyze(r row, ids []string, xs []float64, level float64) row {
	registered := map[string]bool{}
	for _, t := range in.Stocks {
		if !t.AdmittedAt.After(r.At) {
			registered[t.ID] = true
		}
	}
	for _, t := range in.Kalshi {
		if !t.DeclaredAt.After(r.At) {
			registered[t.ID] = true
		}
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			r.DuplicateIDs = append(r.DuplicateIDs, id)
			continue
		}
		seen[id] = true
		if !registered[id] {
			r.MissingFromRegistry = append(r.MissingFromRegistry, id)
		}
	}
	for id := range registered {
		if !seen[id] {
			r.MissingFromRecord = append(r.MissingFromRecord, id)
		}
	}
	slices.Sort(r.MissingFromRecord)
	r.UniqueK = len(seen)
	r.RegisteredK = len(registered)
	r.BudgetExceeded = max(r.OriginalK, r.RegisteredK, r.UniqueK) > familyBudget
	r.Observations = len(xs)
	r.Blocks = len(xs) / blockLength
	r.Tail = len(xs) % blockLength
	if !(level > 0 && level < 1) || r.OriginalK < 1 || !seen[r.TrialID] {
		r.Plain = comparison{nil, "missing_assessment_evidence", "missing_assessment_evidence"}
		r.Block = r.Plain
		r.DependenceEffect, r.BudgetEffect = "unavailable", "unavailable"
		return r
	}
	r.OriginalCritical = forward.CriticalTAt(level, r.OriginalK)
	r.FixedCritical = forward.CriticalTAt(level, familyBudget)
	means := make([]float64, r.Blocks)
	for i := range means {
		for _, x := range xs[i*blockLength : (i+1)*blockLength] {
			means[i] += x
		}
		means[i] /= blockLength
	}
	r.Plain = r.compare(xs, "too_few_observations")
	r.Block = r.compare(means, "too_few_blocks")
	r.DependenceEffect = effect(r.Plain.AtOriginalK, r.Block.AtOriginalK)
	r.BudgetEffect = effect(r.Plain.AtOriginalK, r.Plain.AtFixedBudget)
	return r
}

func (r row) compare(xs []float64, short string) comparison {
	if len(xs) < 2 {
		return comparison{nil, short, short}
	}
	var mean, m2 float64
	for i, x := range xs {
		delta := x - mean
		mean += delta / float64(i+1)
		m2 += delta * (x - mean)
	}
	if m2 == 0 {
		return comparison{nil, "zero_variance", "zero_variance"}
	}
	t := mean / math.Sqrt(m2/float64(len(xs)-1)/float64(len(xs)))
	result := func(critical float64) string {
		if t >= critical {
			return "meets"
		}
		return "below"
	}
	c := comparison{&t, result(r.OriginalCritical), result(r.FixedCritical)}
	if r.BudgetExceeded {
		c.AtFixedBudget = "budget_exceeded"
	}
	return c
}

func effect(before, after string) string {
	if (before != "meets" && before != "below") || (after != "meets" && after != "below") {
		return "unavailable"
	}
	if before == after {
		return "unchanged"
	}
	return before + "_to_" + after
}
