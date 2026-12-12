package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestMemoryForwardTrials(t *testing.T) {
	m := NewMemory()
	forwardTrialContracts(t, m)
	forwardTrialOutcomeContracts(t, m, func(tr forwardtrial.Trial, a forward.Assessment) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.recordForwardTrialOutcomeLocked(&tr, a)
	})
}

func TestPostgresContractsForwardTrials(t *testing.T) {
	p := timerPostgres(t, "forwardtrials")
	forwardTrialContracts(t, p)
	ctx := context.Background()
	forwardTrialOutcomeContracts(t, p, func(tr forwardtrial.Trial, a forward.Assessment) error {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err = insertForwardTrialOutcome(ctx, tx, &tr, a); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
	for _, table := range []string{"mantik_forward_trials", "mantik_forward_trial_runs", "mantik_forward_trial_outcomes"} {
		if _, err := p.pool.Exec(ctx, "UPDATE "+table+" SET book_id='other'"); err == nil {
			t.Fatal("a stored row was rewritten", table)
		}
		if _, err := p.pool.Exec(ctx, "DELETE FROM "+table); err == nil {
			t.Fatal("a stored row was deleted", table)
		}
	}
}

func testTrialRun(id string, at time.Time, decisions []forwardtrial.Decision, symbols []string) forwardtrial.Run {
	return forwardtrial.Run{Schema: forwardtrial.RunSchema, ID: id, BookID: "trial-book", At: at, WindowStart: at.Add(time.Hour), CalendarSHA256: strings.Repeat("c", 64),
		Leads: len(decisions), Running: 1, Symbols: symbols, Decisions: decisions}
}

func testTrial(s theory.Set, c theory.Check, run forwardtrial.Run) forwardtrial.Trial {
	ids := forwardtrial.TrialIDs(s.ID, c.Number, run.WindowStart)
	th := s.Theories[c.Number-1]
	return forwardtrial.Trial{Schema: forwardtrial.TrialSchema, ID: ids.Trial, RunID: run.ID, BookID: run.BookID, SetID: s.ID, Number: c.Number, Attempt: c.Attempt, Symbol: s.Symbol,
		StrategyID: c.StrategyID, Name: th.Name, Symbols: th.Symbols, Definition: th.Spec, Score: c.Score, Family: ids.Family, SleeveID: ids.Sleeve, GateID: ids.Gate,
		DeclarationID: ids.Declaration, PlanID: ids.Plan, WindowStart: run.WindowStart, WindowEnd: run.WindowStart.AddDate(0, 0, 189), OutcomeDeadline: run.WindowStart.AddDate(0, 0, 279), AdmittedAt: run.At}
}

func admittedDecision(tr forwardtrial.Trial) forwardtrial.Decision {
	return forwardtrial.Decision{SetID: tr.SetID, Number: tr.Number, Attempt: tr.Attempt, StrategyID: tr.StrategyID, Symbols: tr.Symbols, Status: forwardtrial.Admitted, Reason: forwardtrial.ReasonAdmitted, TrialID: tr.ID}
}

func forwardTrialContracts(t *testing.T, s interface {
	TheoryStore
	TheoryCheckStore
	ForwardTrialStore
}) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 13, 30, 0, 0, time.UTC)
	if leads, err := s.TheoryLeads(ctx); err != nil || leads == nil || len(leads) != 0 {
		t.Fatal(leads, err)
	}
	if trials, err := s.ForwardTrials(ctx); err != nil || trials == nil || len(trials) != 0 {
		t.Fatal(trials, err)
	}
	if runs, err := s.ForwardTrialRuns(ctx, 10); err != nil || runs == nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
	if last, err := s.LastForwardTrialDecisions(ctx); err != nil || last == nil || len(last) != 0 {
		t.Fatal(last, err)
	}
	lee, gci := testTheorySet(t, "LEE", at.Add(-48*time.Hour), 1), testTheorySet(t, "GCI", at.Add(-47*time.Hour), 2)
	for _, set := range []theory.Set{lee, gci} {
		if _, _, err := s.RecordTheorySet(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	lead, _, err := s.RecordTheoryCheck(ctx, testTheoryCheck(lee, 1, 1, theory.Lead, at.Add(-24*time.Hour), new(0.1)))
	if err != nil {
		t.Fatal(err)
	}
	failed, _, err := s.RecordTheoryCheck(ctx, testTheoryCheck(gci, 1, 1, theory.Failed, at.Add(-24*time.Hour), nil))
	if err != nil {
		t.Fatal(err)
	}
	leads, err := s.TheoryLeads(ctx)
	var spec bytes.Buffer
	if err == nil && len(leads) == 1 {
		err = json.Compact(&spec, leads[0].Theory.Spec)
	}
	if err != nil || len(leads) != 1 || leads[0].Check.SetID != lee.ID || leads[0].Theory.StrategyID != lead.StrategyID || spec.String() != string(lee.Theories[0].Spec) {
		t.Fatal(leads, err)
	}

	first := testTrialRun("ftr-2026-12-14-abc", at, nil, []string{"LEE"})
	trial := testTrial(lee, lead, first)
	first.Decisions = []forwardtrial.Decision{admittedDecision(trial)}
	if _, _, err := s.RecordForwardTrialRun(ctx, first, nil); !errors.Is(err, forwardtrial.ErrInvalid) {
		t.Fatal("an admission without its trial was stored", err)
	}
	stored, created, err := s.RecordForwardTrialRun(ctx, first, []forwardtrial.Trial{trial})
	if err != nil || !created || stored.ID != first.ID || len(stored.Decisions) != 1 {
		t.Fatal(stored, created, err)
	}
	if again, created, err := s.RecordForwardTrialRun(ctx, first, []forwardtrial.Trial{trial}); err != nil || created || again.ID != first.ID {
		t.Fatal(again, created, err)
	}
	changed := first
	changed.Leads = 5
	if _, _, err := s.RecordForwardTrialRun(ctx, changed, []forwardtrial.Trial{trial}); !errors.Is(err, ErrForwardTrialConflict) {
		t.Fatal("a changed run replaced the stored one", err)
	}

	// A lead is admitted once: another run cannot admit it again, and the
	// whole run is refused.
	second := testTrialRun("ftr-2026-12-15-abc", at.Add(24*time.Hour), nil, []string{"LEE"})
	twice := testTrial(lee, lead, second)
	second.Decisions = []forwardtrial.Decision{admittedDecision(twice)}
	if _, _, err := s.RecordForwardTrialRun(ctx, second, []forwardtrial.Trial{twice}); !errors.Is(err, ErrForwardTrialConflict) {
		t.Fatal("a lead was admitted twice", err)
	}
	// A theory without a lead cannot become a trial.
	unled := testTrial(gci, failed, second)
	second.Decisions = []forwardtrial.Decision{admittedDecision(unled)}
	if _, _, err := s.RecordForwardTrialRun(ctx, second, []forwardtrial.Trial{unled}); !errors.Is(err, ErrForwardTrialLead) {
		t.Fatal("a trial without a lead was stored", err)
	}
	if _, err := s.ForwardTrialRun(ctx, second.ID); !errors.Is(err, ErrForwardTrialRunNotFound) {
		t.Fatal("a refused run was kept", err)
	}

	// Skips are logged per run; the latest decision per lead wins.
	skip := forwardtrial.Decision{SetID: gci.ID, Number: 1, Attempt: 1, StrategyID: failed.StrategyID, Symbols: []string{"GCI"}, Status: forwardtrial.Skipped, Reason: forwardtrial.ReasonFull}
	second.Decisions = []forwardtrial.Decision{skip}
	if _, created, err := s.RecordForwardTrialRun(ctx, second, nil); err != nil || !created {
		t.Fatal(created, err)
	}
	third := testTrialRun("ftr-2026-12-16-abc", at.Add(48*time.Hour), nil, []string{"LEE"})
	skip.Reason = forwardtrial.ReasonSymbols
	third.Decisions = []forwardtrial.Decision{skip}
	if _, _, err := s.RecordForwardTrialRun(ctx, third, nil); err != nil {
		t.Fatal(err)
	}
	last, err := s.LastForwardTrialDecisions(ctx)
	if err != nil || len(last) != 2 {
		t.Fatal(last, err)
	}
	for _, d := range last {
		if d.SetID == gci.ID && d.Reason != forwardtrial.ReasonSymbols || d.SetID == lee.ID && d.Status != forwardtrial.Admitted {
			t.Fatal(last)
		}
	}
	runs, err := s.ForwardTrialRuns(ctx, 2)
	if err != nil || len(runs) != 2 || runs[0].ID != third.ID || runs[1].ID != second.ID {
		t.Fatal(runs, err)
	}
	trials, err := s.ForwardTrials(ctx)
	if err != nil || len(trials) != 1 || trials[0].ID != trial.ID || !trials[0].WindowStart.Equal(trial.WindowStart) {
		t.Fatal(trials, err)
	}
}

// forwardTrialOutcomeContracts records a trial's concluded assessment once.
// AssessForward writes it with the book's qualification event; record stands
// in for that write here.
func forwardTrialOutcomeContracts(t *testing.T, s ForwardTrialStore, record func(forwardtrial.Trial, forward.Assessment) error) {
	t.Helper()
	ctx := context.Background()
	if outcomes, err := s.ForwardTrialOutcomes(ctx); err != nil || outcomes == nil || len(outcomes) != 0 {
		t.Fatal(outcomes, err)
	}
	trials, err := s.ForwardTrials(ctx)
	if err != nil || len(trials) == 0 {
		t.Fatal(trials, err)
	}
	tr := trials[0]
	a := forward.Assessment{PlanID: tr.PlanID, StrategyID: tr.StrategyID, SleeveID: tr.SleeveID, Policy: forward.AssessmentPolicyForwardOnly, TrialID: tr.ID,
		Status: "failed", Reason: "no_forward_trades", At: tr.OutcomeDeadline, ProgrammeRule: forward.ProgrammeRule, Programme: []string{tr.ID}, ProgrammeTotal: 1}
	passed := a
	passed.Status = "passed"
	if err = record(tr, passed); !errors.Is(err, forwardtrial.ErrInvalid) {
		t.Fatal("a pass without credit was recorded", err)
	}
	if err = record(tr, a); err != nil {
		t.Fatal(err)
	}
	later := a
	later.At = a.At.Add(time.Hour)
	if err = record(tr, later); !errors.Is(err, ErrForwardTrialConflict) {
		t.Fatal("a trial concluded twice", err)
	}
	outcomes, err := s.ForwardTrialOutcomes(ctx)
	if err != nil || len(outcomes) != 1 {
		t.Fatal(outcomes, err)
	}
	o := outcomes[0]
	if o.TrialID != tr.ID || o.SetID != tr.SetID || o.Number != tr.Number || o.Attempt != tr.Attempt || o.Status != "failed" || o.Reason != "no_forward_trades" || !o.At.Equal(a.At) || o.Assessment.ProgrammeTotal != 1 {
		t.Fatal(o)
	}
}
