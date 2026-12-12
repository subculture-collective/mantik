package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// MaxTheorySetListing bounds one listing of theory sets.
const MaxTheorySetListing = 500

var ErrTheorySetNotFound = errors.New("theory set not found")

var theorySetID = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[A-Z][A-Z0-9.]{0,15}$`)

// TheoryStore records the theories each investigation proposed and reads
// them back. A set is the first one recorded for its note; a later one for
// the same note changes nothing and the stored set is returned.
type TheoryStore interface {
	RecordTheorySet(context.Context, theory.Set) (theory.Set, bool, error)
	TheorySet(context.Context, string) (theory.Set, error)
	TheorySets(context.Context, int) ([]theory.Summary, error)
}

func theorySetKey(id string) error {
	if !theorySetID.MatchString(id) {
		return fmt.Errorf("%w: a theory set ID is the note's time and stock, like 20261212T041445Z-LEE", theory.ErrInvalid)
	}
	return nil
}

func theorySetLimit(limit int) error {
	if limit < 1 || limit > MaxTheorySetListing {
		return fmt.Errorf("%w: a listing takes 1–%d sets", theory.ErrInvalid, MaxTheorySetListing)
	}
	return nil
}

// RecordTheorySet stores the set unless one is already stored for its note.
// It reports whether this call stored it.
func (m *Memory) RecordTheorySet(ctx context.Context, s theory.Set) (theory.Set, bool, error) {
	if err := cmp.Or(ctx.Err(), s.Validate()); err != nil {
		return theory.Set{}, false, err
	}
	// A copy through JSON, as the database keeps it.
	raw, err := json.Marshal(s)
	if err != nil {
		return theory.Set{}, false, err
	}
	var kept theory.Set
	if err := json.Unmarshal(raw, &kept); err != nil {
		return theory.Set{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if stored, ok := m.theorySets[s.ID]; ok {
		return stored, false, nil
	}
	if m.theorySets == nil {
		m.theorySets = map[string]theory.Set{}
	}
	m.theorySets[s.ID] = kept
	return kept, true, nil
}

// TheorySet reads one set with its evidence.
func (m *Memory) TheorySet(ctx context.Context, id string) (theory.Set, error) {
	if err := cmp.Or(ctx.Err(), theorySetKey(id)); err != nil {
		return theory.Set{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.theorySets[id]
	if !ok {
		return theory.Set{}, ErrTheorySetNotFound
	}
	return s, nil
}

// TheorySets lists sets without their evidence, latest note first.
func (m *Memory) TheorySets(ctx context.Context, limit int) ([]theory.Summary, error) {
	if err := cmp.Or(ctx.Err(), theorySetLimit(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []theory.Summary{}
	for _, s := range m.theorySets {
		out = append(out, s.Summarize())
	}
	slices.SortFunc(out, func(a, b theory.Summary) int {
		return cmp.Or(b.NoteAt.Compare(a.NoteAt), cmp.Compare(b.ID, a.ID))
	})
	return out[:min(len(out), limit)], nil
}

// RecordTheorySet stores the set unless one is already stored for its note.
// See Memory.
func (p *Postgres) RecordTheorySet(ctx context.Context, s theory.Set) (theory.Set, bool, error) {
	if err := s.Validate(); err != nil {
		return theory.Set{}, false, err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return theory.Set{}, false, err
	}
	tag, err := p.pool.Exec(ctx, "INSERT INTO mantik_theory_sets(id,symbol,note_at,recorded_at,payload) VALUES($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING", s.ID, s.Symbol, s.NoteAt, s.RecordedAt, raw)
	if err != nil {
		return theory.Set{}, false, err
	}
	stored, err := p.TheorySet(ctx, s.ID)
	return stored, err == nil && tag.RowsAffected() == 1, err
}

// TheorySet reads one set with its evidence.
func (p *Postgres) TheorySet(ctx context.Context, id string) (theory.Set, error) {
	if err := theorySetKey(id); err != nil {
		return theory.Set{}, err
	}
	var raw []byte
	var s theory.Set
	if err := p.pool.QueryRow(ctx, "SELECT payload FROM mantik_theory_sets WHERE id=$1", id).Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return s, ErrTheorySetNotFound
	} else if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

// TheorySets lists sets without their evidence, latest note first.
func (p *Postgres) TheorySets(ctx context.Context, limit int) ([]theory.Summary, error) {
	if err := theorySetLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT payload - 'evidence' - 'summary' FROM mantik_theory_sets ORDER BY note_at DESC, id DESC LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (theory.Summary, error) {
		var raw []byte
		var s theory.Summary
		if err := row.Scan(&raw); err != nil {
			return s, err
		}
		return s, json.Unmarshal(raw, &s)
	})
	if out == nil {
		out = []theory.Summary{}
	}
	return out, err
}
