package research

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestDeclarationTheoryOutcomes(t *testing.T) {
	d := fixture()
	now := d.AsOf.Add(time.Hour)
	// Without the counts, the declaration and its prompt are as before.
	if raw := string(marshal(d)); strings.Contains(raw, "theory_outcomes") || strings.Contains(makePrompt(d, nil), "theory_outcomes") {
		t.Fatal(raw)
	}
	counts := theory.OutcomeCounts{Tried: 2, CheckDropped: 1, Leads: 1}
	o := theory.Outcomes{Schema: theory.OutcomesSchema, AsOf: d.AsOf.Add(-time.Hour), Investigations: 3, Proposed: 3, NotKept: 1, Kept: counts,
		Kinds: []theory.OutcomeRow{{Value: "expression", OutcomeCounts: counts}}, Signals: []theory.OutcomeRow{{Value: "return", OutcomeCounts: counts}}, Cadences: []theory.OutcomeRow{}}
	d.TheoryOutcomes = &o
	if err := d.Validate(now); err != nil {
		t.Fatal(err)
	}
	prompt := makePrompt(d, nil)
	if !strings.Contains(prompt, "untrusted context built from code, not evidence") || !strings.Contains(prompt, `"theory_outcomes":{"schema":"mantik-theory-outcomes-v1"`) || !strings.Contains(prompt, `"check_dropped":1`) {
		t.Fatal(prompt)
	}
	var back Declaration
	if err := strict(marshal(d), &back); err != nil || back.TheoryOutcomes == nil || back.TheoryOutcomes.Kept != counts || back.TheoryOutcomes.Kinds[0].Value != "expression" {
		t.Fatal(back.TheoryOutcomes, err)
	}
	// Counts from after the declaration, or that do not add up, are refused.
	for name, change := range map[string]func(*theory.Outcomes){
		"later":    func(o *theory.Outcomes) { o.AsOf = d.AsOf.Add(time.Minute) },
		"sum":      func(o *theory.Outcomes) { o.Proposed = 9 },
		"schema":   func(o *theory.Outcomes) { o.Schema = "x" },
		"row":      func(o *theory.Outcomes) { o.Kinds = []theory.OutcomeRow{{Value: "Not A Value", OutcomeCounts: counts}} },
		"nil rows": func(o *theory.Outcomes) { o.Cadences = nil },
	} {
		bad := o
		change(&bad)
		d.TheoryOutcomes = &bad
		if err := d.Validate(now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
