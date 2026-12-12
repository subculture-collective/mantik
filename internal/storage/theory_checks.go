package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// MaxTheoryCheckListing bounds one listing of theory checks.
const MaxTheoryCheckListing = 500

var (
	ErrTheoryCheckNotFound = errors.New("theory check not found")
	// ErrTheoryCheckOrder refuses a check of a theory that is not kept, one
	// after a lead or a drop, and an attempt out of turn.
	ErrTheoryCheckOrder = errors.New("theory check is not the theory's next attempt")
)

// TheoryCheckDue is a kept theory the history check should check next.
// Attempts counts its failed checks so far.
type TheoryCheckDue struct {
	SetID    string `json:"set_id"`
	Number   int    `json:"number"`
	Attempts int    `json:"attempts"`
}

// TheoryCheckStore records the history check of each kept theory and reads it
// back. Checks never change; a failed check is followed by the next attempt.
type TheoryCheckStore interface {
	RecordTheoryCheck(context.Context, theory.Check) (theory.Check, bool, error)
	// TheoryCheck reads a theory's latest attempt.
	TheoryCheck(context.Context, string, int) (theory.Check, error)
	// TheoryChecks lists checks, the latest first.
	TheoryChecks(context.Context, int) ([]theory.Check, error)
	// DueTheoryChecks lists kept theories with no lead or drop and fewer than
	// theory.MaxCheckAttempts failed checks, the last at or before retryFrom,
	// oldest note first.
	DueTheoryChecks(context.Context, time.Time, int) ([]TheoryCheckDue, error)
	// TheoryCheckTallies lists every check whose base run started, with the
	// base Sharpe when that run completed.
	TheoryCheckTallies(context.Context) ([]theory.CheckTally, error)
}

func theoryCheckKey(set string, number int) error {
	if err := theorySetKey(set); err != nil {
		return err
	}
	if number < 1 || number > theory.MaxProposals {
		return fmt.Errorf("%w: a theory number is 1–%d", theory.ErrInvalid, theory.MaxProposals)
	}
	return nil
}

func theoryCheckLimit(limit int) error {
	if limit < 1 || limit > MaxTheoryCheckListing {
		return fmt.Errorf("%w: a listing takes 1–%d checks", theory.ErrInvalid, MaxTheoryCheckListing)
	}
	return nil
}

// theoryCheckWrite validates a check and normalizes its clocks as both stores
// keep them.
func theoryCheckWrite(c theory.Check) (theory.Check, []byte, error) {
	c.StartedAt, c.CheckedAt = dailyBarTime(c.StartedAt), dailyBarTime(c.CheckedAt)
	if err := c.Validate(); err != nil {
		return c, nil, err
	}
	raw, err := json.Marshal(c)
	return c, raw, err
}

