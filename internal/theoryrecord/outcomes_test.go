package theoryrecord

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestSignals(t *testing.T) {
	for spec, want := range map[string][]string{
		`{"name":"a","score":{"op":"field","field":"close"}}`: {"level"},
		`{"name":"a","score":{"op":"where","args":[{"op":"gt","args":[{"op":"field","field":"volume"},{"op":"mean","window":20,"args":[{"op":"field","field":"volume"}]}]},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]},{"op":"const","value":0}]}}`: {"average", "condition", "return", "volume"},
		`{"name":"a","score":{"op":"rank","args":[{"op":"div","args":[{"op":"field","field":"high"},{"op":"std","window":10,"args":[{"op":"lag","window":1,"args":[{"op":"field","field":"low"}]}]}]}]}}`:                                                                  {"range", "rank", "return", "volatility"},
		`{"name":"a","library":{"kind":"trend","lookbacks":[21]}}`: nil,
		`not json`: nil,
	} {
		if got := Signals(theory.Theory{Spec: json.RawMessage(spec)}); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", spec, got, want)
		}
	}
}

func TestCount(t *testing.T) {
	at := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	theoryOf := func(kind, cadence, spec string) theory.Theory {
		return theory.Theory{Status: theory.Kept, Kind: kind, Cadence: cadence, Spec: json.RawMessage(spec)}
	}
	returns := `{"name":"a","score":{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}}`
	records := []Record{
		{Stage: NotKept},
		{Stage: Repeat},
		{Stage: Dropped, Failed: true, Theory: theoryOf("expression", "", returns)},
		{Stage: Failed, Failed: true, Theory: theoryOf("expression", "weekly", returns)},
		{Stage: Passed, Theory: theoryOf("trend", "monthly", `{"name":"b","library":{"kind":"trend"}}`)},
		{Stage: Aborted, Theory: theoryOf("Bad Kind!", "weekly", returns)},
		{Stage: Checking, Theory: theoryOf("expression", "", returns)},
		{Stage: "something new", Theory: theoryOf("expression", "", returns)},
	}
	o := Count(records, 7, true, at)
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	kept := theory.OutcomeCounts{Tried: 5, Waiting: 1, CheckDropped: 1, TrialPassed: 1, TrialFailed: 1, TrialAborted: 1}
	if o.Investigations != 7 || !o.Limited || o.Proposed != 7 || o.NotKept != 1 || o.Repeats != 1 || o.Kept != kept {
		t.Fatalf("%+v", o)
	}
	want := map[string][]theory.OutcomeRow{
		"kinds": {{Value: "expression", OutcomeCounts: theory.OutcomeCounts{Tried: 3, Waiting: 1, CheckDropped: 1, TrialFailed: 1}}, {Value: "other", OutcomeCounts: theory.OutcomeCounts{Tried: 1, TrialAborted: 1}},
			{Value: "trend", OutcomeCounts: theory.OutcomeCounts{Tried: 1, TrialPassed: 1}}},
		"signals":  {{Value: "return", OutcomeCounts: theory.OutcomeCounts{Tried: 4, Waiting: 1, CheckDropped: 1, TrialFailed: 1, TrialAborted: 1}}},
		"cadences": {{Value: "daily", OutcomeCounts: theory.OutcomeCounts{Tried: 2, Waiting: 1, CheckDropped: 1}}, {Value: "monthly", OutcomeCounts: theory.OutcomeCounts{Tried: 1, TrialPassed: 1}}, {Value: "weekly", OutcomeCounts: theory.OutcomeCounts{Tried: 2, TrialFailed: 1, TrialAborted: 1}}},
	}
	for name, got := range map[string][]theory.OutcomeRow{"kinds": o.Kinds, "signals": o.Signals, "cadences": o.Cadences} {
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// No records count to empty lists.
	if empty := Count(nil, 0, false, at); empty.Validate() != nil || empty.Kinds == nil || empty.Proposed != 0 {
		t.Fatalf("%+v", empty)
	}
	// Many kinds fold into other, within the row limit.
	many := []Record{}
	for i := range 40 {
		many = append(many, Record{Stage: Lead, Theory: theoryOf(fmt.Sprintf("kind%d", i), "", returns)})
	}
	if o := Count(many, 40, false, at); o.Validate() != nil || len(o.Kinds) != theory.MaxOutcomeRows || !slices.ContainsFunc(o.Kinds, func(r theory.OutcomeRow) bool { return r.Value == "other" && r.Tried == 9 }) {
		t.Fatalf("%+v", o.Kinds)
	}
}

func TestOutcomesValidate(t *testing.T) {
	at := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	good := Count([]Record{{Stage: Lead, Theory: theory.Theory{Kind: "expression", Spec: json.RawMessage(`{"name":"a","score":{"op":"field","field":"close"}}`)}}}, 1, false, at)
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*theory.Outcomes){
		"schema":        func(o *theory.Outcomes) { o.Schema = "x" },
		"no time":       func(o *theory.Outcomes) { o.AsOf = time.Time{} },
		"proposed":      func(o *theory.Outcomes) { o.Proposed++ },
		"kept sum":      func(o *theory.Outcomes) { o.Kept.Leads++ },
		"negative":      func(o *theory.Outcomes) { o.Kept.Leads, o.Kept.Waiting = -1, 2 },
		"row sum":       func(o *theory.Outcomes) { o.Kinds[0].Tried++ },
		"row value":     func(o *theory.Outcomes) { o.Kinds[0].Value = "Expression" },
		"row order":     func(o *theory.Outcomes) { o.Kinds = append(o.Kinds, o.Kinds[0]) },
		"nil rows":      func(o *theory.Outcomes) { o.Signals = nil },
		"row too large": func(o *theory.Outcomes) { o.Kinds[0].Tried, o.Kinds[0].Leads = 2, 2 },
	} {
		o := good
		o.Kinds, o.Signals, o.Cadences = slices.Clone(good.Kinds), slices.Clone(good.Signals), slices.Clone(good.Cadences)
		change(&o)
		if err := o.Validate(); !errors.Is(err, theory.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
