package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
)

// ErrKalshiOutcomeTrial refuses an outcome or review that does not match a
// recorded Kalshi trial.
var ErrKalshiOutcomeTrial = errors.New("Kalshi outcome does not match a recorded trial")

// KalshiTrialOutcomeStore records Kalshi trial outcomes, the daily reviews of
// promoted Kalshi sleeves and the New York dates on which a book's cycle
// saved it (#413). Records never change: the first record of a trial's
// outcome, of a sleeve's review on a date, or of a cycle date stands, and
// sending another returns the stored one with false.
type KalshiTrialOutcomeStore interface {
	RecordKalshiTrialOutcome(context.Context, forwardtrial.KalshiOutcome) (forwardtrial.KalshiOutcome, bool, error)
	// KalshiTrialOutcomes lists every outcome, oldest first.
	KalshiTrialOutcomes(context.Context) ([]forwardtrial.KalshiOutcome, error)
	RecordKalshiSleeveReview(context.Context, forwardtrial.KalshiReview) (forwardtrial.KalshiReview, bool, error)
	// KalshiSleeveReviews lists a book's reviews by date, then sleeve; an
	// empty book lists every book's.
	KalshiSleeveReviews(context.Context, string) ([]forwardtrial.KalshiReview, error)
	// MarkKalshiCycleDay records that the book's cycle saved it on the New
	// York date day, first at at.
	MarkKalshiCycleDay(ctx context.Context, book, day string, at time.Time) error
	// KalshiCycleDays lists the book's cycle dates, oldest first.
	KalshiCycleDays(context.Context, string) ([]string, error)
}

var (
	_ KalshiTrialOutcomeStore = (*Memory)(nil)
	_ KalshiTrialOutcomeStore = (*Postgres)(nil)
)

func validCycleDay(day string) bool {
	d, err := time.Parse(time.DateOnly, day)
	return err == nil && d.Format(time.DateOnly) == day
}

func matchesKalshiTrial(o forwardtrial.KalshiOutcome, t forwardtrial.KalshiTrial) bool {
	return t.ID == o.TrialID && t.BookID == o.BookID && t.SleeveID == o.SleeveID && t.RecipeIdentity == o.RecipeIdentity && !o.At.Before(t.OutcomeDeadline)
}

func sortKalshiReviews(out []forwardtrial.KalshiReview) {
	slices.SortFunc(out, func(a, b forwardtrial.KalshiReview) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.BookID, b.BookID), cmp.Compare(a.SleeveID, b.SleeveID))
	})
}

// RecordKalshiTrialOutcome stores a trial's outcome once. See the interface.
func (m *Memory) RecordKalshiTrialOutcome(ctx context.Context, o forwardtrial.KalshiOutcome) (forwardtrial.KalshiOutcome, bool, error) {
	if err := ctx.Err(); err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	o = clone(o)
	if err := o.Validate(); err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.kalshiTrialOutcomes[o.TrialID]; ok {
		return clone(old), false, nil
	}
	if t, ok := m.kalshiForwardTrials[o.TrialID]; !ok || !matchesKalshiTrial(o, t) {
		return forwardtrial.KalshiOutcome{}, false, ErrKalshiOutcomeTrial
	}
	if m.kalshiTrialOutcomes == nil {
		m.kalshiTrialOutcomes = map[string]forwardtrial.KalshiOutcome{}
	}
	m.kalshiTrialOutcomes[o.TrialID] = o
	return clone(o), true, nil
}

// KalshiTrialOutcomes lists every outcome, oldest first.
func (m *Memory) KalshiTrialOutcomes(ctx context.Context) ([]forwardtrial.KalshiOutcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []forwardtrial.KalshiOutcome{}
	for _, o := range m.kalshiTrialOutcomes {
		out = append(out, clone(o))
	}
	slices.SortFunc(out, func(a, b forwardtrial.KalshiOutcome) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.TrialID, b.TrialID))
	})
	return out, nil
}

// RecordKalshiSleeveReview stores a sleeve's review for its date once.
func (m *Memory) RecordKalshiSleeveReview(ctx context.Context, r forwardtrial.KalshiReview) (forwardtrial.KalshiReview, bool, error) {
	if err := ctx.Err(); err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	r = clone(r)
	if err := r.Validate(); err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.kalshiSleeveReviews[r.ID]; ok && old.BookID == r.BookID {
		return clone(old), false, nil
	}
	if o, ok := m.kalshiTrialOutcomes[r.TrialID]; !ok || o.BookID != r.BookID || o.Status != forwardtrial.KalshiStatusPassed || forwardtrial.KalshiPromotedSleeveID(o.RecipeIdentity) != r.SleeveID {
		return forwardtrial.KalshiReview{}, false, ErrKalshiOutcomeTrial
	}
	if m.kalshiSleeveReviews == nil {
		m.kalshiSleeveReviews = map[string]forwardtrial.KalshiReview{}
	}
	m.kalshiSleeveReviews[r.ID] = r
	return clone(r), true, nil
}

// KalshiSleeveReviews lists a book's reviews, or every book's.
func (m *Memory) KalshiSleeveReviews(ctx context.Context, book string) ([]forwardtrial.KalshiReview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []forwardtrial.KalshiReview{}
	for _, r := range m.kalshiSleeveReviews {
		if book == "" || r.BookID == book {
			out = append(out, clone(r))
		}
	}
	sortKalshiReviews(out)
	return out, nil
}

