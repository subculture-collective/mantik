package storage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiForwardTrialBackend interface {
	KalshiForwardTrialStore
	CreateKalshiBook(context.Context, KalshiBook) (KalshiBook, error)
	AppendKalshiBookCommands(context.Context, string, int64, []KalshiBookCommand) (int64, error)
	StartKalshiHistoryCheck(context.Context, KalshiHistoryCheckRun) error
	RecordKalshiHistoryCheck(context.Context, KalshiHistoryCheck) error
}

func TestMemoryKalshiForwardTrials(t *testing.T) {
	m := NewMemory()
	kalshiForwardTrialContracts(t, m)
	m.mu.Lock()
	p := m.programmeLocked()
	m.mu.Unlock()
	if len(p.stock) != 0 || len(p.kalshi) != 2 {
		t.Fatal("programme misses Kalshi trials", p)
	}
}

func TestPostgresContractsKalshiForwardTrials(t *testing.T) {
	p := timerPostgres(t, "kalshi_forward_trials")
	kalshiForwardTrialContracts(t, p)
	ctx := context.Background()
	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiForwardTrials); err != nil {
			t.Fatal("Kalshi trial migration replay", err)
		}
	}
	for _, sql := range []string{"UPDATE mantik_kalshi_forward_trials SET declared_at=now()", "DELETE FROM mantik_kalshi_forward_trials", "TRUNCATE mantik_kalshi_forward_trials"} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
	programme, err := loadProgramme(ctx, p.pool)
	if err != nil || len(programme.stock) != 0 || len(programme.kalshi) != 2 {
		t.Fatal("programme misses Kalshi trials", programme, err)
	}
}

// kalshiTrial is a valid declaration of identity on book, declared at at.
func kalshiTrial(book, identity string, at time.Time) forwardtrial.KalshiTrial {
	id, sleeve := forwardtrial.KalshiIDs(identity)
	end, deadline := forwardtrial.KalshiWindow(at, 126)
	return forwardtrial.KalshiTrial{Schema: forwardtrial.KalshiTrialSchema, ID: id, Venue: forwardtrial.VenueKalshi, BookID: book, SleeveID: sleeve,
		RecipeIdentity: identity, RecipeLabel: "kalshi-test-v1", Recipe: json.RawMessage(`{"name":"kalshi-test"}`), Series: []string{"KXHIGHNY"},
		BudgetMicros: forwardtrial.KalshiBudgetMicros, Policy: forwardtrial.KalshiEventPolicy, MinimumEvents: 60, WindowSessions: 126, MaximumDrawdown: .3,
		WindowStart: at, WindowEnd: end, OutcomeDeadline: deadline, DeclaredAt: at}
}

