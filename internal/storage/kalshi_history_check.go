package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// KalshiHistoryCheckRun is one started Kalshi history check. Every run is
// stored when it starts, before anything is read, so the count of runs that
// deflates a check's score includes runs that later failed or never finished.
type KalshiHistoryCheckRun struct {
	ID, RecipeIdentity string
	StartedAt          time.Time
}

// KalshiHistoryCheck is a finished run's record: its verdict, the Sharpe
// ratio its score was deflated from (nil when it had too few fills), and the
// record's exact JSON bytes with their SHA-256.
type KalshiHistoryCheck struct {
	ID, RecipeIdentity, Verdict string
	Sharpe                      *float64
	Record, SHA256              string
	FinishedAt                  time.Time
}

// KalshiHistoryCheckSearch is what deflates a check's score: every run
// started so far and the Sharpe ratios of the finished checks that had one.
type KalshiHistoryCheckSearch struct {
	Runs    int64
	Sharpes []float64
}

var (
	kalshiHistoryCheckID = regexp.MustCompile(`^khc-[0-9a-f]{12}-[0-9]{8}T[0-9]{6}Z-[A-Z2-7]{8}$`)
	recipeIdentityHex    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func validateKalshiHistoryCheckRun(v KalshiHistoryCheckRun) (KalshiHistoryCheckRun, error) {
	v.StartedAt = v.StartedAt.UTC().Truncate(time.Microsecond)
	if !kalshiHistoryCheckID.MatchString(v.ID) || !recipeIdentityHex.MatchString(v.RecipeIdentity) || v.ID[4:16] != v.RecipeIdentity[:12] || v.StartedAt.IsZero() {
		return v, ErrInvalidKalshiRecord
	}
	return v, nil
}

func validateKalshiHistoryCheck(v KalshiHistoryCheck) (KalshiHistoryCheck, error) {
	v.FinishedAt = v.FinishedAt.UTC().Truncate(time.Microsecond)
	if !kalshiHistoryCheckID.MatchString(v.ID) || !recipeIdentityHex.MatchString(v.RecipeIdentity) || v.FinishedAt.IsZero() || !validKalshiHash(v.Record, v.SHA256) || !json.Valid([]byte(v.Record)) {
		return v, ErrInvalidKalshiRecord
	}
	if v.Verdict != "passed_filter" && v.Verdict != "dropped" && v.Verdict != "failed" {
		return v, ErrInvalidKalshiRecord
	}
	if v.Sharpe != nil && (math.IsNaN(*v.Sharpe) || math.IsInf(*v.Sharpe, 0)) {
		return v, ErrInvalidKalshiRecord
	}
	return v, nil
}

func sameKalshiHistoryCheck(a, b KalshiHistoryCheck) bool {
	sharpe := (a.Sharpe == nil) == (b.Sharpe == nil) && (a.Sharpe == nil || *a.Sharpe == *b.Sharpe)
	a.Sharpe, b.Sharpe = nil, nil
	return sharpe && a == b
}

// StartKalshiHistoryCheck counts a run. An identical retry is a no-op; a
// different run under the same ID is refused.
func (m *Memory) StartKalshiHistoryCheck(ctx context.Context, run KalshiHistoryCheckRun) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	run, err := validateKalshiHistoryCheckRun(run)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, old := range m.kalshi.historyRuns {
		if old.ID == run.ID {
			if old != run {
				return fmt.Errorf("%w: conflicting history check run", ErrInvalidKalshiRecord)
			}
			return nil
		}
	}
	m.kalshi.historyRuns = append(m.kalshi.historyRuns, run)
	return nil
}

// RecordKalshiHistoryCheck stores a started run's record once. An identical
// retry is a no-op; a different record for the run is refused.
func (m *Memory) RecordKalshiHistoryCheck(ctx context.Context, check KalshiHistoryCheck) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check, err := validateKalshiHistoryCheck(check)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	started := false
	for _, run := range m.kalshi.historyRuns {
		if run.ID == check.ID {
			started = run.RecipeIdentity == check.RecipeIdentity && !check.FinishedAt.Before(run.StartedAt)
		}
	}
	if !started {
		return fmt.Errorf("%w: history check was not started", ErrInvalidKalshiRecord)
	}
	for _, old := range m.kalshi.historyChecks {
		if old.ID == check.ID {
			if !sameKalshiHistoryCheck(old, check) {
				return fmt.Errorf("%w: conflicting history check", ErrInvalidKalshiRecord)
			}
			return nil
		}
	}
	if check.Sharpe != nil {
		s := *check.Sharpe
		check.Sharpe = &s
	}
	m.kalshi.historyChecks = append(m.kalshi.historyChecks, check)
	return nil
}