// MarkKalshiCycleDay records a book's cycle date once.
func (m *Memory) MarkKalshiCycleDay(ctx context.Context, book, day string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validCycleDay(day) || at.IsZero() {
		return ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.kalshiPaperBooks[book]; !ok {
		return ErrKalshiBookNotFound
	}
	if m.kalshiCycleDays == nil {
		m.kalshiCycleDays = map[string]map[string]bool{}
	}
	if m.kalshiCycleDays[book] == nil {
		m.kalshiCycleDays[book] = map[string]bool{}
	}
	m.kalshiCycleDays[book][day] = true
	return nil
}

// KalshiCycleDays lists a book's cycle dates, oldest first.
func (m *Memory) KalshiCycleDays(ctx context.Context, book string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Sorted(maps.Keys(m.kalshiCycleDays[book]))
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// RecordKalshiTrialOutcome stores a trial's outcome once. See Memory.
func (p *Postgres) RecordKalshiTrialOutcome(ctx context.Context, o forwardtrial.KalshiOutcome) (forwardtrial.KalshiOutcome, bool, error) {
	if err := o.Validate(); err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	t, ok, err := kalshiForwardTrial(ctx, tx, o.TrialID)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	if !ok || !matchesKalshiTrial(o, t) {
		return forwardtrial.KalshiOutcome{}, false, ErrKalshiOutcomeTrial
	}
	tag, err := tx.Exec(ctx, `INSERT INTO mantik_kalshi_forward_trial_outcomes(trial_id,book_id,sleeve_id,status,concluded_at,payload) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (trial_id) DO NOTHING`,
		o.TrialID, o.BookID, o.SleeveID, o.Status, o.At, raw)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	var stored forwardtrial.KalshiOutcome
	if err = p.pool.QueryRow(ctx, `SELECT payload FROM mantik_kalshi_forward_trial_outcomes WHERE trial_id=$1`, o.TrialID).Scan(&raw); err != nil {
		return forwardtrial.KalshiOutcome{}, false, err
	}
	return stored, tag.RowsAffected() == 1, json.Unmarshal(raw, &stored)
}

// KalshiTrialOutcomes lists every outcome, oldest first.
func (p *Postgres) KalshiTrialOutcomes(ctx context.Context) ([]forwardtrial.KalshiOutcome, error) {
	rows, err := p.pool.Query(ctx, `SELECT payload FROM mantik_kalshi_forward_trial_outcomes ORDER BY concluded_at, trial_id`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.KalshiOutcome, error) {
		var raw []byte
		var o forwardtrial.KalshiOutcome
		if err := row.Scan(&raw); err != nil {
			return o, err
		}
		return o, json.Unmarshal(raw, &o)
	})
	if out == nil {
		out = []forwardtrial.KalshiOutcome{}
	}
	return out, err
}

// RecordKalshiSleeveReview stores a sleeve's review for its date once.
func (p *Postgres) RecordKalshiSleeveReview(ctx context.Context, r forwardtrial.KalshiReview) (forwardtrial.KalshiReview, bool, error) {
	if err := r.Validate(); err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	var promoted bool
	if err = p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mantik_kalshi_forward_trial_outcomes WHERE trial_id=$1 AND book_id=$2 AND status='passed' AND 'promoted-' || substr(payload->>'recipe_identity', 1, 16) = $3)`,
		r.TrialID, r.BookID, r.SleeveID).Scan(&promoted); err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	if !promoted {
		return forwardtrial.KalshiReview{}, false, ErrKalshiOutcomeTrial
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO mantik_kalshi_sleeve_reviews(id,book_id,sleeve_id,day,action,reviewed_at,payload) VALUES($1,$2,$3,$4::date,$5,$6,$7) ON CONFLICT DO NOTHING`,
		r.ID, r.BookID, r.SleeveID, r.Day, r.Action, r.At, raw)
	if err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	var stored forwardtrial.KalshiReview
	if err = p.pool.QueryRow(ctx, `SELECT payload FROM mantik_kalshi_sleeve_reviews WHERE book_id=$1 AND sleeve_id=$2 AND day=$3::date`, r.BookID, r.SleeveID, r.Day).Scan(&raw); err != nil {
		return forwardtrial.KalshiReview{}, false, err
	}
	return stored, tag.RowsAffected() == 1, json.Unmarshal(raw, &stored)
}

// KalshiSleeveReviews lists a book's reviews, or every book's.
func (p *Postgres) KalshiSleeveReviews(ctx context.Context, book string) ([]forwardtrial.KalshiReview, error) {
	rows, err := p.pool.Query(ctx, `SELECT payload FROM mantik_kalshi_sleeve_reviews WHERE $1 = '' OR book_id = $1 ORDER BY day, book_id, sleeve_id`, book)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (forwardtrial.KalshiReview, error) {
		var raw []byte
		var r forwardtrial.KalshiReview
		if err := row.Scan(&raw); err != nil {
			return r, err
		}
		return r, json.Unmarshal(raw, &r)
	})
	if out == nil {
		out = []forwardtrial.KalshiReview{}
	}
	return out, err
}

// MarkKalshiCycleDay records a book's cycle date once.
func (p *Postgres) MarkKalshiCycleDay(ctx context.Context, book, day string, at time.Time) error {
	if !validCycleDay(day) || at.IsZero() {
		return ErrInvalidKalshiRecord
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO mantik_kalshi_cycle_days(book_id,day,first_at) VALUES($1,$2::date,$3) ON CONFLICT DO NOTHING`, book, day, at.UTC())
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return ErrKalshiBookNotFound
	}
	return err
}

// KalshiCycleDays lists a book's cycle dates, oldest first.
func (p *Postgres) KalshiCycleDays(ctx context.Context, book string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD') FROM mantik_kalshi_cycle_days WHERE book_id=$1 ORDER BY day`, book)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if out == nil {
		out = []string{}
	}
	return out, err
}
