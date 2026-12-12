package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestMemoryTheoryChecks(t *testing.T) { theoryCheckContracts(t, NewMemory()) }

func TestPostgresContractsTheoryChecks(t *testing.T) {
	p := timerPostgres(t, "theorychecks")
	theoryCheckContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_theory_checks SET status='lead'"); err == nil {
		t.Fatal("a stored check was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_theory_checks"); err == nil {
		t.Fatal("a stored check was deleted")
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO mantik_theory_checks VALUES('20261212T041445Z-GCI',1,3,'lead',now(),'{"set_id":"20261212T041445Z-LEE","number":1,"attempt":3,"status":"lead"}')`); err == nil {
		t.Fatal("a check was stored under another theory")
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO mantik_theory_checks VALUES('20261212T041445Z-GCI',1,4,'failed',now(),'{"set_id":"20261212T041445Z-GCI","number":1,"attempt":4,"status":"failed"}')`); err == nil {
		t.Fatal("a fourth attempt was stored")
	}
}

func testTheoryCheck(s theory.Set, number, attempt int, status string, at time.Time, sharpe *float64) theory.Check {
	c := theory.Check{Schema: theory.CheckSchema, SetID: s.ID, Number: number, Attempt: attempt, Symbol: s.Symbol, StrategyID: s.Theories[number-1].StrategyID, Name: "w", Status: status, Reason: "a reason",
		Inputs: theory.CheckInputs{Assets: []theory.CheckAsset{{Symbol: s.Symbol, AssetID: "id", Bars: 10}}, Trials: []string{}, CutoffNote: "cutoff unknown"}, StartedAt: at, CheckedAt: at.Add(time.Minute)}
	if status != theory.Failed {
		c.Inputs.Trials = []string{"tc-base"}
		c.Results = &theory.CheckResults{Base: theory.Run{Role: "base", Sharpe: sharpe}, Neighbours: []theory.Run{}, Years: []theory.Year{}}
	}
	if status == theory.Lead {
		c.Score = new(0.7)
	}
	return c
}

