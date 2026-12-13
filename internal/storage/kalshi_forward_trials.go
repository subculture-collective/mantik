package storage

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
)

// ErrKalshiTrialSleeve refuses a Kalshi trial whose sleeve is already open:
// the declaration must come before the sleeve, and so before its first intent.
var ErrKalshiTrialSleeve = errors.New("a Kalshi trial is declared before its sleeve opens")

// KalshiForwardTrialStore records Kalshi forward-trial declarations (#410).
// Records never change; a recipe identity gets one trial.
type KalshiForwardTrialStore interface {
	// RecordKalshiForwardTrial stores a declaration. Sending a stored
	// declaration again changes nothing and returns it with false. Another
	// trial of the same recipe identity is ErrForwardTrialConflict; a
	// history check that is not a passed check of the same recipe is
	// ErrForwardTrialLead; an open sleeve is ErrKalshiTrialSleeve.
	RecordKalshiForwardTrial(context.Context, forwardtrial.KalshiTrial) (forwardtrial.KalshiTrial, bool, error)
	// KalshiForwardTrials lists every Kalshi trial, oldest declaration first.
	KalshiForwardTrials(context.Context) ([]forwardtrial.KalshiTrial, error)
	// KalshiHistoryChecksFor lists a recipe identity's finished history
	// checks, oldest first.
	KalshiHistoryChecksFor(context.Context, string) ([]KalshiHistoryCheck, error)
}

func oldestKalshiTrial(a, b forwardtrial.KalshiTrial) int {
	return cmp.Or(a.DeclaredAt.Compare(b.DeclaredAt), cmp.Compare(a.ID, b.ID))
}

func sameKalshiTrial(a, b forwardtrial.KalshiTrial) bool {
	x, e1 := json.Marshal(a)
	y, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && bytes.Equal(x, y)
}

// RecordKalshiForwardTrial stores a Kalshi trial declaration. See the interface.
func (m *Memory) RecordKalshiForwardTrial(ctx context.Context, t forwardtrial.KalshiTrial) (forwardtrial.KalshiTrial, bool, error) {
	if err := ctx.Err(); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	t = clone(t)
	if err := t.Validate(); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.kalshiForwardTrials[t.ID]; ok {
		if !sameKalshiTrial(old, t) {
			return clone(old), false, ErrForwardTrialConflict
		}
		return clone(old), false, nil
	}
	book, ok := m.kalshiPaperBooks[t.BookID]
	if !ok {
		return forwardtrial.KalshiTrial{}, false, ErrKalshiBookNotFound
	}
	for _, s := range book.sleeves {
		if s.ID == t.SleeveID {
			return forwardtrial.KalshiTrial{}, false, ErrKalshiTrialSleeve
		}
	}
	if t.HistoryCheckID != "" {
		lead := false
		for _, c := range m.kalshi.historyChecks {
			lead = lead || c.ID == t.HistoryCheckID && c.RecipeIdentity == t.RecipeIdentity && c.Verdict == "passed_filter" && c.SHA256 == t.HistoryCheckSHA256
		}
		if !lead {
			return forwardtrial.KalshiTrial{}, false, ErrForwardTrialLead
		}
	}
	if m.kalshiForwardTrials == nil {
		m.kalshiForwardTrials = map[string]forwardtrial.KalshiTrial{}
	}
	m.kalshiForwardTrials[t.ID] = t
	return clone(t), true, nil
}

// KalshiForwardTrials lists every Kalshi trial, oldest declaration first.
func (m *Memory) KalshiForwardTrials(ctx context.Context) ([]forwardtrial.KalshiTrial, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kalshiForwardTrialList(), nil
}

// kalshiForwardTrialList is every Kalshi trial, oldest first. The caller holds m.mu.
func (m *Memory) kalshiForwardTrialList() []forwardtrial.KalshiTrial {
	out := []forwardtrial.KalshiTrial{}
	for _, t := range m.kalshiForwardTrials {
		out = append(out, clone(t))
	}
	slices.SortFunc(out, oldestKalshiTrial)
	return out
}

