package storage

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
)

// PortfolioReviewRow is a receipt with a deadline, or a completed review
// without one. Preserve the exact JSON bytes and nanosecond expiry boundary.
type PortfolioReviewRow struct {
	Seq             int64
	Key             string
	AtNS, ExpiresNS int64
	Payload         []byte
}

// PortfolioReviews reads one immutable key, or the last completed review
// and inputs still pending at that cut. Append compares the next sequence.
type PortfolioReviews interface {
	PortfolioReviewRows(context.Context, string, string) ([]PortfolioReviewRow, error)
	AppendPortfolioReview(context.Context, string, PortfolioReviewRow) error
}

var ErrPortfolioReviewConflict = errors.New("portfolio review changed or key already retained")

func (m *Memory) PortfolioReviewRows(ctx context.Context, id, key string) ([]PortfolioReviewRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.portfolioReviews[id]
	var last PortfolioReviewRow
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].ExpiresNS == 0 {
			last = rows[i]
			break
		}
	}
	var out []PortfolioReviewRow
	for _, r := range rows {
		if r.Key == key || key == "" && (r.Seq >= last.Seq || r.ExpiresNS > last.AtNS) {
			r.Payload = slices.Clone(r.Payload)
			out = append(out, r)
		}
	}
	return out, ctx.Err()
}

func (m *Memory) AppendPortfolioReview(ctx context.Context, id string, r PortfolioReviewRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	rows := m.portfolioReviews[id]
	if r.Seq != int64(len(rows))+1 || slices.ContainsFunc(rows, func(old PortfolioReviewRow) bool { return old.Key == r.Key }) {
		return ErrPortfolioReviewConflict
	}
	if m.portfolioReviews == nil {
		m.portfolioReviews = map[string][]PortfolioReviewRow{}
	}
	r.Payload = slices.Clone(r.Payload)
	m.portfolioReviews[id] = append(rows, r)
	return nil
}

func (p *Postgres) PortfolioReviewRows(ctx context.Context, id, key string) ([]PortfolioReviewRow, error) {
	rows, err := p.pool.Query(ctx, `WITH last_review AS (
  SELECT seq,at_ns FROM mantik_portfolio_reviews WHERE portfolio_id=$1 AND expires_ns IS NULL ORDER BY seq DESC LIMIT 1
 )
 SELECT r.seq,r.key,r.at_ns,coalesce(r.expires_ns,0),r.payload
 FROM mantik_portfolio_reviews r LEFT JOIN last_review l ON true
 WHERE r.portfolio_id=$1 AND (r.key=$2 OR ($2='' AND
 (l.seq IS NULL OR r.seq>=l.seq OR r.expires_ns>l.at_ns))) ORDER BY r.seq`, id, key)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PortfolioReviewRow])
}

func (p *Postgres) AppendPortfolioReview(ctx context.Context, id string, r PortfolioReviewRow) error {
	tag, err := p.pool.Exec(ctx, `INSERT INTO mantik_portfolio_reviews(portfolio_id,seq,key,at_ns,expires_ns,payload)
 SELECT $1,$2,$3,$4,nullif($5::bigint,0),$6
 WHERE $2::bigint = (SELECT coalesce(max(seq),0)+1 FROM mantik_portfolio_reviews WHERE portfolio_id=$1)
 ON CONFLICT DO NOTHING`, id, r.Seq, r.Key, r.AtNS, r.ExpiresNS, r.Payload)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrPortfolioReviewConflict
	}
	return err
}
