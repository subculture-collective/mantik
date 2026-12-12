package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// MaxForwardTrialRunListing bounds one listing of admission runs.
const MaxForwardTrialRunListing = 500

var (
	ErrForwardTrialRunNotFound = errors.New("forward trial run not found")
	// ErrForwardTrialConflict refuses a run that differs from the stored run of
	// the same ID, and a trial whose lead or strategy already has one.
	ErrForwardTrialConflict = errors.New("forward trial conflicts with a stored record")
	// ErrForwardTrialLead refuses a trial whose theory has no such lead.
	ErrForwardTrialLead = errors.New("forward trial needs a recorded lead")
)

// ForwardTrialStore records forward-trial admission runs and the trials they
// admitted, and reads the history check's leads. Records never change.
type ForwardTrialStore interface {
	// TheoryLeads lists every lead with the kept theory it checked, oldest
	// check first.
	TheoryLeads(context.Context) ([]forwardtrial.Lead, error)
	// RecordForwardTrialRun stores a run with the trials it admitted, all or
	// nothing. Sending a stored run again changes nothing and returns it. It
	// reports whether this call stored it.
	RecordForwardTrialRun(context.Context, forwardtrial.Run, []forwardtrial.Trial) (forwardtrial.Run, bool, error)
	ForwardTrialRun(context.Context, string) (forwardtrial.Run, error)
	// ForwardTrialRuns lists runs, the latest first.
	ForwardTrialRuns(context.Context, int) ([]forwardtrial.Run, error)
	// LastForwardTrialDecisions lists each lead's latest recorded decision.
	LastForwardTrialDecisions(context.Context) ([]forwardtrial.Decision, error)
	// ForwardTrials lists every trial, oldest admission first.
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	// ForwardTrialOutcomes lists every trial's concluded assessment, oldest
	// first. AssessForward writes each with the book's qualification event.
	ForwardTrialOutcomes(context.Context) ([]forwardtrial.Outcome, error)
}

// forwardTrialWrite validates a run and its trials together.
func forwardTrialWrite(r forwardtrial.Run, trials []forwardtrial.Trial) error {
	if err := r.Validate(); err != nil {
		return err
	}
	admitted := map[string]bool{}
	for _, d := range r.Decisions {
		if d.Status == forwardtrial.Admitted {
			admitted[d.TrialID] = true
		}
	}
	if len(admitted) != len(trials) {
		return forwardtrial.ErrInvalid
	}
	for _, t := range trials {
		if err := t.Validate(); err != nil {
			return err
		}
		if !admitted[t.ID] || t.RunID != r.ID || t.BookID != r.BookID || !t.WindowStart.Equal(r.WindowStart) || !t.AdmittedAt.Equal(r.At) {
			return forwardtrial.ErrInvalid
		}
	}
	return nil
}

func forwardTrialLimit(limit int) error {
	if limit < 1 || limit > MaxForwardTrialRunListing {
		return forwardtrial.ErrInvalid
	}
	return nil
}

func newestRun(a, b forwardtrial.Run) int {
	return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID))
}

func oldestTrial(a, b forwardtrial.Trial) int {
	return cmp.Or(a.AdmittedAt.Compare(b.AdmittedAt), cmp.Compare(a.ID, b.ID))
}

// TheoryLeads lists every lead with the kept theory it checked.
func (m *Memory) TheoryLeads(ctx context.Context) ([]forwardtrial.Lead, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []forwardtrial.Lead{}
	for _, have := range m.theoryChecks {
		for _, c := range have {
			set, ok := m.theorySets[c.SetID]
			if c.Status != theory.Lead || !ok || c.Number > len(set.Theories) {
				continue
			}
			out = append(out, clone(forwardtrial.Lead{Check: c, Theory: set.Theories[c.Number-1]}))
		}
	}
	slices.SortFunc(out, func(a, b forwardtrial.Lead) int {
		return cmp.Or(a.Check.CheckedAt.Compare(b.Check.CheckedAt), cmp.Compare(a.Check.SetID, b.Check.SetID), cmp.Compare(a.Check.Number, b.Check.Number))
	})
	return out, nil
}