func theoryCheckContracts(t *testing.T, s interface {
	TheoryStore
	TheoryCheckStore
}) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 12, 4, 14, 45, 0, time.UTC)
	lee, gci := testTheorySet(t, "LEE", at, 1), testTheorySet(t, "GCI", at.Add(time.Hour), 2)
	// Nothing is due before a theory is kept, and nothing is stored.
	if due, err := s.DueTheoryChecks(ctx, at, 10); err != nil || due == nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	if list, err := s.TheoryChecks(ctx, 10); err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if tallies, err := s.TheoryCheckTallies(ctx); err != nil || tallies == nil || len(tallies) != 0 {
		t.Fatal(tallies, err)
	}
	if _, _, err := s.RecordTheoryCheck(ctx, testTheoryCheck(lee, 1, 1, theory.Lead, at, nil)); !errors.Is(err, ErrTheoryCheckOrder) {
		t.Fatal("a check of an unknown set was stored", err)
	}
	for _, set := range []theory.Set{gci, lee} {
		if _, _, err := s.RecordTheorySet(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	// Each set's kept theory is due, the oldest note first; dropped theories
	// never are.
	due, err := s.DueTheoryChecks(ctx, at, 10)
	if err != nil || len(due) != 2 || due[0] != (TheoryCheckDue{SetID: lee.ID, Number: 1}) || due[1] != (TheoryCheckDue{SetID: gci.ID, Number: 1}) {
		t.Fatal(due, err)
	}
	if due, err := s.DueTheoryChecks(ctx, at, 1); err != nil || len(due) != 1 || due[0].SetID != lee.ID {
		t.Fatal(due, err)
	}
	// A failed first attempt is due again only once it is old enough.
	first := testTheoryCheck(lee, 1, 1, theory.Failed, at, nil)
	stored, created, err := s.RecordTheoryCheck(ctx, first)
	if err != nil || !created || stored.Status != theory.Failed || !stored.CheckedAt.Equal(first.CheckedAt) {
		t.Fatal(stored, created, err)
	}
	if again, created, err := s.RecordTheoryCheck(ctx, first); err != nil || created || again.Attempt != 1 {
		t.Fatal("the same attempt was stored twice", again, created, err)
	}
	if due, err := s.DueTheoryChecks(ctx, first.CheckedAt.Add(-time.Second), 10); err != nil || len(due) != 1 || due[0].SetID != gci.ID {
		t.Fatal(due, err)
	}
	if due, err := s.DueTheoryChecks(ctx, first.CheckedAt, 10); err != nil || len(due) != 2 || due[0] != (TheoryCheckDue{SetID: lee.ID, Number: 1, Attempts: 1}) {
		t.Fatal(due, err)
	}
	// Attempts come in turn, for the kept theory and its strategy only.
	for name, c := range map[string]theory.Check{
		"skipped attempt": testTheoryCheck(lee, 1, 3, theory.Failed, at, nil),
		"dropped theory":  func() theory.Check { c := testTheoryCheck(lee, 1, 2, theory.Failed, at, nil); c.Number = 2; return c }(),
		"other strategy": func() theory.Check {
			c := testTheoryCheck(lee, 1, 2, theory.Failed, at, nil)
			c.StrategyID = "strategy-9"
			return c
		}(),
	} {
		if _, _, err := s.RecordTheoryCheck(ctx, c); !errors.Is(err, ErrTheoryCheckOrder) {
			t.Errorf("%s: %v", name, err)
		}
	}
	invalid := testTheoryCheck(lee, 1, 2, theory.Lead, at, nil)
	invalid.Results = nil
	if _, _, err := s.RecordTheoryCheck(ctx, invalid); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	// A lead ends the theory's checks.
	lead := testTheoryCheck(lee, 1, 2, theory.Lead, at.Add(2*time.Hour), new(0.12))
	if _, created, err := s.RecordTheoryCheck(ctx, lead); err != nil || !created {
		t.Fatal(created, err)
	}
	if _, _, err := s.RecordTheoryCheck(ctx, testTheoryCheck(lee, 1, 3, theory.Failed, at.Add(3*time.Hour), nil)); !errors.Is(err, ErrTheoryCheckOrder) {
		t.Fatal("a check after a lead was stored", err)
	}
	if due, err := s.DueTheoryChecks(ctx, at.Add(10*time.Hour), 10); err != nil || len(due) != 1 || due[0].SetID != gci.ID {
		t.Fatal(due, err)
	}
	latest, err := s.TheoryCheck(ctx, lee.ID, 1)
	if err != nil || latest.Attempt != 2 || latest.Status != theory.Lead || latest.Score == nil || *latest.Score != 0.7 {
		t.Fatal(latest, err)
	}
	if _, err := s.TheoryCheck(ctx, gci.ID, 1); !errors.Is(err, ErrTheoryCheckNotFound) {
		t.Fatal(err)
	}
	if _, err := s.TheoryCheck(ctx, lee.ID, 7); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.TheoryCheck(ctx, "LEE", 1); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	// Three failed attempts end the theory's checks too.
	for attempt := 1; attempt <= theory.MaxCheckAttempts; attempt++ {
		if _, _, err := s.RecordTheoryCheck(ctx, testTheoryCheck(gci, 1, attempt, theory.Failed, at.Add(time.Duration(attempt)*time.Hour), nil)); err != nil {
			t.Fatal(attempt, err)
		}
	}
	if due, err := s.DueTheoryChecks(ctx, at.Add(10*time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	// The listing is newest first, ties by set; only checks whose base run started are
	// tallied, with a Sharpe when it completed.
	list, err := s.TheoryChecks(ctx, 10)
	if err != nil || len(list) != 5 || list[0].SetID != gci.ID || list[0].Attempt != 3 || list[1].SetID != gci.ID || list[2].SetID != lee.ID || list[2].Attempt != 2 {
		t.Fatal(list, err)
	}
	if list, err := s.TheoryChecks(ctx, 2); err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if _, err := s.TheoryChecks(ctx, 0); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.TheoryChecks(ctx, MaxTheoryCheckListing+1); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	tallies, err := s.TheoryCheckTallies(ctx)
	if err != nil || len(tallies) != 1 || tallies[0].SetID != lee.ID || tallies[0].Number != 1 || tallies[0].Sharpe == nil || *tallies[0].Sharpe != 0.12 {
		t.Fatal(tallies, err)
	}
}
