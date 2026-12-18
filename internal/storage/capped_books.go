package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"github.com/jackc/pgx/v5"
)

// CappedBookStore is the durable command boundary used by the paper adapter.
// Commands are validated and serialized before publication; no mutable balance
// or broker buying-power field can be written by a strategy.
type CappedBookStore interface {
	CreateCappedBook(context.Context, account.CappedConfig) (account.CappedState, error)
	CappedBook(context.Context, string) (account.CappedState, error)
	ApplyCappedBook(context.Context, string, int64, account.BookCommand) (account.CappedState, error)
}

func copyCapped(s account.CappedState) (account.CappedState, error) {
	raw, e := json.Marshal(s)
	if e != nil {
		return account.CappedState{}, e
	}
	var out account.CappedState
	e = json.Unmarshal(raw, &out)
	return out, e
}

// CreateCappedBook creates one immutable configuration per broker paper account.
// A shared account-balance child is the sole exception. It has one explicitly
// eligible parent ledger and cannot turn that parent into a general account pool.
func (m *Memory) CreateCappedBook(ctx context.Context, c account.CappedConfig) (account.CappedState, error) {
	if e := ctx.Err(); e != nil {
		return account.CappedState{}, e
	}
	s, e := account.NewCappedState(c)
	c = s.Config
	if e != nil {
		return account.CappedState{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.cappedBooks[c.ID]; ok {
		if !reflect.DeepEqual(old.Config, c) {
			return account.CappedState{}, account.ErrBookConflict
		}
		return copyCapped(old)
	}
	if c.SharedParent != "" {
		parent, ok := m.cappedBooks[c.SharedParent]
		if !ok || !sharedParentEligible(parent.Config, c) || memoryStockTrial(m, parent.Config.ID) {
			return account.CappedState{}, account.ErrBookConflict
		}
	}
	for _, v := range m.cappedBooks {
		if v.Config.BrokerAccountID != c.BrokerAccountID {
			continue
		}
		if c.SharedParent == "" || v.Config.ID != c.SharedParent {
			return account.CappedState{}, account.ErrBookConflict
		}
	}
	if m.cappedBooks == nil {
		m.cappedBooks = map[string]account.CappedState{}
	}
	m.cappedBooks[c.ID] = s
	return copyCapped(s)
}

func sharedParentEligible(parent, child account.CappedConfig) bool {
	return parent.ID == child.SharedParent && parent.SharedParent == "" && parent.BrokerAccountID == child.BrokerAccountID &&
		parent.Type == account.Cash && (parent.FundingMode == "" || parent.FundingMode == account.SyntheticSchedule)
}

func memoryStockTrial(m *Memory, book string) bool {
	for _, trial := range m.forwardTrials {
		if trial.BookID == book {
			return true
		}
	}
	return false
}

func sharedBookSiblings(states map[string]account.CappedState, id string) []account.CappedState {
	current, ok := states[id]
	if !ok {
		return nil
	}
	ids := map[string]bool{id: true}
	if current.Config.SharedParent != "" {
		ids[current.Config.SharedParent] = true
	}
	for otherID, other := range states {
		if other.Config.SharedParent == current.Config.ID {
			ids[otherID] = true
		}
	}
	out := make([]account.CappedState, 0, len(ids))
	for otherID := range ids {
		if state, ok := states[otherID]; ok {
			out = append(out, state)
		}
	}
	return out
}

// sharedReservationConflict keeps two logical books on one broker account from
// opening the same symbol. The parent keeps its existing holdings. A covered
// reduction is deliberately permitted, while every new buy stays with one book.
func sharedReservationConflict(states []account.CappedState, current string, c account.BookCommand) error {
	if !openingReservation(c) {
		return nil
	}
	for _, state := range states {
		if state.Config.ID == current {
			continue
		}
		for _, event := range state.Events {
			if (event.Kind == "reserve" || event.Kind == "portfolio_reserve") && event.Order != nil {
				if event.Order.ID == c.Order.ID {
					return errors.New("shared paper account client order belongs to another book")
				}
				if event.Order.Symbol == c.Order.Symbol {
					return errors.New("shared paper account symbol belongs to another book")
				}
			}
		}
	}
	return nil
}

func openingReservation(c account.BookCommand) bool {
	return (c.Kind == "reserve" || c.Kind == "portfolio_reserve") && c.Order != nil && c.Order.Side == "buy" && !c.Order.ReduceOnly
}

// CappedBook reads a detached event stream.
func (m *Memory) CappedBook(ctx context.Context, id string) (account.CappedState, error) {
	if e := ctx.Err(); e != nil {
		return account.CappedState{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.cappedBooks[id]
	if !ok {
		return account.CappedState{}, account.ErrBookNotFound
	}
	return copyCapped(s)
}

// ApplyCappedBook atomically validates and appends one event at an expected version.
func (m *Memory) ApplyCappedBook(ctx context.Context, id string, version int64, c account.BookCommand) (account.CappedState, error) {
	return m.applyCappedBook(ctx, id, version, c, false)
}

func (m *Memory) applyCappedBook(ctx context.Context, id string, version int64, c account.BookCommand, collection bool) (account.CappedState, error) {
	if c.Kind == "qualification" || c.Qualification != nil || !collection && (c.Kind == "qualification_plan" || c.Incubation != nil && c.Incubation.Qualification != nil) {
		return account.CappedState{}, forward.ErrInvalid
	}
	if e := ctx.Err(); e != nil {
		return account.CappedState{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.cappedBooks[id]
	if !ok {
		return account.CappedState{}, account.ErrBookNotFound
	}
	if old, ok := m.cappedHistory[id][c.ID]; ok {
		if !sameCappedCommand(old.Command, c) {
			return account.CappedState{}, account.ErrBookConflict
		}
		return copyCapped(s)
	}
	if e := sharedReservationConflict(sharedBookSiblings(m.cappedBooks, id), id, c); e != nil {
		return account.CappedState{}, e
	}
	s, copyErr := copyCapped(s)
	if copyErr != nil {
		return account.CappedState{}, copyErr
	}
	if collection {
		if e := m.validateCollectionLocked(ctx, s, &c); e != nil {
			return s, e
		}
	}
	next, e := account.ApplyCappedCommand(s, c)
	if e != nil {
		return account.CappedState{}, e
	}
	if next.Version != s.Version && version != s.Version {
		return account.CappedState{}, account.ErrBookConflict
	}
	if next.Version != s.Version {
		if e = m.checkPortfolioAdmissionsLocked(s, next.Events[len(next.Events)-1]); e != nil {
			return account.CappedState{}, e
		}
	}
	if e := m.retainCappedLocked(s, next, c); e != nil {
		return account.CappedState{}, e
	}
	return copyCapped(next)
}

// CreateCappedBook creates an immutable, restart-safe capped paper book.
func (p *Postgres) CreateCappedBook(ctx context.Context, c account.CappedConfig) (account.CappedState, error) {
	s, e := account.NewCappedState(c)
	c = s.Config
	if e != nil {
		return account.CappedState{}, e
	}
	raw, e := json.Marshal(c)
	if e != nil {
		return account.CappedState{}, e
	}
	if c.SharedParent != "" {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return account.CappedState{}, err
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		var id string
		if err = tx.QueryRow(ctx, `SELECT id FROM mantik_capped_books WHERE id=$1 FOR UPDATE`, c.SharedParent).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return account.CappedState{}, account.ErrBookConflict
			}
			return account.CappedState{}, err
		}
		parent, err := p.loadCapped(ctx, tx, id)
		if err != nil {
			return account.CappedState{}, err
		}
		trials, err := loadForwardTrials(ctx, tx)
		if err != nil {
			return account.CappedState{}, err
		}
		trial := false
		for _, t := range trials {
			trial = trial || t.BookID == parent.Config.ID
		}
		if trial || !sharedParentEligible(parent.Config, c) {
			return account.CappedState{}, account.ErrBookConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO mantik_capped_books(id,broker_account,config) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, c.ID, c.BrokerAccountID, string(raw))
		if err != nil {
			return account.CappedState{}, err
		}
		if err = tx.Commit(ctx); err != nil {
			return account.CappedState{}, err
		}
	} else {
		_, e = p.pool.Exec(ctx, `INSERT INTO mantik_capped_books(id,broker_account,config) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, c.ID, c.BrokerAccountID, string(raw))
	}
	if e != nil {
		return account.CappedState{}, e
	}
	old, e := p.CappedBook(ctx, c.ID)
	if e != nil {
		if c.SharedParent != "" && errors.Is(e, account.ErrBookNotFound) {
			return account.CappedState{}, account.ErrBookConflict
		}
		return account.CappedState{}, e
	}
	if !reflect.DeepEqual(old.Config, c) {
		return account.CappedState{}, account.ErrBookConflict
	}
	return old, nil
}

type cappedQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// CappedBook reads the retained configuration and ordered journal events.
func (p *Postgres) CappedBook(ctx context.Context, id string) (account.CappedState, error) {
	return p.loadCapped(ctx, p.pool, id)
}

// ApplyCappedBook locks one book for a command, so independent workers cannot
// reserve the same local capital. The existing adapter still fences the POST.
func (p *Postgres) ApplyCappedBook(ctx context.Context, id string, version int64, c account.BookCommand) (account.CappedState, error) {
	return p.applyCappedBook(ctx, id, version, c, false)
}

func (p *Postgres) applyCappedBook(ctx context.Context, id string, version int64, c account.BookCommand, collection bool) (account.CappedState, error) {
	if c.Kind == "qualification" || c.Qualification != nil || !collection && (c.Kind == "qualification_plan" || c.Incubation != nil && c.Incubation.Qualification != nil) {
		return account.CappedState{}, forward.ErrInvalid
	}
	// Warm committed custody before acquiring a connection/row lock.
	warm, err := p.CappedBook(ctx, id)
	if err != nil {
		return account.CappedState{}, err
	}
	tx, e := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if e != nil {
		return account.CappedState{}, e
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	arg := id
	query := `SELECT id FROM mantik_capped_books WHERE id=$1 FOR UPDATE`
	if openingReservation(c) {
		// Serialize with child creation before discovering siblings. Under
		// READ COMMITTED a single statement waiting on the parent lock
		// could otherwise miss a recently committed child.
		parent := warm.Config.SharedParent
		if parent == "" {
			parent = id
		}
		var key string
		if err := tx.QueryRow(ctx, `SELECT id FROM mantik_capped_books WHERE id=$1 FOR UPDATE`, parent).Scan(&key); err != nil {
			return account.CappedState{}, err
		}
		query = `SELECT id FROM mantik_capped_books WHERE broker_account=$1 ORDER BY id FOR UPDATE`
		arg = warm.Config.BrokerAccountID
	}
	rows, err := tx.Query(ctx, query, arg)
	if err != nil {
		return account.CappedState{}, err
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return account.CappedState{}, err
	}
	if !slices.Contains(locked, id) {
		return account.CappedState{}, account.ErrBookNotFound
	}
	states := make([]account.CappedState, 0, len(locked))
	for _, bookID := range locked {
		state, err := p.loadCapped(ctx, tx, bookID)
		if err != nil {
			return account.CappedState{}, err
		}
		states = append(states, state)
	}
	var s account.CappedState
	for _, state := range states {
		if state.Config.ID == id {
			s = state
		}
	}
	old, found, err := cappedHistoryCommand(ctx, tx, id, c.ID)
	if err != nil {
		return account.CappedState{}, err
	}
	if found {
		if !sameCappedCommand(old, c) {
			return account.CappedState{}, account.ErrBookConflict
		}
		return s, nil
	}
	if e := sharedReservationConflict(states, id, c); e != nil {
		return account.CappedState{}, e
	}
	if collection {
		if e := p.validateCollectionTx(ctx, tx, s, &c); e != nil {
			return s, e
		}
	}
	next, e := account.ApplyCappedCommand(s, c)
	if e != nil {
		return account.CappedState{}, e
	}
	if next.Version != s.Version {
		if version != s.Version {
			return account.CappedState{}, account.ErrBookConflict
		}
		command := next.Events[len(next.Events)-1]
		if e = p.checkPortfolioAdmissionsTx(ctx, tx, s, command); e != nil {
			return account.CappedState{}, e
		}
		if e = retainCappedTx(ctx, tx, s, next, command); e != nil {
			return account.CappedState{}, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return account.CappedState{}, e
	}
	return next, nil
}
