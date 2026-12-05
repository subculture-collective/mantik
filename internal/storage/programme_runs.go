package storage

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrProgrammeRunExists refuses a second run of a registered hypothesis.
	ErrProgrammeRunExists = errors.New("hypothesis already ran in its programme")
	// ErrProgrammeRunFinished refuses a second outcome for one run.
	ErrProgrammeRunFinished = errors.New("programme run already has an outcome")
	ErrProgrammeRunNotFound = errors.New("programme run not found")
	ErrInvalidProgrammeRun  = errors.New("invalid programme run")

	programmeName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	programmeDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	programmeStatus = regexp.MustCompile(`^[a-z_]{1,64}$`)
)

// ProgrammeRun is the single run of one registered programme hypothesis. It
// is claimed before the gate is declared; the outcome is written once.
type ProgrammeRun struct {
	Programme       string            `json:"programme"`
	Hypothesis      string            `json:"hypothesis"`
	RegistryVersion int               `json:"registry_version"`
	EntrySHA256     string            `json:"entry_sha256"`
	Window          string            `json:"window"`
	GateID          string            `json:"gate_id"`
	ClaimedAt       time.Time         `json:"claimed_at"`
	Outcome         *ProgrammeOutcome `json:"outcome,omitempty"`
}

// ProgrammeOutcome is the gate decision status, or "error" with the reason
// when the run or its evaluation did not finish.
type ProgrammeOutcome struct {
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
}

// ProgrammeRunStore claims, finishes and lists programme runs.
type ProgrammeRunStore interface {
	ClaimProgrammeRun(context.Context, ProgrammeRun) (ProgrammeRun, error)
	FinishProgrammeRun(context.Context, string, string, ProgrammeOutcome) (ProgrammeRun, error)
	ProgrammeRuns(context.Context, string) ([]ProgrammeRun, error)
}

func (r ProgrammeRun) check() (ProgrammeRun, error) {
	r.ClaimedAt = cashRateTime(r.ClaimedAt)
	if !programmeName.MatchString(r.Programme) || !programmeName.MatchString(r.Hypothesis) || !programmeName.MatchString(r.Window) || r.RegistryVersion < 1 || !programmeDigest.MatchString(r.EntrySHA256) || r.GateID == "" || len(r.GateID) > 128 || r.ClaimedAt.IsZero() || r.Outcome != nil {
		return r, ErrInvalidProgrammeRun
	}
	return r, nil
}

func (o ProgrammeOutcome) check(claimed time.Time) (ProgrammeOutcome, error) {
	o.FinishedAt = cashRateTime(o.FinishedAt)
	if !programmeStatus.MatchString(o.Status) || len(o.Error) > 4096 || o.FinishedAt.Before(claimed) {
		return o, ErrInvalidProgrammeRun
	}
	return o, nil
}

