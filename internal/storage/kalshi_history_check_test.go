package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiHistoryCheckBackend interface {
	StartKalshiHistoryCheck(context.Context, KalshiHistoryCheckRun) error
	RecordKalshiHistoryCheck(context.Context, KalshiHistoryCheck) error
	KalshiHistoryCheckSearch(context.Context) (KalshiHistoryCheckSearch, error)
	KalshiHistoryCheck(context.Context, string) (KalshiHistoryCheck, bool, error)
}

func TestMemoryKalshiHistoryChecks(t *testing.T) { kalshiHistoryCheckContracts(t, NewMemory()) }
func TestPostgresContractsKalshiHistoryChecks(t *testing.T) {
	p := timerPostgres(t, "kalshi_history_checks")
	kalshiHistoryCheckContracts(t, p)
	for range 2 {
		if _, err := p.pool.Exec(context.Background(), migrations.KalshiHistoryChecks); err != nil {
			t.Fatal("history check migration replay", err)
		}
	}
	for _, sql := range []string{"UPDATE mantik_kalshi_history_checks SET verdict='dropped'", "DELETE FROM mantik_kalshi_history_checks", "TRUNCATE mantik_kalshi_history_checks", "UPDATE mantik_kalshi_history_check_runs SET started_at=now()", "DELETE FROM mantik_kalshi_history_check_runs", "TRUNCATE mantik_kalshi_history_check_runs CASCADE"} {
		if _, err := p.pool.Exec(context.Background(), sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
	search, err := p.KalshiHistoryCheckSearch(context.Background())
	if err != nil || search.Runs != 3 {
		t.Fatal(search, err)
	}
}

func historyCheckRecord(record string) (string, string) {
	sum := sha256.Sum256([]byte(record))
	return record, hex.EncodeToString(sum[:])
}

func kalshiHistoryCheckContracts(t *testing.T, s kalshiHistoryCheckBackend) {
	t.Helper()
	ctx := context.Background()
	identity := strings.Repeat("ab", 32)
	at := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	runs := []KalshiHistoryCheckRun{
		{ID: "khc-abababababab-20261213T180000Z-AAAAAAAA", RecipeIdentity: identity, StartedAt: at},
		{ID: "khc-abababababab-20261213T180100Z-BBBBBBBB", RecipeIdentity: identity, StartedAt: at.Add(time.Minute)},
		{ID: "khc-abababababab-20261213T180200Z-CCCCCCCC", RecipeIdentity: identity, StartedAt: at.Add(2 * time.Minute)},
	}
	for _, r := range runs {
		if err := s.StartKalshiHistoryCheck(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.StartKalshiHistoryCheck(ctx, runs[0]); err != nil {
		t.Fatal("identical retry refused", err)
	}
	changed := runs[0]
	changed.StartedAt = at.Add(time.Second)
	if err := s.StartKalshiHistoryCheck(ctx, changed); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("changed run admitted", err)
	}
	if err := s.StartKalshiHistoryCheck(ctx, KalshiHistoryCheckRun{ID: "khc-cdcdcdcdcdcd-20261213T180000Z-AAAAAAAA", RecipeIdentity: identity, StartedAt: at}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("ID of another recipe admitted", err)
	}
	record, sum := historyCheckRecord(`{"verdict":"dropped"}`)
	sharpe := 0.25
	first := KalshiHistoryCheck{ID: runs[0].ID, RecipeIdentity: identity, Verdict: "dropped", Sharpe: &sharpe, Record: record, SHA256: sum, FinishedAt: at.Add(30 * time.Second)}
	if err := s.RecordKalshiHistoryCheck(ctx, first); err != nil {
		t.Fatal(err)
	}
	again := first
	same := 0.25
	again.Sharpe = &same
	if err := s.RecordKalshiHistoryCheck(ctx, again); err != nil {
		t.Fatal("identical retry refused", err)
	}
	other := 0.5
	again.Sharpe = &other
	if err := s.RecordKalshiHistoryCheck(ctx, again); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("changed record admitted", err)
	}
	unstarted := first
	unstarted.ID = "khc-abababababab-20261213T190000Z-DDDDDDDD"
	if err := s.RecordKalshiHistoryCheck(ctx, unstarted); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("record without a run admitted", err)
	}
	bad := first
	bad.ID, bad.SHA256 = runs[1].ID, strings.Repeat("0", 64)
	if err := s.RecordKalshiHistoryCheck(ctx, bad); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("record with a wrong hash admitted", err)
	}
	failedRecord, failedSum := historyCheckRecord(`{"verdict":"failed"}`)
	if err := s.RecordKalshiHistoryCheck(ctx, KalshiHistoryCheck{ID: runs[1].ID, RecipeIdentity: identity, Verdict: "failed", Record: failedRecord, SHA256: failedSum, FinishedAt: at.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	search, err := s.KalshiHistoryCheckSearch(ctx)
	if err != nil || search.Runs != 3 || len(search.Sharpes) != 1 || search.Sharpes[0] != 0.25 {
		t.Fatal(search, err)
	}
	got, ok, err := s.KalshiHistoryCheck(ctx, runs[0].ID)
	if err != nil || !ok || !sameKalshiHistoryCheck(got, first) {
		t.Fatal(got, ok, err)
	}
	if _, ok, err := s.KalshiHistoryCheck(ctx, runs[2].ID); err != nil || ok {
		t.Fatal("unfinished run has a record", ok, err)
	}
}
