package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestMemoryTheoryRecords(t *testing.T) { theoryRecordContracts(t, NewMemory()) }

func TestPostgresContractsTheoryRecords(t *testing.T) {
	theoryRecordContracts(t, timerPostgres(t, "theoryrecords"))
}

type theoryRecordTestStore interface {
	TheoryStore
	TheoryCheckStore
	TheoryRecordStore
}

func theoryRecordContracts(t *testing.T, s theoryRecordTestStore) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 12, 4, 14, 45, 0, time.UTC)
	strategy := "strategy-" + strings.Repeat("ab", 32)
	lee := testTheorySet(t, "LEE", at, 1)
	lee.Theories[0].StrategyID = strategy
	// An investigation of JOF whose theory also trades LEE.
	jof := testTheorySet(t, "JOF", at.Add(time.Hour), 2)
	jof.Theories[0].Symbols = []string{"JOF", "LEE"}
	gci := testTheorySet(t, "GCI", at.Add(2*time.Hour), 3)
	// GCI's second theory was dropped as a repeat of LEE's first.
	gci.Theories[1].Repeats, gci.Theories[1].Dropped = &theory.Ref{SetID: lee.ID, Number: 1}, "it repeats theory "+lee.ID+"/1"
	for _, set := range []theory.Set{lee, jof, gci} {
		if _, _, err := s.RecordTheorySet(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(sets []theory.Set) []string {
		out := []string{}
		for _, set := range sets {
			out = append(out, set.ID)
		}
		return out
	}
	got, err := s.TheoryRecordSets(ctx, TheoryRecordQuery{Symbol: "LEE"}, 10)
	if err != nil || !slices.Equal(ids(got), []string{jof.ID, lee.ID}) || got[1].Evidence != nil || got[1].Summary == "" || len(got[1].Theories) != 2 {
		t.Fatal(ids(got), err)
	}
	if got, err = s.TheoryRecordSets(ctx, TheoryRecordQuery{Symbol: "LEE"}, 1); err != nil || !slices.Equal(ids(got), []string{jof.ID}) {
		t.Fatal(ids(got), err)
	}
	if got, err = s.TheoryRecordSets(ctx, TheoryRecordQuery{StrategyID: strategy}, 10); err != nil || !slices.Equal(ids(got), []string{lee.ID}) {
		t.Fatal(ids(got), err)
	}
	if got, err = s.TheoryRecordSets(ctx, TheoryRecordQuery{}, 10); err != nil || !slices.Equal(ids(got), []string{gci.ID, jof.ID, lee.ID}) || got[0].Theories[1].Repeats == nil || *got[0].Theories[1].Repeats != (theory.Ref{SetID: lee.ID, Number: 1}) {
		t.Fatal(ids(got), err)
	}
	if got, err = s.TheoryRecordSets(ctx, TheoryRecordQuery{Symbol: "NONE"}, 10); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, q := range []TheoryRecordQuery{{Symbol: "lee"}, {StrategyID: "strategy-1"}, {Symbol: "LEE", StrategyID: strategy}} {
		if _, err := s.TheoryRecordSets(ctx, q, 10); !errors.Is(err, theory.ErrInvalid) {
			t.Fatal(q, err)
		}
	}
	if _, err := s.TheoryRecordSets(ctx, TheoryRecordQuery{}, MaxTheoryRecordSets+1); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	// Every attempt, without inputs and results, for the sets asked.
	failed := theory.Check{Schema: theory.CheckSchema, SetID: lee.ID, Number: 1, Attempt: 1, Symbol: "LEE", StrategyID: strategy, Status: theory.Failed, Reason: "the check could not run",
		Inputs: theory.CheckInputs{Assets: []theory.CheckAsset{}, Trials: []string{}, CutoffNote: "cutoff unknown"}, StartedAt: at.Add(time.Hour), CheckedAt: at.Add(time.Hour)}
	dropped := failed
	dropped.Attempt, dropped.Status, dropped.Reason, dropped.CheckedAt = 2, theory.Dropped, "it never traded", at.Add(3*time.Hour)
	dropped.Results = &theory.CheckResults{Neighbours: []theory.Run{}, Years: []theory.Year{}}
	other := failed
	other.SetID, other.Symbol, other.StrategyID = gci.ID, "GCI", gci.Theories[0].StrategyID
	// JOF's theory was dropped by its check as a repeat, without a run.
	repeat := failed
	repeat.SetID, repeat.Symbol, repeat.StrategyID, repeat.Status, repeat.Reason = jof.ID, "JOF", jof.Theories[0].StrategyID, theory.Dropped, "it repeats theory "+lee.ID+"/1"
	repeat.Repeats = &theory.Ref{SetID: lee.ID, Number: 1}
	for _, c := range []theory.Check{failed, dropped, other, repeat} {
		if _, _, err := s.RecordTheoryCheck(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	checks, err := s.TheoryCheckHistory(ctx, []string{lee.ID, jof.ID})
	if err != nil || len(checks) != 3 || checks[0].Attempt != 1 || checks[1].Attempt != 2 || checks[1].Reason != "it never traded" || checks[1].Results != nil || checks[0].Inputs.CutoffNote != "" ||
		checks[2].SetID != jof.ID || checks[2].Repeats == nil || checks[2].Repeats.SetID != lee.ID {
		t.Fatal(checks, err)
	}
	if checks, err = s.TheoryCheckHistory(ctx, nil); err != nil || checks == nil || len(checks) != 0 {
		t.Fatal(checks, err)
	}
}