// ClaimProgrammeRun records that a hypothesis is about to run. A second claim
// for the same programme and hypothesis is refused, whatever its inputs.
func (m *Memory) ClaimProgrammeRun(ctx context.Context, r ProgrammeRun) (ProgrammeRun, error) {
	if err := ctx.Err(); err != nil {
		return ProgrammeRun{}, err
	}
	r, err := r.check()
	if err != nil {
		return ProgrammeRun{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.programmeRuns == nil {
		m.programmeRuns = map[string]ProgrammeRun{}
	}
	key := r.Programme + "/" + r.Hypothesis
	if _, ok := m.programmeRuns[key]; ok {
		return ProgrammeRun{}, ErrProgrammeRunExists
	}
	for _, old := range m.programmeRuns {
		if old.GateID == r.GateID {
			return ProgrammeRun{}, ErrProgrammeRunExists
		}
	}
	m.programmeRuns[key] = r
	return r, nil
}

// FinishProgrammeRun records a claimed run's outcome once.
func (m *Memory) FinishProgrammeRun(ctx context.Context, programme, hypothesis string, o ProgrammeOutcome) (ProgrammeRun, error) {
	if err := ctx.Err(); err != nil {
		return ProgrammeRun{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.programmeRuns[programme+"/"+hypothesis]
	if !ok {
		return ProgrammeRun{}, ErrProgrammeRunNotFound
	}
	if r.Outcome != nil {
		return ProgrammeRun{}, ErrProgrammeRunFinished
	}
	o, err := o.check(r.ClaimedAt)
	if err != nil {
		return ProgrammeRun{}, err
	}
	r.Outcome = &o
	m.programmeRuns[programme+"/"+hypothesis] = r
	return copyProgrammeRun(r), nil
}

// ProgrammeRuns lists a programme's runs by hypothesis name.
func (m *Memory) ProgrammeRuns(ctx context.Context, programme string) ([]ProgrammeRun, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ProgrammeRun{}
	for _, r := range m.programmeRuns {
		if r.Programme == programme {
			out = append(out, copyProgrammeRun(r))
		}
	}
	slices.SortFunc(out, func(a, b ProgrammeRun) int { return cmp.Compare(a.Hypothesis, b.Hypothesis) })
	return out, nil
}

func copyProgrammeRun(r ProgrammeRun) ProgrammeRun {
	if r.Outcome != nil {
		o := *r.Outcome
		r.Outcome = &o
	}
	return r
}

const programmeRunColumns = "programme,hypothesis,registry_version,entry_sha256,run_window,gate_id,claimed_at,outcome_status,outcome_error,finished_at"

func scanProgrammeRun(row pgx.Row) (ProgrammeRun, error) {
	var r ProgrammeRun
	var status, reason *string
	var finished *time.Time
	if err := row.Scan(&r.Programme, &r.Hypothesis, &r.RegistryVersion, &r.EntrySHA256, &r.Window, &r.GateID, &r.ClaimedAt, &status, &reason, &finished); err != nil {
		return r, err
	}
	r.ClaimedAt = r.ClaimedAt.UTC()
	if status != nil && finished != nil {
		r.Outcome = &ProgrammeOutcome{Status: *status, FinishedAt: finished.UTC()}
		if reason != nil {
			r.Outcome.Error = *reason
		}
	}
	return r, nil
}

// ClaimProgrammeRun records that a hypothesis is about to run. A second claim
// for the same programme and hypothesis is refused, whatever its inputs.
func (p *Postgres) ClaimProgrammeRun(ctx context.Context, r ProgrammeRun) (ProgrammeRun, error) {
	r, err := r.check()
	if err != nil {
		return ProgrammeRun{}, err
	}
	tag, err := p.pool.Exec(ctx, "INSERT INTO mantik_programme_runs(programme,hypothesis,registry_version,entry_sha256,run_window,gate_id,claimed_at) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING", r.Programme, r.Hypothesis, r.RegistryVersion, r.EntrySHA256, r.Window, r.GateID, r.ClaimedAt)
	if err != nil {
		return ProgrammeRun{}, err
	}
	if tag.RowsAffected() != 1 {
		return ProgrammeRun{}, ErrProgrammeRunExists
	}
	return r, nil
}

// FinishProgrammeRun records a claimed run's outcome once.
func (p *Postgres) FinishProgrammeRun(ctx context.Context, programme, hypothesis string, o ProgrammeOutcome) (ProgrammeRun, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return ProgrammeRun{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := scanProgrammeRun(tx.QueryRow(ctx, "SELECT "+programmeRunColumns+" FROM mantik_programme_runs WHERE programme=$1 AND hypothesis=$2 FOR UPDATE", programme, hypothesis))
	if errors.Is(err, pgx.ErrNoRows) {
		return ProgrammeRun{}, ErrProgrammeRunNotFound
	}
	if err != nil {
		return ProgrammeRun{}, err
	}
	if r.Outcome != nil {
		return ProgrammeRun{}, ErrProgrammeRunFinished
	}
	if o, err = o.check(r.ClaimedAt); err != nil {
		return ProgrammeRun{}, err
	}
	var reason *string
	if o.Error != "" {
		reason = &o.Error
	}
	if _, err = tx.Exec(ctx, "UPDATE mantik_programme_runs SET outcome_status=$3,outcome_error=$4,finished_at=$5 WHERE programme=$1 AND hypothesis=$2", programme, hypothesis, o.Status, reason, o.FinishedAt); err != nil {
		return ProgrammeRun{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProgrammeRun{}, err
	}
	r.Outcome = &o
	return r, nil
}

// ProgrammeRuns lists a programme's runs by hypothesis name.
func (p *Postgres) ProgrammeRuns(ctx context.Context, programme string) ([]ProgrammeRun, error) {
	rows, err := p.pool.Query(ctx, "SELECT "+programmeRunColumns+" FROM mantik_programme_runs WHERE programme=$1 ORDER BY hypothesis", programme)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProgrammeRun{}
	for rows.Next() {
		r, err := scanProgrammeRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
