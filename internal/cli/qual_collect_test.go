package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/probe"
)

// Every attempt leaves a record, including one that fails before a cycle.
func TestQualCollectJournalsEveryFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QUAL_TEST_DATABASE", "postgres://127.0.0.1:1/none?connect_timeout=1")
	journal := filepath.Join(dir, "journal")
	args := []string{"--database-env", "QUAL_TEST_DATABASE", "--declaration", "window", "--plan", "plan", "--strategy-input", "t.json", "--credentials-file", "c.json", "--journal", journal, "--stage", filepath.Join(dir, "cycle.json")}
	if err := runQualCollect(context.Background(), args, io.Discard, io.Discard); err == nil {
		t.Fatal("unreachable database accepted")
	}
	raw, err := os.ReadFile(filepath.Join(journal, "qual-cycles.jsonl"))
	if err != nil || strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), `"status":"failed"`) || !strings.Contains(string(raw), `"declaration_id":"window"`) {
		t.Fatal("failure not journaled", string(raw), err)
	}
	if err = runQualCollect(context.Background(), append(args[:len(args)-1], "cycle.json"), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatal("relative stage accepted", err)
	}
}

// The supervisor polls the stage file, so it must only ever see whole cycles.
func TestStageQualCycleReplacesTheSupervisorsInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cycle.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stageQualCycle(path, service.IncubationInput{ID: "qual-one", SellLimits: map[string]string{"MSFT": "99"}}); err != nil {
		t.Fatal(err)
	}
	var got service.IncubationInput
	if err := readGateJSON(path, &got, 32<<20); err != nil || got.ID != "qual-one" || got.SellLimits["MSFT"] != "99" {
		t.Fatal(got.ID, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".qual-cycle-*"))
	if err != nil || len(left) != 0 {
		t.Fatal("temporary file left behind", left, err)
	}
	if err = stageQualCycle(filepath.Join(filepath.Dir(path), "missing", "cycle.json"), got); err == nil {
		t.Fatal("missing directory accepted")
	}
}

type qualCycleBook struct {
	storage.CappedBookStore
	events []account.BookCommand
}

func (s qualCycleBook) CappedBook(context.Context, string) (account.CappedState, error) {
	return account.CappedState{Events: s.events}, nil
}

// Only evidence the supervisor retained counts as collected.
func TestWaitQualCycleNeedsRetainedEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	book := qualCycleBook{events: []account.BookCommand{{ID: "qual-one", Kind: "incubation_plan"}, {ID: "qual-two", Kind: "qualification_plan"}}}
	var missed qualMissed
	if err := waitQualCycle(ctx, book, "book", "qual-one", time.Millisecond); !errors.As(err, &missed) || missed != "supervisor_did_not_collect" {
		t.Fatal(err)
	}
	if err := waitQualCycle(context.Background(), book, "book", "qual-two", time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestQualTemplateAcceptsTheDeclaredDailyBarStrategy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	p, err := probe.New(probe.Config{Assets: []string{"MSFT"}})
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := p.Spec().ID()
	d := forward.Declaration{ID: "window", StrategyID: sid}
	privateSupervisionJSON(t, path, service.IncubationStrategyInput{SleeveID: "probe", GateID: "gate", Risk: "1", Probe: &probe.Config{Assets: []string{"MSFT"}}})
	tmpl, spec, err := qualTemplate(path, d)
	if err != nil || tmpl.ForwardDeclarationID != "window" || len(tmpl.Assets) != 1 || tmpl.Assets[0] != "MSFT" || spec.Warmup != 1 || !spec.Probe {
		t.Fatal(tmpl, spec, err)
	}
	if _, _, err = qualTemplate(path, forward.Declaration{ID: "window", StrategyID: "other"}); err == nil {
		t.Fatal("another strategy's template accepted")
	}
	for _, kind := range []string{library.Trend, library.Momentum} {
		cfg := library.Default(kind)
		declared, err := library.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		d.StrategyID, _ = declared.Spec().ID()
		privateSupervisionJSON(t, path, service.IncubationStrategyInput{SleeveID: "trend", GateID: "gate", Risk: "1", Library: &cfg, Assets: []string{"MSFT"}})
		_, spec, err = qualTemplate(path, d)
		// Momentum also needs a stock universe, which the collector cannot supply.
		if kind == library.Trend && (err != nil || spec.Warmup < 2) || kind == library.Momentum && (err == nil || !strings.Contains(err.Error(), "daily bars only")) {
			t.Fatal(kind, spec, err)
		}
	}
}

func TestQualLastClosedIgnoresTheOpenSession(t *testing.T) {
	open := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	session := func(days int) alpaca.Session {
		at := open.AddDate(0, 0, days)
		return alpaca.Session{Date: at.Format(time.DateOnly), OpenAt: at, CloseAt: at.Add(6*time.Hour + 30*time.Minute)}
	}
	cal := &service.IncubationCalendar{Sessions: []alpaca.Session{session(-4), session(-3), session(0), session(1)}}
	if got := qualLastClosed(cal, open.Add(time.Hour)); got != "2026-12-11" {
		t.Fatal(got)
	}
}