// KalshiHistoryChecksFor lists a recipe identity's finished checks, oldest first.
func (m *Memory) KalshiHistoryChecksFor(ctx context.Context, identity string) ([]KalshiHistoryCheck, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []KalshiHistoryCheck{}
	for _, c := range m.kalshi.historyChecks {
		if c.RecipeIdentity == identity {
			out = append(out, clone(c))
		}
	}
	slices.SortStableFunc(out, func(a, b KalshiHistoryCheck) int {
		return cmp.Or(a.FinishedAt.Compare(b.FinishedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// RecordKalshiForwardTrial stores a Kalshi trial declaration. See Memory.
func (p *Postgres) RecordKalshiForwardTrial(ctx context.Context, t forwardtrial.KalshiTrial) (forwardtrial.KalshiTrial, bool, error) {
	if err := t.Validate(); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// The book row lock orders this insert with every sleeve open, which
	// appends under the same lock.
	if _, err = kalshiBookRow(ctx, tx, t.BookID, true); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	if old, ok, err := kalshiForwardTrial(ctx, tx, t.ID); err != nil || ok {
		if err == nil && !sameKalshiTrial(old, t) {
			err = ErrForwardTrialConflict
		}
		return old, false, err
	}
	var open bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mantik_kalshi_book_sleeves WHERE book_id=$1 AND sleeve_id=$2)`, t.BookID, t.SleeveID).Scan(&open); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	if open {
		return forwardtrial.KalshiTrial{}, false, ErrKalshiTrialSleeve
	}
	var check *string
	if t.HistoryCheckID != "" {
		var lead bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mantik_kalshi_history_checks WHERE id=$1 AND recipe_identity=$2 AND verdict='passed_filter' AND sha256=$3)`,
			t.HistoryCheckID, t.RecipeIdentity, t.HistoryCheckSHA256).Scan(&lead); err != nil {
			return forwardtrial.KalshiTrial{}, false, err
		}
		if !lead {
			return forwardtrial.KalshiTrial{}, false, ErrForwardTrialLead
		}
		check = &t.HistoryCheckID
	}
	_, err = tx.Exec(ctx, `INSERT INTO mantik_kalshi_forward_trials(id,book_id,sleeve_id,recipe_identity,history_check_id,declared_at,payload) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		t.ID, t.BookID, t.SleeveID, t.RecipeIdentity, check, t.DeclaredAt, raw)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return forwardtrial.KalshiTrial{}, false, ErrForwardTrialConflict
	}
	if err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return forwardtrial.KalshiTrial{}, false, err
	}
	stored, ok, err := kalshiForwardTrial(ctx, p.pool, t.ID)
	if err == nil && !ok {
		err = fmt.Errorf("Kalshi trial %s was not stored", t.ID)
	}
	return stored, err == nil, err
}

func kalshiForwardTrial(ctx context.Context, q cappedQuery, id string) (forwardtrial.KalshiTrial, bool, error) {
	var raw []byte
	var t forwardtrial.KalshiTrial
	err := q.QueryRow(ctx, "SELECT payload FROM mantik_kalshi_forward_trials WHERE id=$1", id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	return t, true, json.Unmarshal(raw, &t)
}

// KalshiForwardTrials lists every Kalshi trial, oldest declaration first.
func (p *Postgres) KalshiForwardTrials(ctx context.Context) ([]forwardtrial.KalshiTrial, error) {
	return loadKalshiForwardTrials(ctx, p.pool)
}

func loadKalshiForwardTrials(ctx context.Context, q cappedQuery) ([]forwardtrial.KalshiTrial, error) {
	rows, err := q.Query(ctx, "SELECT payload FROM mantik_kalshi_forward_trials ORDER BY declared_at, id")
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.KalshiTrial, error) {
		var raw []byte
		var t forwardtrial.KalshiTrial
		if err := row.Scan(&raw); err != nil {
			return t, err
		}
		return t, json.Unmarshal(raw, &t)
	})
	if out == nil {
		out = []forwardtrial.KalshiTrial{}
	}
	return out, err
}

// KalshiHistoryChecksFor lists a recipe identity's finished checks, oldest first.
func (p *Postgres) KalshiHistoryChecksFor(ctx context.Context, identity string) ([]KalshiHistoryCheck, error) {
	rows, err := p.pool.Query(ctx, "SELECT id,recipe_identity,verdict,sharpe,record,sha256,finished_at FROM mantik_kalshi_history_checks WHERE recipe_identity=$1 ORDER BY finished_at, id", identity)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (KalshiHistoryCheck, error) {
		c, _, err := scanKalshiHistoryCheck(row)
		return c, err
	})
	if out == nil {
		out = []KalshiHistoryCheck{}
	}
	return out, err
}

// programmeTrials is every trial in the forward programme: the stock trials
// and the Kalshi trials' IDs. K counts both (owner decision, 2026-12-13).
type programmeTrials struct {
	stock  []forwardtrial.Trial
	kalshi []string
}

// programmeLocked reads the programme. The caller holds m.mu.
func (m *Memory) programmeLocked() programmeTrials {
	p := programmeTrials{stock: m.forwardTrialList()}
	for _, t := range m.kalshiForwardTrialList() {
		p.kalshi = append(p.kalshi, t.ID)
	}
	return p
}

// loadProgramme reads the programme inside q.
func loadProgramme(ctx context.Context, q cappedQuery) (programmeTrials, error) {
	stock, err := loadForwardTrials(ctx, q)
	if err != nil {
		return programmeTrials{}, err
	}
	p := programmeTrials{stock: stock}
	rows, err := q.Query(ctx, "SELECT id FROM mantik_kalshi_forward_trials ORDER BY id")
	if err != nil {
		return programmeTrials{}, err
	}
	p.kalshi, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return p, err
}

var (
	_ KalshiForwardTrialStore = (*Memory)(nil)
	_ KalshiForwardTrialStore = (*Postgres)(nil)
)
