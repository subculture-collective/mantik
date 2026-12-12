package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// MaxTheoryRecordSets bounds the theory sets one record query reads.
const MaxTheoryRecordSets = 500

var strategyIDPattern = regexp.MustCompile(`^strategy-[0-9a-f]{64}$`)

// TheoryRecordQuery picks theory sets for theory records (research loop step
// 6). With Symbol: the sets that investigated the stock or have a theory that
// trades it. With StrategyID: the sets with a kept theory of that strategy.
// With neither: every set.
type TheoryRecordQuery struct {
	Symbol     string
	StrategyID string
}

func (q TheoryRecordQuery) validate(limit int) error {
	switch {
	case limit < 1 || limit > MaxTheoryRecordSets:
		return fmt.Errorf("%w: a record query reads 1–%d sets", theory.ErrInvalid, MaxTheoryRecordSets)
	case q.Symbol != "" && q.StrategyID != "":
		return fmt.Errorf("%w: ask for a stock or a strategy, not both", theory.ErrInvalid)
	case q.Symbol != "" && !theory.IsSymbol(q.Symbol):
		return fmt.Errorf("%w: %q is not a stock symbol", theory.ErrInvalid, q.Symbol)
	case q.StrategyID != "" && !strategyIDPattern.MatchString(q.StrategyID):
		return fmt.Errorf("%w: a strategy ID is strategy- and 64 hexadecimal digits", theory.ErrInvalid)
	}
	return nil
}

func (q TheoryRecordQuery) matches(s theory.Set) bool {
	switch {
	case q.Symbol != "":
		return s.Symbol == q.Symbol || slices.ContainsFunc(s.Theories, func(t theory.Theory) bool { return slices.Contains(t.Symbols, q.Symbol) })
	case q.StrategyID != "":
		return slices.ContainsFunc(s.Theories, func(t theory.Theory) bool { return t.StrategyID == q.StrategyID })
	}
	return true
}

// TheoryRecordStore reads what a theory's whole record joins. Forward trials
// and their outcomes come from ForwardTrialStore.
type TheoryRecordStore interface {
	// TheoryRecordSets lists the sets the query picks, without their
	// evidence, the latest note first, at most limit.
	TheoryRecordSets(context.Context, TheoryRecordQuery, int) ([]theory.Set, error)
	// TheoryCheckHistory lists every check attempt of the sets, without
	// inputs and results, by set, number and attempt.
	TheoryCheckHistory(context.Context, []string) ([]theory.Check, error)
}

// TheoryRecordSets lists the sets the query picks. See TheoryRecordStore.
func (m *Memory) TheoryRecordSets(ctx context.Context, q TheoryRecordQuery, limit int) ([]theory.Set, error) {
	if err := cmp.Or(ctx.Err(), q.validate(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []theory.Set{}
	for _, s := range m.theorySets {
		if q.matches(s) {
			s.Evidence = nil
			out = append(out, clone(s))
		}
	}
	slices.SortFunc(out, func(a, b theory.Set) int { return cmp.Or(b.NoteAt.Compare(a.NoteAt), cmp.Compare(b.ID, a.ID)) })
	return out[:min(len(out), limit)], nil
}

// TheoryCheckHistory lists every check attempt of the sets.
func (m *Memory) TheoryCheckHistory(ctx context.Context, sets []string) ([]theory.Check, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range sets {
		want[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []theory.Check{}
	for _, have := range m.theoryChecks {
		for _, c := range have {
			if want[c.SetID] {
				c.Inputs, c.Results = theory.CheckInputs{}, nil
				out = append(out, clone(c))
			}
		}
	}
	slices.SortFunc(out, func(a, b theory.Check) int {
		return cmp.Or(cmp.Compare(a.SetID, b.SetID), cmp.Compare(a.Number, b.Number), cmp.Compare(a.Attempt, b.Attempt))
	})
	return out, nil
}

// TheoryRecordSets lists the sets the query picks. See TheoryRecordStore.
func (p *Postgres) TheoryRecordSets(ctx context.Context, q TheoryRecordQuery, limit int) ([]theory.Set, error) {
	if err := q.validate(limit); err != nil {
		return nil, err
	}
	var rows pgx.Rows
	var err error
	switch {
	case q.Symbol != "":
		rows, err = p.pool.Query(ctx, `SELECT payload - 'evidence' FROM mantik_theory_sets
			WHERE symbol=$1 OR payload->'theories' @> jsonb_build_array(jsonb_build_object('symbols', jsonb_build_array($1::text)))
			ORDER BY note_at DESC, id DESC LIMIT $2`, q.Symbol, limit)
	case q.StrategyID != "":
		rows, err = p.pool.Query(ctx, `SELECT payload - 'evidence' FROM mantik_theory_sets
			WHERE payload->'theories' @> jsonb_build_array(jsonb_build_object('strategy_id', $1::text))
			ORDER BY note_at DESC, id DESC LIMIT $2`, q.StrategyID, limit)
	default:
		rows, err = p.pool.Query(ctx, "SELECT payload - 'evidence' FROM mantik_theory_sets ORDER BY note_at DESC, id DESC LIMIT $1", limit)
	}
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (theory.Set, error) {
		var raw []byte
		var s theory.Set
		if err := row.Scan(&raw); err != nil {
			return s, err
		}
		return s, json.Unmarshal(raw, &s)
	})
	if out == nil {
		out = []theory.Set{}
	}
	return out, err
}

// TheoryCheckHistory lists every check attempt of the sets.
func (p *Postgres) TheoryCheckHistory(ctx context.Context, sets []string) ([]theory.Check, error) {
	if len(sets) == 0 {
		return []theory.Check{}, nil
	}
	rows, err := p.pool.Query(ctx, `SELECT payload - 'inputs' - 'results' FROM mantik_theory_checks
		WHERE set_id = ANY($1::text[]) ORDER BY set_id, number, attempt`, sets)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (theory.Check, error) { return readTheoryCheck(row) })
	if out == nil {
		out = []theory.Check{}
	}
	return out, err
}

var (
	_ TheoryRecordStore = (*Memory)(nil)
	_ TheoryRecordStore = (*Postgres)(nil)
)
