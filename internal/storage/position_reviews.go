package storage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"github.com/jackc/pgx/v5"
)

// PositionBook is the detached owner snapshot fenced for this review.
type PositionBook struct {
	Stock  account.CappedState
	Kalshi KalshiBookLog
}

// PositionReviewer runs under the native book lock. It must not perform I/O.
type PositionReviewer func(positionreview.History, PositionBook) (positionreview.Record, error)

// PositionReviews retains the reviews and outstanding requests for restart.
// Pass a nil reviewer to inspect the retained history without advancing it.
type PositionReviews interface {
	ReviewPosition(context.Context, positionreview.Binding, int, PositionReviewer) (positionreview.History, error)
	PositionBindings(context.Context) ([]positionreview.Binding, error)
}

// PositionBindings discovers finalized proposals after a restart.
func (m *Memory) PositionBindings(ctx context.Context) ([]positionreview.Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]positionreview.Binding, 0, len(m.positionReviews))
	for _, raw := range m.positionReviews {
		var root struct{ Binding positionreview.Binding }
		if err := json.Unmarshal(raw, &root); err != nil {
			return nil, err
		}
		out = append(out, root.Binding)
	}
	slices.SortFunc(out, func(a, b positionreview.Binding) int { return strings.Compare(a.ID(), b.ID()) })
	return out, ctx.Err()
}

// PositionBindings discovers finalized proposals after a restart.
func (p *Postgres) PositionBindings(ctx context.Context) ([]positionreview.Binding, error) {
	rows, err := p.pool.Query(ctx, "SELECT binding FROM mantik_position_reviews WHERE seq=0 ORDER BY position_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[positionreview.Binding])
}

func checkPosition(h positionreview.History, b positionreview.Binding, version int) error {
	if len(h.Records) != version || h.Binding != b {
		return positionreview.ErrHistory
	}
	return nil
}

// ReviewPosition serializes one new review with the underlying book.
func (m *Memory) ReviewPosition(ctx context.Context, b positionreview.Binding, version int, review PositionReviewer) (positionreview.History, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var empty positionreview.History
	h := positionreview.History{Binding: b}
	if raw := m.positionReviews[b.ID()]; raw != nil {
		if err := json.Unmarshal(raw, &h); err != nil {
			return empty, err
		}
	}
	if review == nil {
		return h, ctx.Err()
	}
	if err := checkPosition(h, b, version); err != nil {
		return empty, err
	}
	var book PositionBook
	var err error
	if b.Plan.Market.Venue == "stock" {
		s, ok := m.cappedBooks[b.Book]
		if !ok {
			return empty, account.ErrBookNotFound
		}
		book.Stock, err = copyCapped(s)
	} else {
		book.Kalshi, err = m.kalshiLogLocked(b.Book)
	}
	if err != nil {
		return empty, err
	}
	r, err := review(h, book)
	if err != nil {
		return empty, err
	}
	h.Records = append(h.Records, r)
	raw, err := json.Marshal(h)
	if err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if m.positionReviews == nil {
		m.positionReviews = map[string][]byte{}
	}
	m.positionReviews[b.ID()] = raw
	return h, nil
}

// ReviewPosition locks the same row as native order/fill writers and commits
// the review and its safety request in one append.
func (p *Postgres) ReviewPosition(ctx context.Context, b positionreview.Binding, version int, review PositionReviewer) (positionreview.History, error) {
	var empty positionreview.History
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var book PositionBook
	if review != nil {
		if b.Plan.Market.Venue == "stock" {
			var id string
			err = tx.QueryRow(ctx, "SELECT id FROM mantik_capped_books WHERE id=$1 FOR UPDATE", b.Book).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return empty, account.ErrBookNotFound
			}
			if err == nil {
				book.Stock, err = p.loadCapped(ctx, tx, id)
			}
		} else {
			book.Kalshi, err = readKalshiLog(ctx, tx, b.Book, true)
		}
		if err != nil {
			return empty, err
		}
	}
	rows, err := tx.Query(ctx, "SELECT seq,binding,review FROM mantik_position_reviews WHERE position_id=$1 ORDER BY seq", b.ID())
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	h := positionreview.History{Binding: b}
	for rows.Next() {
		var seq int
		var raw []byte
		var r positionreview.Record
		if err := rows.Scan(&seq, &raw, &r); err != nil {
			return empty, err
		}
		if seq != len(h.Records) {
			return empty, positionreview.ErrHistory
		}
		if seq == 0 {
			if err := json.Unmarshal(raw, &h.Binding); err != nil {
				return empty, err
			}
		}
		h.Records = append(h.Records, r)
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}
	if review == nil {
		return h, nil
	}
	if err := checkPosition(h, b, version); err != nil {
		return empty, err
	}
	r, err := review(h, book)
	if err != nil {
		return empty, err
	}
	var binding *positionreview.Binding
	if version == 0 {
		binding = &b
	}
	if _, err := tx.Exec(ctx, "INSERT INTO mantik_position_reviews(position_id,seq,binding,review) VALUES ($1,$2,$3,$4)", b.ID(), version, binding, r); err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return empty, err
	}
	h.Records = append(h.Records, r)
	return h, nil
}