// RecordTheoryCheck stores the theory's next attempt. Sending a stored attempt
// again changes nothing and returns it. It reports whether this call stored it.
func (m *Memory) RecordTheoryCheck(ctx context.Context, c theory.Check) (theory.Check, bool, error) {
	if err := ctx.Err(); err != nil {
		return theory.Check{}, false, err
	}
	c, raw, err := theoryCheckWrite(c)
	if err != nil {
		return theory.Check{}, false, err
	}
	var kept theory.Check
	if err := json.Unmarshal(raw, &kept); err != nil {
		return theory.Check{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := c.SetID + "/" + strconv.Itoa(c.Number)
	have := m.theoryChecks[key]
	if c.Attempt <= len(have) {
		return have[c.Attempt-1], false, nil
	}
	set, ok := m.theorySets[c.SetID]
	if !ok || c.Number > len(set.Theories) || set.Theories[c.Number-1].Status != theory.Kept || set.Theories[c.Number-1].StrategyID != c.StrategyID ||
		c.Attempt != len(have)+1 || slices.ContainsFunc(have, func(h theory.Check) bool { return h.Status != theory.Failed }) {
		return theory.Check{}, false, ErrTheoryCheckOrder
	}
	if m.theoryChecks == nil {
		m.theoryChecks = map[string][]theory.Check{}
	}
	m.theoryChecks[key] = append(have, kept)
	return kept, true, nil
}

// TheoryCheck reads a theory's latest attempt.
func (m *Memory) TheoryCheck(ctx context.Context, set string, number int) (theory.Check, error) {
	if err := cmp.Or(ctx.Err(), theoryCheckKey(set, number)); err != nil {
		return theory.Check{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	have := m.theoryChecks[set+"/"+strconv.Itoa(number)]
	if len(have) == 0 {
		return theory.Check{}, ErrTheoryCheckNotFound
	}
	return have[len(have)-1], nil
}

func newestCheck(a, b theory.Check) int {
	return cmp.Or(b.CheckedAt.Compare(a.CheckedAt), cmp.Compare(b.SetID, a.SetID), cmp.Compare(b.Number, a.Number), cmp.Compare(b.Attempt, a.Attempt))
}

// TheoryChecks lists checks, the latest first.
func (m *Memory) TheoryChecks(ctx context.Context, limit int) ([]theory.Check, error) {
	if err := cmp.Or(ctx.Err(), theoryCheckLimit(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []theory.Check{}
	for _, have := range m.theoryChecks {
		out = append(out, have...)
	}
	slices.SortFunc(out, newestCheck)
	return out[:min(len(out), limit)], nil
}

// DueTheoryChecks lists the kept theories the check should take next.
func (m *Memory) DueTheoryChecks(ctx context.Context, retryFrom time.Time, limit int) ([]TheoryCheckDue, error) {
	if err := cmp.Or(ctx.Err(), theoryCheckLimit(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sets := make([]theory.Set, 0, len(m.theorySets))
	for _, s := range m.theorySets {
		sets = append(sets, s)
	}
	slices.SortFunc(sets, func(a, b theory.Set) int { return cmp.Or(a.NoteAt.Compare(b.NoteAt), cmp.Compare(a.ID, b.ID)) })
	out := []TheoryCheckDue{}
	for _, s := range sets {
		for _, t := range s.Theories {
			have := m.theoryChecks[s.ID+"/"+strconv.Itoa(t.Number)]
			if t.Status != theory.Kept || len(have) >= theory.MaxCheckAttempts || len(have) > 0 && have[len(have)-1].CheckedAt.After(retryFrom) ||
				slices.ContainsFunc(have, func(h theory.Check) bool { return h.Status != theory.Failed }) {
				continue
			}
			if len(out) == limit {
				return out, nil
			}
			out = append(out, TheoryCheckDue{SetID: s.ID, Number: t.Number, Attempts: len(have)})
		}
	}
	return out, nil
}

// TheoryCheckTallies lists every check whose base run started.
func (m *Memory) TheoryCheckTallies(ctx context.Context) ([]theory.CheckTally, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []theory.CheckTally{}
	for _, have := range m.theoryChecks {
		for _, c := range have {
			if c.BaseStarted() {
				t := theory.CheckTally{SetID: c.SetID, Number: c.Number}
				if s, ok := c.BaseSharpe(); ok {
					t.Sharpe = &s
				}
				out = append(out, t)
			}
		}
	}
	// Stable, so each theory's attempts stay in order, as Postgres reads them.
	slices.SortStableFunc(out, func(a, b theory.CheckTally) int {
		return cmp.Or(cmp.Compare(a.SetID, b.SetID), cmp.Compare(a.Number, b.Number))
	})
	return out, nil
}

// RecordTheoryCheck stores the theory's next attempt. See Memory.
func (p *Postgres) RecordTheoryCheck(ctx context.Context, c theory.Check) (theory.Check, bool, error) {
	c, raw, err := theoryCheckWrite(c)
	if err != nil {
		return theory.Check{}, false, err
	}
	// The theory must be kept under the same strategy, have no lead or drop,
	// and have exactly the attempts before this one.
	tag, err := p.pool.Exec(ctx, `INSERT INTO mantik_theory_checks(set_id,number,attempt,status,checked_at,payload)
		SELECT $1::text,$2::int,$3::int,$4::text,$5::timestamptz,$6::jsonb
		WHERE EXISTS (SELECT 1 FROM mantik_theory_sets s, jsonb_array_elements(s.payload->'theories') t
			WHERE s.id=$1 AND (t->>'number')::int=$2 AND t->>'status'='kept' AND t->>'strategy_id'=$7::text)
		AND NOT EXISTS (SELECT 1 FROM mantik_theory_checks WHERE set_id=$1 AND number=$2 AND status<>'failed')
		AND (SELECT count(*) FROM mantik_theory_checks WHERE set_id=$1 AND number=$2)=$3-1
		ON CONFLICT (set_id,number,attempt) DO NOTHING`, c.SetID, c.Number, c.Attempt, c.Status, c.CheckedAt, raw, c.StrategyID)
	if err != nil {
		return theory.Check{}, false, err
	}
	if tag.RowsAffected() == 1 {
		stored, err := p.theoryCheckAttempt(ctx, c.SetID, c.Number, c.Attempt)
		return stored, err == nil, err
	}
	stored, err := p.theoryCheckAttempt(ctx, c.SetID, c.Number, c.Attempt)
	if errors.Is(err, ErrTheoryCheckNotFound) {
		return theory.Check{}, false, ErrTheoryCheckOrder
	}
	return stored, false, err
}

func (p *Postgres) theoryCheckAttempt(ctx context.Context, set string, number, attempt int) (theory.Check, error) {
	return readTheoryCheck(p.pool.QueryRow(ctx, "SELECT payload FROM mantik_theory_checks WHERE set_id=$1 AND number=$2 AND attempt=$3", set, number, attempt))
}

func readTheoryCheck(row pgx.Row) (theory.Check, error) {
	var raw []byte
	var c theory.Check
	if err := row.Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return c, ErrTheoryCheckNotFound
	} else if err != nil {
		return c, err
	}
	return c, json.Unmarshal(raw, &c)
}

// TheoryCheck reads a theory's latest attempt.
func (p *Postgres) TheoryCheck(ctx context.Context, set string, number int) (theory.Check, error) {
	if err := theoryCheckKey(set, number); err != nil {
		return theory.Check{}, err
	}
	return readTheoryCheck(p.pool.QueryRow(ctx, "SELECT payload FROM mantik_theory_checks WHERE set_id=$1 AND number=$2 ORDER BY attempt DESC LIMIT 1", set, number))
}

// TheoryChecks lists checks, the latest first.
func (p *Postgres) TheoryChecks(ctx context.Context, limit int) ([]theory.Check, error) {
	if err := theoryCheckLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT payload FROM mantik_theory_checks ORDER BY checked_at DESC, set_id DESC, number DESC, attempt DESC LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (theory.Check, error) { return readTheoryCheck(row) })
	if out == nil {
		out = []theory.Check{}
	}
	return out, err
}

// DueTheoryChecks lists the kept theories the check should take next.
func (p *Postgres) DueTheoryChecks(ctx context.Context, retryFrom time.Time, limit int) ([]TheoryCheckDue, error) {
	if err := theoryCheckLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `SELECT s.id, (t->>'number')::int,
		(SELECT count(*) FROM mantik_theory_checks c WHERE c.set_id=s.id AND c.number=(t->>'number')::int)
		FROM mantik_theory_sets s, jsonb_array_elements(s.payload->'theories') t
		WHERE t->>'status'='kept' AND NOT EXISTS (SELECT 1 FROM mantik_theory_checks c
			WHERE c.set_id=s.id AND c.number=(t->>'number')::int AND (c.status<>'failed' OR c.attempt>=$1 OR c.checked_at>$2))
		ORDER BY s.note_at, s.id, (t->>'number')::int LIMIT $3`, theory.MaxCheckAttempts, retryFrom, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (TheoryCheckDue, error) {
		var d TheoryCheckDue
		return d, row.Scan(&d.SetID, &d.Number, &d.Attempts)
	})
	if out == nil {
		out = []TheoryCheckDue{}
	}
	return out, err
}

// TheoryCheckTallies lists every check whose base run started.
func (p *Postgres) TheoryCheckTallies(ctx context.Context) ([]theory.CheckTally, error) {
	rows, err := p.pool.Query(ctx, `SELECT set_id, number, (payload->'results'->'base'->>'sharpe')::double precision FROM mantik_theory_checks
		WHERE jsonb_array_length(payload->'inputs'->'trials')>0 ORDER BY set_id, number, attempt`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (theory.CheckTally, error) {
		var t theory.CheckTally
		return t, row.Scan(&t.SetID, &t.Number, &t.Sharpe)
	})
	if out == nil {
		out = []theory.CheckTally{}
	}
	return out, err
}
