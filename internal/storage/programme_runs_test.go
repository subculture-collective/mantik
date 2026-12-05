package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMemoryProgrammeRuns(t *testing.T) { programmeRunContracts(t, NewMemory()) }
func TestPostgresContractsProgrammeRuns(t *testing.T) {
	p := timerPostgres(t, "programmeruns")
	programmeRunContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_programme_runs SET outcome_status='passed'"); err == nil {
		t.Fatal("finished outcome was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_programme_runs"); err == nil {
		t.Fatal("programme run was deleted")
	}
}

func programmeRunContracts(t *testing.T, s ProgrammeRunStore) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	run := ProgrammeRun{Programme: "k8-2026-12", Hypothesis: "trend5-sma210", RegistryVersion: 1, EntrySHA256: strings.Repeat("a", 64), Window: "from-2008", GateID: "k8-2026-12-trend5-sma210", ClaimedAt: at}
	bad := run
	bad.EntrySHA256 = "x"
	if _, err := s.ClaimProgrammeRun(ctx, bad); !errors.Is(err, ErrInvalidProgrammeRun) {
		t.Fatal("invalid claim accepted", err)
	}
	if _, err := s.FinishProgrammeRun(ctx, run.Programme, run.Hypothesis, ProgrammeOutcome{Status: "failed", FinishedAt: at}); !errors.Is(err, ErrProgrammeRunNotFound) {
		t.Fatal("unclaimed run finished", err)
	}
	if got, err := s.ClaimProgrammeRun(ctx, run); err != nil || got.GateID != run.GateID {
		t.Fatal(got, err)
	}
	// A second claim is refused whatever its inputs: same entry, another
	// window, or another hypothesis reusing the gate.
	again := run
	again.Window = "from-2016"
	again.EntrySHA256 = strings.Repeat("b", 64)
	if _, err := s.ClaimProgrammeRun(ctx, again); !errors.Is(err, ErrProgrammeRunExists) {
		t.Fatal("second run claimed", err)
	}
	other := run
	other.Hypothesis = "other"
	if _, err := s.ClaimProgrammeRun(ctx, other); !errors.Is(err, ErrProgrammeRunExists) {
		t.Fatal("gate reused by another hypothesis", err)
	}
	if _, err := s.FinishProgrammeRun(ctx, run.Programme, run.Hypothesis, ProgrammeOutcome{Status: "failed", FinishedAt: at.Add(-time.Second)}); !errors.Is(err, ErrInvalidProgrammeRun) {
		t.Fatal("outcome before claim accepted", err)
	}
	done, err := s.FinishProgrammeRun(ctx, run.Programme, run.Hypothesis, ProgrammeOutcome{Status: "error", Error: "evaluate failed", FinishedAt: at.Add(time.Hour)})
	if err != nil || done.Outcome == nil || done.Outcome.Status != "error" || done.Outcome.Error != "evaluate failed" {
		t.Fatal(done, err)
	}
	if _, err := s.FinishProgrammeRun(ctx, run.Programme, run.Hypothesis, ProgrammeOutcome{Status: "passed", FinishedAt: at.Add(2 * time.Hour)}); !errors.Is(err, ErrProgrammeRunFinished) {
		t.Fatal("outcome rewritten", err)
	}
	runs, err := s.ProgrammeRuns(ctx, run.Programme)
	if err != nil || len(runs) != 1 || runs[0].Outcome == nil || runs[0].Outcome.Status != "error" || !runs[0].ClaimedAt.Equal(at) {
		t.Fatal(runs, err)
	}
	if runs, err := s.ProgrammeRuns(ctx, "other"); err != nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
}