// RecordForwardTrialRun stores a run and its trials together.
func (m *Memory) RecordForwardTrialRun(ctx context.Context, r forwardtrial.Run, trials []forwardtrial.Trial) (forwardtrial.Run, bool, error) {
	if err := ctx.Err(); err != nil {
		return forwardtrial.Run{}, false, err
	}
	r, trials = clone(r), clone(trials)
	if err := forwardTrialWrite(r, trials); err != nil {
		return forwardtrial.Run{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.forwardTrialRuns[r.ID]; ok {
		if !sameGate(old, r) {
			return clone(old), false, ErrForwardTrialConflict
		}
		return clone(old), false, nil
	}
	for _, t := range trials {
		lead := false
		for _, c := range m.theoryChecks[t.SetID+"/"+strconv.Itoa(t.Number)] {
			lead = lead || c.Status == theory.Lead && c.Attempt == t.Attempt && c.StrategyID == t.StrategyID
		}
		if !lead {
			return forwardtrial.Run{}, false, ErrForwardTrialLead
		}
		for _, old := range m.forwardTrials {
			if old.ID == t.ID || old.StrategyID == t.StrategyID || old.SetID == t.SetID && old.Number == t.Number {
				return forwardtrial.Run{}, false, ErrForwardTrialConflict
			}
		}
	}
	if m.forwardTrialRuns == nil {
		m.forwardTrialRuns, m.forwardTrials = map[string]forwardtrial.Run{}, map[string]forwardtrial.Trial{}
	}
	m.forwardTrialRuns[r.ID] = r
	for _, t := range trials {
		m.forwardTrials[t.ID] = t
	}
	return clone(r), true, nil
}

// ForwardTrialRun reads one run.
func (m *Memory) ForwardTrialRun(ctx context.Context, id string) (forwardtrial.Run, error) {
	if err := ctx.Err(); err != nil {
		return forwardtrial.Run{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.forwardTrialRuns[id]
	if !ok {
		return r, ErrForwardTrialRunNotFound
	}
	return clone(r), nil
}

// ForwardTrialRuns lists runs, the latest first.
func (m *Memory) ForwardTrialRuns(ctx context.Context, limit int) ([]forwardtrial.Run, error) {
	if err := cmp.Or(ctx.Err(), forwardTrialLimit(limit)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []forwardtrial.Run{}
	for _, r := range m.forwardTrialRuns {
		out = append(out, clone(r))
	}
	slices.SortFunc(out, newestRun)
	return out[:min(len(out), limit)], nil
}

// LastForwardTrialDecisions lists each lead's latest recorded decision.
func (m *Memory) LastForwardTrialDecisions(ctx context.Context) ([]forwardtrial.Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	runs := []forwardtrial.Run{}
	for _, r := range m.forwardTrialRuns {
		runs = append(runs, clone(r))
	}
	m.mu.Unlock()
	out := []forwardtrial.Decision{}
	for _, d := range forwardtrial.LastDecisions(runs) {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b forwardtrial.Decision) int {
		return cmp.Or(cmp.Compare(a.SetID, b.SetID), cmp.Compare(a.Number, b.Number))
	})
	return out, nil
}

// ForwardTrials lists every trial, oldest admission first.
func (m *Memory) ForwardTrials(ctx context.Context) ([]forwardtrial.Trial, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forwardTrialList(), nil
}

// forwardTrialList is every trial, oldest admission first. The caller holds m.mu.
func (m *Memory) forwardTrialList() []forwardtrial.Trial {
	out := []forwardtrial.Trial{}
	for _, t := range m.forwardTrials {
		out = append(out, clone(t))
	}
	slices.SortFunc(out, oldestTrial)
	return out
}

// recordForwardTrialOutcomeLocked keeps a trial's concluded assessment. The
// caller holds m.mu and has just retained the book's qualification event.
func (m *Memory) recordForwardTrialOutcomeLocked(t *forwardtrial.Trial, a forward.Assessment) error {
	if a.Policy != forward.AssessmentPolicyForwardOnly {
		return nil
	}
	if t == nil {
		return forwardtrial.ErrInvalid
	}
	o, err := forwardtrial.NewOutcome(*t, a)
	if err != nil {
		return err
	}
	if _, ok := m.forwardTrialOutcomes[t.ID]; ok {
		return ErrForwardTrialConflict
	}
	if m.forwardTrialOutcomes == nil {
		m.forwardTrialOutcomes = map[string]forwardtrial.Outcome{}
	}
	m.forwardTrialOutcomes[t.ID] = o
	return nil
}

func oldestOutcome(a, b forwardtrial.Outcome) int {
	return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.TrialID, b.TrialID))
}

// ForwardTrialOutcomes lists every trial's concluded assessment, oldest first.
func (m *Memory) ForwardTrialOutcomes(ctx context.Context) ([]forwardtrial.Outcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []forwardtrial.Outcome{}
	for _, o := range m.forwardTrialOutcomes {
		out = append(out, clone(o))
	}
	slices.SortFunc(out, oldestOutcome)
	return out, nil
}

// TheoryLeads lists every lead with the kept theory it checked.
func (p *Postgres) TheoryLeads(ctx context.Context) ([]forwardtrial.Lead, error) {
	rows, err := p.pool.Query(ctx, `SELECT c.payload, t FROM mantik_theory_checks c JOIN mantik_theory_sets s ON s.id=c.set_id,
		jsonb_array_elements(s.payload->'theories') t
		WHERE c.status='lead' AND (t->>'number')::int=c.number
		ORDER BY c.checked_at, c.set_id, c.number`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.Lead, error) {
		var check, th []byte
		var l forwardtrial.Lead
		if err := row.Scan(&check, &th); err != nil {
			return l, err
		}
		return l, errors.Join(json.Unmarshal(check, &l.Check), json.Unmarshal(th, &l.Theory))
	})
	if out == nil {
		out = []forwardtrial.Lead{}
	}
	return out, err
}

// RecordForwardTrialRun stores a run and its trials together. See Memory.
func (p *Postgres) RecordForwardTrialRun(ctx context.Context, r forwardtrial.Run, trials []forwardtrial.Trial) (forwardtrial.Run, bool, error) {
	if err := forwardTrialWrite(r, trials); err != nil {
		return forwardtrial.Run{}, false, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	tag, err := tx.Exec(ctx, `INSERT INTO mantik_forward_trial_runs(id,book_id,run_at,payload) VALUES($1,$2,$3,$4) ON CONFLICT (id) DO NOTHING`, r.ID, r.BookID, r.At, raw)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	if tag.RowsAffected() == 0 {
		_ = tx.Rollback(ctx)
		old, err := p.ForwardTrialRun(ctx, r.ID)
		if err == nil && !sameGate(old, r) {
			err = ErrForwardTrialConflict
		}
		return old, false, err
	}
	for _, t := range trials {
		body, err := json.Marshal(t)
		if err != nil {
			return forwardtrial.Run{}, false, err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO mantik_forward_trials(id,run_id,book_id,set_id,number,attempt,strategy_id,admitted_at,payload)
			SELECT $1::text,$2::text,$3::text,$4::text,$5::int,$6::int,$7::text,$8::timestamptz,$9::jsonb
			WHERE EXISTS (SELECT 1 FROM mantik_theory_checks WHERE set_id=$4 AND number=$5 AND attempt=$6 AND status='lead' AND payload->>'strategy_id'=$7)`,
			t.ID, t.RunID, t.BookID, t.SetID, t.Number, t.Attempt, t.StrategyID, t.AdmittedAt, body)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return forwardtrial.Run{}, false, ErrForwardTrialConflict
		}
		if err != nil {
			return forwardtrial.Run{}, false, err
		}
		if tag.RowsAffected() != 1 {
			return forwardtrial.Run{}, false, ErrForwardTrialLead
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return forwardtrial.Run{}, false, err
	}
	stored, err := p.ForwardTrialRun(ctx, r.ID)
	return stored, err == nil, err
}

func readForwardTrialRun(row pgx.Row) (forwardtrial.Run, error) {
	var raw []byte
	var r forwardtrial.Run
	if err := row.Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return r, ErrForwardTrialRunNotFound
	} else if err != nil {
		return r, err
	}
	return r, json.Unmarshal(raw, &r)
}

// ForwardTrialRun reads one run.
func (p *Postgres) ForwardTrialRun(ctx context.Context, id string) (forwardtrial.Run, error) {
	return readForwardTrialRun(p.pool.QueryRow(ctx, "SELECT payload FROM mantik_forward_trial_runs WHERE id=$1", id))
}

// ForwardTrialRuns lists runs, the latest first.
func (p *Postgres) ForwardTrialRuns(ctx context.Context, limit int) ([]forwardtrial.Run, error) {
	if err := forwardTrialLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT payload FROM mantik_forward_trial_runs ORDER BY run_at DESC, id DESC LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.Run, error) { return readForwardTrialRun(row) })
	if out == nil {
		out = []forwardtrial.Run{}
	}
	return out, err
}

// LastForwardTrialDecisions lists each lead's latest recorded decision.
func (p *Postgres) LastForwardTrialDecisions(ctx context.Context) ([]forwardtrial.Decision, error) {
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT ON (d->>'set_id', (d->>'number')::int) d
		FROM mantik_forward_trial_runs r, jsonb_array_elements(r.payload->'decisions') d
		ORDER BY d->>'set_id', (d->>'number')::int, r.run_at DESC, r.id DESC`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.Decision, error) {
		var raw []byte
		var d forwardtrial.Decision
		if err := row.Scan(&raw); err != nil {
			return d, err
		}
		return d, json.Unmarshal(raw, &d)
	})
	if out == nil {
		out = []forwardtrial.Decision{}
	}
	return out, err
}

// ForwardTrials lists every trial, oldest admission first.
func (p *Postgres) ForwardTrials(ctx context.Context) ([]forwardtrial.Trial, error) {
	return loadForwardTrials(ctx, p.pool)
}

// loadForwardTrials reads every trial inside q, oldest admission first.
func loadForwardTrials(ctx context.Context, q cappedQuery) ([]forwardtrial.Trial, error) {
	rows, err := q.Query(ctx, "SELECT payload FROM mantik_forward_trials ORDER BY admitted_at, id")
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.Trial, error) {
		var raw []byte
		var t forwardtrial.Trial
		if err := row.Scan(&raw); err != nil {
			return t, err
		}
		return t, json.Unmarshal(raw, &t)
	})
	if out == nil {
		out = []forwardtrial.Trial{}
	}
	return out, err
}

