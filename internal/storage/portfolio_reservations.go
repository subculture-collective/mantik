package storage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"github.com/jackc/pgx/v5"
)

// ErrPortfolioReservationConflict means a reservation would change a
// portfolio binding or claim a native book already bound to another portfolio.
var ErrPortfolioReservationConflict = errors.New("portfolio reservation binding conflicts")

// PortfolioBooks is the detached native state fenced with a reservation
// callback. It supplies no write, order, or broker authority.
type PortfolioBooks struct {
	Stock        account.CappedState
	Kalshi       KalshiBookLog
	StockTrials  []forwardtrial.Trial
	KalshiTrials []forwardtrial.KalshiTrial
}

// ReservationWriter evaluates retained reservation history under the
// portfolio and native-book locks. It must not perform I/O.
type ReservationWriter func([]portfolio.Record, PortfolioBooks) (portfolio.Record, error)

// ReservationStore serializes one portfolio's claim journal. Passing a nil
// writer reads the journal without loading any native books.
type ReservationStore interface {
	PortfolioReservations(context.Context, string, string, string, ReservationWriter) ([]portfolio.Record, error)
}

type portfolioReservationHistory struct {
	StockBookID, KalshiBookID string
	Records                   []portfolio.Record
}

func reservationHistory(records []portfolio.Record) []portfolio.Record { return slices.Clone(records) }

func checkReservationBinding(history portfolioReservationHistory, stock, kalshi string) error {
	if stock == "" || kalshi == "" || stock == kalshi {
		return ErrPortfolioReservationConflict
	}
	if len(history.Records) != 0 && (history.StockBookID != stock || history.KalshiBookID != kalshi) {
		return ErrPortfolioReservationConflict
	}
	return nil
}

func (m *Memory) PortfolioReservations(ctx context.Context, portfolioID, stockID, kalshiID string, write ReservationWriter) ([]portfolio.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	history := m.portfolioReservations[portfolioID]
	if write == nil {
		return reservationHistory(history.Records), nil
	}
	if portfolioID == "" {
		return nil, ErrPortfolioReservationConflict
	}
	if err := checkReservationBinding(history, stockID, kalshiID); err != nil {
		return nil, err
	}
	if len(history.Records) == 0 {
		for id, other := range m.portfolioReservations {
			if id != portfolioID && (other.StockBookID == stockID || other.KalshiBookID == kalshiID) {
				return nil, ErrPortfolioReservationConflict
			}
		}
	}
	stock, ok := m.cappedBooks[stockID]
	if !ok {
		return nil, account.ErrBookNotFound
	}
	books := PortfolioBooks{StockTrials: m.forwardTrialList(), KalshiTrials: m.kalshiForwardTrialList()}
	var err error
	books.Stock, err = copyCapped(stock)
	if err != nil {
		return nil, err
	}
	books.Kalshi, err = m.kalshiLogLocked(kalshiID)
	if err != nil {
		return nil, err
	}
	record, err := write(reservationHistory(history.Records), books)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if record == (portfolio.Record{}) {
		return reservationHistory(history.Records), nil
	}
	if len(history.Records) == 0 {
		history.StockBookID, history.KalshiBookID = stockID, kalshiID
	}
	history.Records = append(history.Records, record)
	if m.portfolioReservations == nil {
		m.portfolioReservations = map[string]portfolioReservationHistory{}
	}
	m.portfolioReservations[portfolioID] = history
	return reservationHistory(history.Records), nil
}

func readPortfolioReservations(ctx context.Context, q cappedQuery, portfolioID string) (portfolioReservationHistory, error) {
	rows, err := q.Query(ctx, `SELECT seq,stock_book_id,kalshi_book_id,record FROM mantik_portfolio_reservations WHERE portfolio_id=$1 ORDER BY seq`, portfolioID)
	if err != nil {
		return portfolioReservationHistory{}, err
	}
	defer rows.Close()
	history := portfolioReservationHistory{Records: []portfolio.Record{}}
	for rows.Next() {
		var sequence int
		var stock, kalshi string
		var raw []byte
		var record portfolio.Record
		if err := rows.Scan(&sequence, &stock, &kalshi, &raw); err != nil {
			return portfolioReservationHistory{}, err
		}
		if sequence != len(history.Records) || stock == "" || kalshi == "" || stock == kalshi ||
			len(history.Records) > 0 && (history.StockBookID != stock || history.KalshiBookID != kalshi) ||
			json.Unmarshal(raw, &record) != nil {
			return portfolioReservationHistory{}, ErrPortfolioReservationConflict
		}
		if len(history.Records) == 0 {
			history.StockBookID, history.KalshiBookID = stock, kalshi
		}
		history.Records = append(history.Records, record)
	}
	if err := rows.Err(); err != nil {
		return portfolioReservationHistory{}, err
	}
	return history, nil
}

// PortfolioReservations locks the portfolio and both native books before
// exposing their state to a writer. The first append binds the books forever.
func (p *Postgres) PortfolioReservations(ctx context.Context, portfolioID, stockID, kalshiID string, write ReservationWriter) ([]portfolio.Record, error) {
	if write == nil {
		history, err := readPortfolioReservations(ctx, p.pool, portfolioID)
		return reservationHistory(history.Records), err
	}
	if portfolioID == "" {
		return nil, ErrPortfolioReservationConflict
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, portfolioID); err != nil {
		return nil, err
	}
	history, err := readPortfolioReservations(ctx, tx, portfolioID)
	if err != nil {
		return nil, err
	}
	if err = checkReservationBinding(history, stockID, kalshiID); err != nil {
		return nil, err
	}
	var locked string
	err = tx.QueryRow(ctx, `SELECT id FROM mantik_capped_books WHERE id=$1 FOR UPDATE`, stockID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, account.ErrBookNotFound
	}
	if err != nil {
		return nil, err
	}
	books := PortfolioBooks{}
	books.Stock, err = p.loadCapped(ctx, tx, locked)
	if err == nil {
		books.Kalshi, err = readKalshiLog(ctx, tx, kalshiID, true)
	}
	if err == nil {
		books.StockTrials, err = loadForwardTrials(ctx, tx)
	}
	if err == nil {
		books.KalshiTrials, err = loadKalshiForwardTrials(ctx, tx)
	}
	if err != nil {
		return nil, err
	}
	if len(history.Records) == 0 {
		var claimed bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mantik_portfolio_reservations WHERE seq=0 AND portfolio_id<>$1 AND (stock_book_id=$2 OR kalshi_book_id=$3))`, portfolioID, stockID, kalshiID).Scan(&claimed)
		if err != nil {
			return nil, err
		}
		if claimed {
			return nil, ErrPortfolioReservationConflict
		}
	}
	record, err := write(reservationHistory(history.Records), books)
	if err != nil {
		return nil, err
	}
	if record == (portfolio.Record{}) {
		return reservationHistory(history.Records), tx.Commit(ctx)
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO mantik_portfolio_reservations(portfolio_id,seq,stock_book_id,kalshi_book_id,record) VALUES($1,$2,$3,$4,$5)`, portfolioID, len(history.Records), stockID, kalshiID, raw); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	history.Records = append(history.Records, record)
	return reservationHistory(history.Records), nil
}
