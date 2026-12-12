package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// recordLead stores a kept rule on symbols, distinct by window, and its lead.
func recordLead(t *testing.T, m interface {
	storage.TheoryStore
	storage.TheoryCheckStore
}, symbol string, symbols []string, window int, score float64, noteAt time.Time) theory.Check {
	t.Helper()
	ctx := context.Background()
	def := spec.Definition{Name: "w", Gross: 1, LongOnly: true, Cadence: "weekly", Score: &spec.Expr{Op: "mean", Window: window, Args: []*spec.Expr{{Op: "field", Field: "close"}}}}
	c, err := spec.CompileFor(def, len(symbols))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := c.Spec().ID()
	raw, _ := json.Marshal(def)
	s := theory.Set{ID: theory.SetID(symbol, noteAt), Schema: theory.Schema, Symbol: symbol, NoteAt: noteAt, RecordedAt: noteAt.Add(time.Minute), Summary: "It rose.",
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("e", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: +1%"}},
		Theories: []theory.Theory{{Number: 1, Spec: raw, Symbols: symbols, Reason: "It keeps rising.", Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: id, Name: "w", Kind: "expression", Cadence: "weekly", Warmup: window}}}
	if _, _, err = m.RecordTheorySet(ctx, s); err != nil {
		t.Fatal(err)
	}
	check := theory.Check{Schema: theory.CheckSchema, SetID: s.ID, Number: 1, Attempt: 1, Symbol: symbol, StrategyID: id, Name: "w", Status: theory.Lead, Reason: "passed the filter", Score: &score,
		Inputs:  theory.CheckInputs{Assets: []theory.CheckAsset{}, Trials: []string{"tc-base"}, CutoffNote: "cutoff unknown", Cash: "1000", Account: "cash", BaseCost: executioncost.Default(), StressCost: executioncost.Default(), EngineVersion: "engine-v1"},
		Results: &theory.CheckResults{Base: theory.Run{Role: "base"}, Neighbours: []theory.Run{}, Years: []theory.Year{}}, StartedAt: noteAt.Add(time.Hour), CheckedAt: noteAt.Add(2 * time.Hour)}
	stored, _, err := m.RecordTheoryCheck(ctx, check)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func trialBook(t *testing.T, m *storage.Memory, id, mode string, opened time.Time) {
	t.Helper()
	cfg := account.DefaultCappedConfig(id, "paper-"+id, account.Cash, opened)
	if mode == account.BalanceFunded {
		cfg.FundingMode, cfg.OpeningCash, cfg.DepositAmount, cfg.EveryWeeks = mode, "100000", "0", 0
	}
	if _, err := m.CreateCappedBook(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}

func TestAdmitForwardTrialsDeclaresEachWindowBeforeItOpens(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	now := time.Now().UTC()
	trialBook(t, m, "trial-book", account.BalanceFunded, now.Add(-time.Hour))
	noteAt := now.Add(-48 * time.Hour).Truncate(time.Second)
	low := recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.6, noteAt)
	high := recordLead(t, m, "GCI", []string{"GCI", "NWSA"}, 22, 0.9, noteAt.Add(time.Hour))
	start := now.Add(2 * time.Hour)
	digest := strings.Repeat("c", 64)

	// A crash after the first gate was declared leaves it for the retry to reuse.
	early, err := admit.Build(forwardtrial.Lead{Check: high, Theory: mustTheory(t, m, high)}, "trial-book", "ftr-x", start, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.DeclareStrategyGate(ctx, early.Gate); err != nil {
		t.Fatal(err)
	}

	run, created, err := AdmitForwardTrials(ctx, m, "trial-book", start, digest, nil)
	if err != nil || !created || len(run.Decisions) != 2 || run.Running != 2 || run.Leads != 2 {
		t.Fatal(run, created, err)
	}
	if run.Decisions[0].SetID != high.SetID || run.Decisions[1].SetID != low.SetID {
		t.Fatal("leads were not taken best first", run.Decisions)
	}
	trials, err := m.ForwardTrials(ctx)
	if err != nil || len(trials) != 2 {
		t.Fatal(trials, err)
	}
	for _, trial := range trials {
		gate, err := m.StrategyGate(ctx, trial.GateID)
		if err != nil || gate.Decision == nil || gate.Decision.Status != "forward_only" {
			t.Fatal(gate, err)
		}
		window, err := m.ForwardDeclaration(ctx, trial.DeclarationID)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := m.ForwardAssessmentPlan(ctx, trial.PlanID)
		if err != nil {
			t.Fatal(err)
		}
		d := window.Declaration
		// The window follows its gate's decision, the plan follows the
		// window, and all come before the window opens.
		if !d.WindowStart.Equal(start) || d.BookID != "trial-book" || d.SleeveID != trial.SleeveID || !trial.AdmittedAt.Before(d.WindowStart) || window.DeclaredAt.Before(gate.Decision.At) ||
			!window.DeclaredAt.Before(d.WindowStart) || plan.DeclaredAt.Before(window.DeclaredAt) || !plan.DeclaredAt.Before(d.WindowStart) {
			t.Fatal(trial, gate, window, plan)
		}
	}
	// One run a day: the same call changes nothing.
	again, created, err := AdmitForwardTrials(ctx, m, "trial-book", start, digest, nil)
	if err != nil || created || again.ID != run.ID {
		t.Fatal(again, created, err)
	}
	// The next day nothing new is admitted and the unchanged leads are not
	// recorded again.
	tomorrow := func() time.Time { return now.Add(24 * time.Hour) }
	next, created, err := AdmitForwardTrials(ctx, m, "trial-book", start.Add(24*time.Hour), digest, tomorrow)
	if err != nil || !created || len(next.Decisions) != 0 || next.Running != 2 || next.Leads != 0 {
		t.Fatal(next, created, err)
	}
}

func mustTheory(t *testing.T, m *storage.Memory, c theory.Check) theory.Theory {
	t.Helper()
	s, err := m.TheorySet(context.Background(), c.SetID)
	if err != nil {
		t.Fatal(err)
	}
	return s.Theories[c.Number-1]
}

func TestAdmitForwardTrialsRefusesOtherBooksAndOpenWindows(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	now := time.Now().UTC()
	trialBook(t, m, "rehearsal-book", account.OwnerReceipts, now.Add(-time.Hour))
	trialBook(t, m, "trial-book", account.BalanceFunded, now.Add(-time.Hour))
	recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.6, now.Add(-48*time.Hour).Truncate(time.Second))
	if _, _, err := AdmitForwardTrials(ctx, m, "rehearsal-book", now.Add(time.Hour), strings.Repeat("c", 64), nil); !errors.Is(err, forwardtrial.ErrBook) {
		t.Fatal("trials were admitted to a fixed-funding book", err)
	}
	if _, _, err := AdmitForwardTrials(ctx, m, "trial-book", now.Add(-time.Minute), strings.Repeat("c", 64), nil); err == nil {
		t.Fatal("a window that already opened was declared")
	}
	if trials, err := m.ForwardTrials(ctx); err != nil || len(trials) != 0 {
		t.Fatal(trials, err)
	}
}

func TestForwardTrialRoute(t *testing.T) {
	m := storage.NewMemory()
	mux := http.NewServeMux()
	forwardTrialRoutes(mux, m)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/forward-trials", nil))
	var body struct {
		Trials    []forwardtrial.Trial    `json:"trials"`
		Runs      []forwardtrial.Run      `json:"runs"`
		Decisions []forwardtrial.Decision `json:"decisions"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Trials == nil || body.Runs == nil || body.Decisions == nil {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/forward-trials?x=1", nil))
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