func kalshiForwardTrialContracts(t *testing.T, s kalshiForwardTrialBackend) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	if _, err := s.CreateKalshiBook(ctx, KalshiBook{ID: "kalshi-trials", InitialMicros: 10000 * 1_000_000}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RecordKalshiForwardTrial(ctx, kalshiTrial("no-such-book", strings.Repeat("a", 64), at)); !errors.Is(err, ErrKalshiBookNotFound) {
		t.Fatal("trial on a missing book admitted", err)
	}
	maker := kalshiTrial("kalshi-trials", strings.Repeat("a", 64), at)
	stored, created, err := s.RecordKalshiForwardTrial(ctx, maker)
	if err != nil || !created || stored.ID != "kft-aaaaaaaaaaaaaaaa" || stored.SleeveID != "trial-aaaaaaaaaaaaaaaa" {
		t.Fatal(stored, created, err)
	}
	if again, created, err := s.RecordKalshiForwardTrial(ctx, maker); err != nil || created || !sameKalshiTrial(again, maker) {
		t.Fatal("identical retry refused", created, err)
	}
	repeat := kalshiTrial("kalshi-trials", strings.Repeat("a", 64), at.Add(time.Hour))
	if _, _, err := s.RecordKalshiForwardTrial(ctx, repeat); !errors.Is(err, ErrForwardTrialConflict) {
		t.Fatal("second trial of one recipe version admitted", err)
	}
	bad := kalshiTrial("kalshi-trials", strings.Repeat("b", 64), at)
	bad.MinimumEvents = 59
	if _, _, err := s.RecordKalshiForwardTrial(ctx, bad); !errors.Is(err, forwardtrial.ErrInvalid) {
		t.Fatal("weaker evaluation admitted", err)
	}

	// A sleeve opened before its declaration cannot become a trial.
	open, _ := json.Marshal(KalshiSleeveOpen{Label: KalshiSleeveTrial, CapitalMicros: 1000 * 1_000_000})
	if _, err := s.AppendKalshiBookCommands(ctx, "kalshi-trials", 0, []KalshiBookCommand{{Kind: KalshiBookOpen, Sleeve: "trial-cccccccccccccccc", At: at, Evidence: []string{}, Payload: open}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RecordKalshiForwardTrial(ctx, kalshiTrial("kalshi-trials", strings.Repeat("c", 64), at)); !errors.Is(err, ErrKalshiTrialSleeve) {
		t.Fatal("trial declared after its sleeve opened", err)
	}

	// A named history check must be a passed check of the same recipe.
	identity := strings.Repeat("d", 64)
	run := KalshiHistoryCheckRun{ID: "khc-dddddddddddd-20261213T180000Z-AAAAAAAA", RecipeIdentity: identity, StartedAt: at.Add(-time.Hour)}
	if err := s.StartKalshiHistoryCheck(ctx, run); err != nil {
		t.Fatal(err)
	}
	record, sum := historyCheckRecord(`{"verdict":"dropped"}`)
	if err := s.RecordKalshiHistoryCheck(ctx, KalshiHistoryCheck{ID: run.ID, RecipeIdentity: identity, Verdict: "dropped", Record: record, SHA256: sum, FinishedAt: at.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	led := kalshiTrial("kalshi-trials", identity, at)
	led.HistoryCheckID, led.HistoryCheckSHA256 = run.ID, sum
	if _, _, err := s.RecordKalshiForwardTrial(ctx, led); !errors.Is(err, ErrForwardTrialLead) {
		t.Fatal("trial admitted on a dropped check", err)
	}
	passRun := KalshiHistoryCheckRun{ID: "khc-dddddddddddd-20261213T181000Z-BBBBBBBB", RecipeIdentity: identity, StartedAt: at.Add(-time.Hour)}
	if err := s.StartKalshiHistoryCheck(ctx, passRun); err != nil {
		t.Fatal(err)
	}
	passRecord, passSum := historyCheckRecord(`{"verdict":"passed_filter"}`)
	if err := s.RecordKalshiHistoryCheck(ctx, KalshiHistoryCheck{ID: passRun.ID, RecipeIdentity: identity, Verdict: "passed_filter", Record: passRecord, SHA256: passSum, FinishedAt: at}); err != nil {
		t.Fatal(err)
	}
	led.HistoryCheckID, led.HistoryCheckSHA256 = passRun.ID, passSum
	if _, created, err := s.RecordKalshiForwardTrial(ctx, led); err != nil || !created {
		t.Fatal("trial refused on a passed check", err)
	}
	checks, err := s.KalshiHistoryChecksFor(ctx, identity)
	if err != nil || len(checks) != 2 || checks[0].Verdict != "dropped" || checks[1].Verdict != "passed_filter" {
		t.Fatal(checks, err)
	}
	trials, err := s.KalshiForwardTrials(ctx)
	if err != nil || len(trials) != 2 || !slices.ContainsFunc(trials, func(t forwardtrial.KalshiTrial) bool { return t.HistoryCheckID == passRun.ID }) {
		t.Fatal(trials, err)
	}
	for _, tr := range trials {
		if tr.Venue != forwardtrial.VenueKalshi || tr.Validate() != nil {
			t.Fatal("stored trial changed", tr)
		}
	}
}

func TestForwardOnlyProgrammeCountsKalshiTrials(t *testing.T) {
	in := newForwardOnlyInputs(programmeTrials{stock: []forwardtrial.Trial{{ID: "ft-1", PlanID: "p1"}, {ID: "ft-2", PlanID: "p2"}}, kalshi: []string{"kft-aaaaaaaaaaaaaaaa"}}, "p2")
	if in.trial == nil || in.trial.ID != "ft-2" || !slices.Equal(in.programme, []string{"ft-1", "ft-2", "kft-aaaaaaaaaaaaaaaa"}) {
		t.Fatal(in)
	}
}

func TestRecordedProgrammeAcceptsKalshiTrials(t *testing.T) {
	read := func() (programmeTrials, error) {
		return programmeTrials{stock: []forwardtrial.Trial{{ID: "ft-1", PlanID: "p1"}}, kalshi: []string{"kft-aaaaaaaaaaaaaaaa"}}, nil
	}
	in, err := recordedProgramme(forward.Assessment{PlanID: "p1", Programme: []string{"ft-1", "kft-aaaaaaaaaaaaaaaa"}}, read)
	if err != nil || in.trial == nil || len(in.programme) != 2 {
		t.Fatal(in, err)
	}
	if _, err = recordedProgramme(forward.Assessment{PlanID: "p1", Programme: []string{"ft-1", "kft-bbbbbbbbbbbbbbbb"}}, read); err == nil {
		t.Fatal("a missing Kalshi trial was accepted")
	}
}
