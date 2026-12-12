package theory

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTrainingCutoff(t *testing.T) {
	c, ok := TrainingCutoff("claude-sonnet-5-5")
	if !ok || c.LastDay != "2026-06-30" || c.Published != "Jun 2026" || !strings.HasPrefix(c.Source, "https://platform.claude.com/") {
		t.Fatal(c, ok)
	}
	for _, model := range []string{"", "claude-sonnet-5", "gpt-unknown"} {
		if _, ok := TrainingCutoff(model); ok {
			t.Errorf("%q has a cutoff", model)
		}
	}
	// Every entry is a real day and cites its source.
	for _, c := range TrainingCutoffs() {
		if _, err := time.Parse(time.DateOnly, c.LastDay); err != nil || c.Model == "" || c.Published == "" || !strings.HasPrefix(c.Source, "https://") {
			t.Errorf("%+v", c)
		}
	}
	TrainingCutoffs()[0].LastDay = "changed"
	if TrainingCutoffs()[0].LastDay == "changed" {
		t.Fatal("the table can be changed through its copy")
	}
}

func validCheck() Check {
	at := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	return Check{Schema: CheckSchema, SetID: SetID("TEST", at.Add(-time.Hour)), Number: 1, Attempt: 1, Symbol: "TEST", StrategyID: "strategy-test", Name: "test", Status: Lead, Reason: "it returned 1%",
		Score: new(0.6), Inputs: CheckInputs{Assets: []CheckAsset{}, Trials: []string{"t"}, CutoffNote: "cutoff unknown"}, Results: &CheckResults{}, StartedAt: at, CheckedAt: at.Add(time.Minute)}
}

func TestCheckValidate(t *testing.T) {
	if err := validCheck().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Check){
		"schema":         func(c *Check) { c.Schema = "v0" },
		"set":            func(c *Check) { c.SetID = "not an id" },
		"number":         func(c *Check) { c.Number = MaxProposals + 1 },
		"attempt":        func(c *Check) { c.Attempt = MaxCheckAttempts + 1 },
		"no attempt":     func(c *Check) { c.Attempt = 0 },
		"symbol":         func(c *Check) { c.Symbol = "test" },
		"strategy":       func(c *Check) { c.StrategyID = "" },
		"status":         func(c *Check) { c.Status = "kept" },
		"reason":         func(c *Check) { c.Reason = "" },
		"long reason":    func(c *Check) { c.Reason = strings.Repeat("x", 601) },
		"no start":       func(c *Check) { c.StartedAt = time.Time{} },
		"before start":   func(c *Check) { c.CheckedAt = c.StartedAt.Add(-time.Second) },
		"no assets":      func(c *Check) { c.Inputs.Assets = nil },
		"no trials":      func(c *Check) { c.Inputs.Trials = nil },
		"no cutoff note": func(c *Check) { c.Inputs.CutoffNote = "" },
		"lead results":   func(c *Check) { c.Results = nil },
		"dropped score":  func(c *Check) { c.Status = Dropped },
		"failed score":   func(c *Check) { c.Status = Failed },
		"score above":    func(c *Check) { c.Score = new(1.5) },
		"score below":    func(c *Check) { c.Score = new(-0.1) },
		"too big":        func(c *Check) { c.Inputs.Trials = []string{strings.Repeat("x", MaxCheckBytes)} },
		"lead data drop": func(c *Check) { c.DataDrop = true },
		"repeat data drop": func(c *Check) {
			c.Status, c.Score, c.Results, c.Inputs.Trials, c.DataDrop = Dropped, nil, nil, []string{}, true
			c.Repeats = &Ref{SetID: "20261201T150000Z-LEE", Number: 1}
		},
	} {
		c := validCheck()
		change(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A lead may lack a score when its deflated Sharpe is unavailable, and a
	// drop or failure needs no results.
	c := validCheck()
	c.Score = nil
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Status, c.Results = Failed, nil
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Status, c.DataDrop = Dropped, true
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckBaseSharpe(t *testing.T) {
	c := validCheck()
	if _, ok := c.BaseSharpe(); ok || !c.BaseStarted() {
		t.Fatal("a base run without a Sharpe")
	}
	c.Results.Base.Sharpe = new(0.2)
	if s, ok := c.BaseSharpe(); !ok || s != 0.2 {
		t.Fatal(s, ok)
	}
	c.Inputs.Trials = []string{}
	if c.BaseStarted() {
		t.Fatal("no trial started")
	}
}