// KalshiHistoryCheckSearch counts every started run and lists the stored
// Sharpe ratios, in finish order.
func (m *Memory) KalshiHistoryCheckSearch(ctx context.Context) (KalshiHistoryCheckSearch, error) {
	if err := ctx.Err(); err != nil {
		return KalshiHistoryCheckSearch{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	checks := append([]KalshiHistoryCheck(nil), m.kalshi.historyChecks...)
	sort.SliceStable(checks, func(i, j int) bool { return checks[i].FinishedAt.Before(checks[j].FinishedAt) })
	out := KalshiHistoryCheckSearch{Runs: int64(len(m.kalshi.historyRuns))}
	for _, c := range checks {
		if c.Sharpe != nil {
			out.Sharpes = append(out.Sharpes, *c.Sharpe)
		}
	}
	return out, nil
}

// KalshiHistoryCheck returns a stored record. The bool is false when the run
// has no record yet.
func (m *Memory) KalshiHistoryCheck(ctx context.Context, id string) (KalshiHistoryCheck, bool, error) {
	if err := ctx.Err(); err != nil {
		return KalshiHistoryCheck{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.kalshi.historyChecks {
		if c.ID == id {
			return c, true, nil
		}
	}
	return KalshiHistoryCheck{}, false, nil
}

func (p *Postgres) StartKalshiHistoryCheck(ctx context.Context, run KalshiHistoryCheckRun) error {
	run, err := validateKalshiHistoryCheckRun(run)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_history_checks',0))"); err != nil {
		return err
	}
	old := KalshiHistoryCheckRun{ID: run.ID}
	err = tx.QueryRow(ctx, "SELECT recipe_identity,started_at FROM mantik_kalshi_history_check_runs WHERE id=$1", run.ID).Scan(&old.RecipeIdentity, &old.StartedAt)
	if err == nil {
		old.StartedAt = old.StartedAt.UTC()
		if old != run {
			return fmt.Errorf("%w: conflicting history check run", ErrInvalidKalshiRecord)
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO mantik_kalshi_history_check_runs(id,recipe_identity,started_at) VALUES($1,$2,$3)", run.ID, run.RecipeIdentity, run.StartedAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) RecordKalshiHistoryCheck(ctx context.Context, check KalshiHistoryCheck) error {
	check, err := validateKalshiHistoryCheck(check)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_history_checks',0))"); err != nil {
		return err
	}
	var identity string
	var started time.Time
	err = tx.QueryRow(ctx, "SELECT recipe_identity,started_at FROM mantik_kalshi_history_check_runs WHERE id=$1", check.ID).Scan(&identity, &started)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (identity != check.RecipeIdentity || check.FinishedAt.Before(started)) {
		return fmt.Errorf("%w: history check was not started", ErrInvalidKalshiRecord)
	}
	if err != nil {
		return err
	}
	old, found, err := scanKalshiHistoryCheck(tx.QueryRow(ctx, "SELECT id,recipe_identity,verdict,sharpe,record,sha256,finished_at FROM mantik_kalshi_history_checks WHERE id=$1", check.ID))
	if err != nil {
		return err
	}
	if found {
		if !sameKalshiHistoryCheck(old, check) {
			return fmt.Errorf("%w: conflicting history check", ErrInvalidKalshiRecord)
		}
		return nil
	}
	if _, err = tx.Exec(ctx, "INSERT INTO mantik_kalshi_history_checks(id,recipe_identity,finished_at,verdict,sharpe,record,sha256) VALUES($1,$2,$3,$4,$5,$6,$7)", check.ID, check.RecipeIdentity, check.FinishedAt, check.Verdict, check.Sharpe, check.Record, check.SHA256); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) KalshiHistoryCheckSearch(ctx context.Context) (KalshiHistoryCheckSearch, error) {
	var out KalshiHistoryCheckSearch
	if err := p.pool.QueryRow(ctx, "SELECT count(*) FROM mantik_kalshi_history_check_runs").Scan(&out.Runs); err != nil {
		return out, err
	}
	rows, err := p.pool.Query(ctx, "SELECT sharpe FROM mantik_kalshi_history_checks WHERE sharpe IS NOT NULL ORDER BY finished_at, id")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var s float64
		if err := rows.Scan(&s); err != nil {
			return out, err
		}
		out.Sharpes = append(out.Sharpes, s)
	}
	return out, rows.Err()
}

func (p *Postgres) KalshiHistoryCheck(ctx context.Context, id string) (KalshiHistoryCheck, bool, error) {
	return scanKalshiHistoryCheck(p.pool.QueryRow(ctx, "SELECT id,recipe_identity,verdict,sharpe,record,sha256,finished_at FROM mantik_kalshi_history_checks WHERE id=$1", id))
}

func scanKalshiHistoryCheck(row pgx.Row) (KalshiHistoryCheck, bool, error) {
	var c KalshiHistoryCheck
	err := row.Scan(&c.ID, &c.RecipeIdentity, &c.Verdict, &c.Sharpe, &c.Record, &c.SHA256, &c.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return KalshiHistoryCheck{}, false, nil
	}
	if err != nil {
		return KalshiHistoryCheck{}, false, err
	}
	c.FinishedAt = c.FinishedAt.UTC()
	return c, true, nil
}