// insertForwardTrialOutcome writes a trial's concluded assessment inside the
// transaction that retains its qualification event.
func insertForwardTrialOutcome(ctx context.Context, tx pgx.Tx, t *forwardtrial.Trial, a forward.Assessment) error {
	if a.Policy != forward.AssessmentPolicyForwardOnly {
		return nil
	}
	if t == nil {
		return forwardtrial.ErrInvalid
	}
	o, err := forwardtrial.NewOutcome(*t, a)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO mantik_forward_trial_outcomes(trial_id,plan_id,book_id,set_id,number,attempt,strategy_id,status,concluded_at,payload)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, o.TrialID, o.PlanID, o.BookID, o.SetID, o.Number, o.Attempt, o.StrategyID, o.Status, o.At, raw)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrForwardTrialConflict
	}
	return err
}

// ForwardTrialOutcomes lists every trial's concluded assessment, oldest first.
func (p *Postgres) ForwardTrialOutcomes(ctx context.Context) ([]forwardtrial.Outcome, error) {
	rows, err := p.pool.Query(ctx, "SELECT payload FROM mantik_forward_trial_outcomes ORDER BY concluded_at, trial_id")
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.Outcome, error) {
		var raw []byte
		var o forwardtrial.Outcome
		if err := row.Scan(&raw); err != nil {
			return o, err
		}
		return o, json.Unmarshal(raw, &o)
	})
	if out == nil {
		out = []forwardtrial.Outcome{}
	}
	return out, err
}

var (
	_ ForwardTrialStore = (*Memory)(nil)
	_ ForwardTrialStore = (*Postgres)(nil)
)
