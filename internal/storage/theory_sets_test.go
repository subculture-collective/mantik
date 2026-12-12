package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestMemoryTheorySets(t *testing.T) { theorySetContracts(t, NewMemory()) }

func TestPostgresContractsTheorySets(t *testing.T) {
	p := timerPostgres(t, "theorysets")
	theorySetContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_theory_sets SET recorded_at=now()"); err == nil {
		t.Fatal("a stored theory set was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_theory_sets"); err == nil {
		t.Fatal("a stored theory set was deleted")
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO mantik_theory_sets VALUES('20261212T041445Z-GCI','GCI',now(),now(),'{"id":"20261212T041445Z-LEE","symbol":"GCI"}')`); err == nil {
		t.Fatal("a theory set was stored under another note")
	}
}

func testTheorySet(t *testing.T, symbol string, noteAt time.Time, window int) theory.Set {
	t.Helper()
	spec := `{"name":"w","score":{"op":"return","window":` + strings.Repeat("1", window) + `}}`
	s := theory.Set{
		ID: theory.SetID(symbol, noteAt), Schema: theory.Schema, Symbol: symbol, NoteAt: noteAt, Summary: "A director bought shares.",
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("b", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: -3.1%"}},
		Theories: []theory.Theory{
			{Number: 1, Spec: json.RawMessage(spec), Symbols: []string{symbol}, Reason: "A fall may reverse.", Evidence: []string{"P1"}, Status: theory.Kept,
				StrategyID: "strategy-" + strings.Repeat("1", window), Name: "w", Kind: "expression", Cadence: "daily", Warmup: window},
			{Number: 2, Spec: json.RawMessage(`{"name":"x"}`), Symbols: []string{symbol}, Reason: "Magic.", Evidence: []string{"P1"}, Status: theory.Dropped, Dropped: "its spec does not compile"},
		},
		RecordedAt: noteAt.Add(time.Minute),
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

func theorySetContracts(t *testing.T, s TheoryStore) {
	t.Helper()
	ctx := context.Background()
	if list, err := s.TheorySets(ctx, 10); err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := s.TheorySet(ctx, "20261212T041445Z-LEE"); !errors.Is(err, ErrTheorySetNotFound) {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 12, 4, 14, 45, 0, time.UTC)
	first := testTheorySet(t, "LEE", at, 1)
	stored, created, err := s.RecordTheorySet(ctx, first)
	if err != nil || !created || stored.ID != "20261212T041445Z-LEE" || len(stored.Theories) != 2 || stored.Theories[1].Status != theory.Dropped {
		t.Fatal(stored, created, err)
	}
	// One set per note: sending the note again changes nothing.
	again, created, err := s.RecordTheorySet(ctx, testTheorySet(t, "LEE", at, 2))
	if err != nil || created || again.Theories[0].StrategyID != first.Theories[0].StrategyID {
		t.Fatal(again, created, err)
	}
	later := testTheorySet(t, "GCI", at.Add(time.Hour), 2)
	if _, created, err = s.RecordTheorySet(ctx, later); err != nil || !created {
		t.Fatal(created, err)
	}
	list, err := s.TheorySets(ctx, 10)
	if err != nil || len(list) != 2 || list[0].ID != later.ID || list[1].ID != first.ID || len(list[1].Theories) != 2 || list[1].Proposer.Model != "claude-sonnet-5-5" {
		t.Fatal(list, err)
	}
	if list, err = s.TheorySets(ctx, 1); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	full, err := s.TheorySet(ctx, first.ID)
	if err != nil || len(full.Evidence) != 1 || full.Summary == "" || !full.RecordedAt.Equal(first.RecordedAt) {
		t.Fatal(full, err)
	}
	if _, err := s.TheorySet(ctx, "LEE"); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.TheorySets(ctx, 0); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
	forged := first
	forged.ID = "20261212T041446Z-LEE"
	if _, _, err := s.RecordTheorySet(ctx, forged); !errors.Is(err, theory.ErrInvalid) {
		t.Fatal(err)
	}
}
