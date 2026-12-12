package storage

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"github.com/jackc/pgx/v5"
)

// MaxSECMarketArchivePage bounds one page of archived SEC insider-filing cases.
const MaxSECMarketArchivePage = 100

// secMarketArchiveKind is the kind under which finished cases are kept in the
// social archive table. It is one hash chain, numbered from 1.
const secMarketArchiveKind = "sec_case"

const maxSECMarketArchivedBytes = 1 << 20

// A case leaves the working state once it is closed and more than this old.
// The daily case limit counts the cases a New York day opened, and no day is
// longer than 25 hours, so a case this old is never counted again.
const secMarketCaseLife = 26 * time.Hour

// ArchivedSECMarketCase is a finished insider-filing case together with the
// routing input, trigger, runtime and closed case it made. Each one names the
// one before it, so the archive is a hash chain.
type ArchivedSECMarketCase struct {
	Sequence       int64                            `json:"sequence"`
	PreviousSHA256 string                           `json:"previous_sha256"`
	ArchivedAt     time.Time                        `json:"archived_at"`
	Dispatch       domain.SECMarketResearchDispatch `json:"dispatch"`
	Input          domain.RetainedRoutingInput      `json:"input"`
	Definition     domain.TriggerDefinition         `json:"definition"`
	Runtime        domain.TriggerRuntime            `json:"runtime"`
	Case           domain.RoutingCase               `json:"case"`
	SHA256         string                           `json:"sha256"`
}

func (d ArchivedSECMarketCase) keys() []string {
	c := d.Dispatch.Command
	return []string{"signal:" + c.SignalID, "accession:" + c.Accession, "case:" + d.Dispatch.CaseID}
}

// SECMarketArchivePage is one page of the archive, newest first. Every page is
// checked against the row above it, or against the mark in the routing state.
type SECMarketArchivePage struct {
	Archived   int64                   `json:"archived"`
	HeadSHA256 string                  `json:"head_sha256,omitempty"`
	Cases      []ArchivedSECMarketCase `json:"cases"`
	NextBefore int64                   `json:"next_before,omitempty"`
}

// SECMarketRotationReceipt reports one rotation. Unchanged means no case was
// finished, so nothing was written.
type SECMarketRotationReceipt struct {
	Archived  int   `json:"archived"`
	Working   int   `json:"working"`
	Total     int64 `json:"total"`
	Unchanged bool  `json:"unchanged"`
}

// SECMarketArchiveStore moves finished insider-filing cases out of the
// routing state and reads them back.
type SECMarketArchiveStore interface {
	RotateSECMarket(ctx context.Context, now func() time.Time) (SECMarketRotationReceipt, error)
	SECMarketArchive(ctx context.Context, before int64, limit int) (SECMarketArchivePage, error)
}

func secMarketArchivedCase(row socialArchiveRow) (ArchivedSECMarketCase, error) {
	var d ArchivedSECMarketCase
	if row.Kind != secMarketArchiveKind || workerplan.ReadBoundedShape(row.Payload, &d, maxSECMarketArchivedBytes) != nil {
		return d, routing.ErrInvalid
	}
	unsigned := clone(d)
	unsigned.SHA256 = ""
	if workerplan.Hash(unsigned) != d.SHA256 || d.Sequence != row.Sequence || d.SHA256 != row.SHA256 || !slices.Equal(d.keys(), row.Keys) {
		return d, routing.ErrInvalid
	}
	// The receipt must still be the one its command makes, and own what is
	// kept beside it.
	r := d.Dispatch
	if !validSECMarketCommand(r.Command) {
		return d, routing.ErrInvalid
	}
	if _, expected, err := constructSECMarket(r.Command, r.At, routing.NewState()); err != nil || !reflect.DeepEqual(expected, r) {
		return d, routing.ErrInvalid
	}
	if d.Case.ID != r.CaseID || d.Case.Owner != routing.OwnedSECMarketSource || d.Case.Behavior != "research" || d.Case.Status != "closed" ||
		d.Definition.ID != r.DefinitionID || d.Definition.Owner != routing.OwnedSECMarketSource ||
		d.Input.Input.ID != r.InputID || d.Input.Input.Source != routing.OwnedSECMarketSource {
		return d, routing.ErrInvalid
	}
	return d, nil
}

// verifySECMarketArchive matches the routing state's mark to the archive: the
// archive ends at the mark, and its last row is the one the mark names.
func verifySECMarketArchive(ctx context.Context, a socialArchive, state *domain.RoutingState, last int64) error {
	var mark *domain.SECMarketArchiveMark
	if state != nil {
		mark = state.SECMarketArchive
	}
	if mark == nil {
		if last != 0 {
			return routing.ErrInvalid
		}
		return nil
	}
	if mark.Count < 1 || !decisionPin.MatchString(mark.HeadSHA256) || last != mark.Count {
		return routing.ErrInvalid
	}
	rows, err := a.at(ctx, secMarketArchiveKind, []int64{mark.Count})
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0].SHA256 != mark.HeadSHA256 {
		return routing.ErrInvalid
	}
	return nil
}

// appendArchivedSECMarket is appendSECMarket with the archive: a signal that
// already has an archived case is a duplicate, however full the room is.
func appendArchivedSECMarket(ctx context.Context, a socialArchive, last int64, state *domain.RoutingState, c domain.SECMarketResearchCommand, now func() time.Time) (*domain.RoutingState, SECMarketResearchReceipt, error) {
	if err := verifySECMarketArchive(ctx, a, state, last); err != nil {
		return state, SECMarketResearchReceipt{}, err
	}
	if last > 0 && validSECMarketCommand(c) {
		rows, err := a.find(ctx, secMarketArchiveKind, []string{"signal:" + c.SignalID})
		if err != nil {
			return state, SECMarketResearchReceipt{}, err
		}
		if len(rows) > 0 {
			d, err := secMarketArchivedCase(rows[0])
			if err != nil || len(rows) != 1 {
				return state, SECMarketResearchReceipt{}, routing.ErrInvalid
			}
			if !reflect.DeepEqual(d.Dispatch.Command, normalizeSECMarket(c)) {
				return state, SECMarketResearchReceipt{}, routing.ErrConflict
			}
			return state, SECMarketResearchReceipt{Record: d.Dispatch, Duplicate: true}, nil
		}
	}
	return appendSECMarket(state, c, now)
}

type secMarketRotation struct {
	routing *domain.RoutingState
	rows    []socialArchiveRow
	receipt SECMarketRotationReceipt
}

// planSECMarketRotation moves every case that is closed and old enough to the
// archive. Its input, trigger and runtime leave the working state with it. A
// case whose input a feed retention still names (only retentions before v3 do)
// waits for the next retention.
func planSECMarketRotation(state *domain.RoutingState, retention *FeedRetention, at time.Time) (secMarketRotation, error) {
	cat, err := secMarketCatalog(state)
	if err != nil {
		return secMarketRotation{}, err
	}
	if !declarationTime(at) {
		return secMarketRotation{}, routing.ErrInvalid
	}
	pinned := map[string]bool{}
	if retention != nil {
		for _, k := range retention.Kept {
			if k.Kind == "input" {
				pinned[k.ID] = true
			}
		}
	}
	cases := map[string]domain.RoutingCase{}
	for _, c := range state.Cases {
		cases[c.ID] = c
	}
	var finished []domain.SECMarketResearchDispatch
	for _, r := range cat.Records {
		if cases[r.CaseID].Status == "closed" && at.Sub(r.At) > secMarketCaseLife && !pinned[r.InputID] {
			finished = append(finished, r)
		}
	}
	out := secMarketRotation{routing: state, receipt: SECMarketRotationReceipt{Working: len(cat.Records), Total: cat.Archived, Unchanged: true}}
	if len(finished) == 0 {
		return out, nil
	}
	next := clone(state)
	mark := domain.SECMarketArchiveMark{}
	if state.SECMarketArchive != nil {
		mark = *state.SECMarketArchive
	}
	signals, definitions, closed := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range finished {
		d := ArchivedSECMarketCase{Sequence: mark.Count + 1, PreviousSHA256: mark.HeadSHA256, ArchivedAt: at.UTC(), Dispatch: r,
			Input: state.Inputs[r.InputID], Runtime: state.Runtime[r.DefinitionID], Case: cases[r.CaseID]}
		for _, def := range state.Definitions {
			if def.ID == r.DefinitionID {
				d.Definition = def
			}
		}
		d.SHA256 = workerplan.Hash(d)
		raw, err := json.Marshal(d)
		if err != nil {
			return secMarketRotation{}, err
		}
		out.rows = append(out.rows, socialArchiveRow{Kind: secMarketArchiveKind, Sequence: d.Sequence, SHA256: d.SHA256, Keys: d.keys(), Payload: raw})
		delete(next.Inputs, r.InputID)
		delete(next.Runtime, r.DefinitionID)
		signals[r.Command.SignalID], definitions[r.DefinitionID], closed[r.CaseID] = true, true, true
		mark.Count, mark.HeadSHA256 = d.Sequence, d.SHA256
	}
	next.Definitions = slices.DeleteFunc(next.Definitions, func(d domain.TriggerDefinition) bool { return definitions[d.ID] })
	next.Cases = slices.DeleteFunc(next.Cases, func(c domain.RoutingCase) bool { return closed[c.ID] })
	next.SECMarketDispatches = slices.DeleteFunc(next.SECMarketDispatches, func(r domain.SECMarketResearchDispatch) bool { return signals[r.Command.SignalID] })
	if len(next.SECMarketDispatches) == 0 {
		next.SECMarketDispatches = nil
	}
	next.SECMarketArchive = &mark
	left, err := secMarketCatalog(next)
	if err != nil {
		return secMarketRotation{}, err
	}
	out.routing = next
	out.receipt = SECMarketRotationReceipt{Archived: len(finished), Working: len(left.Records), Total: mark.Count}
	return out, nil
}

// secMarketArchivePage reads one verified page, newest first, below before
// (zero starts at the head).
func secMarketArchivePage(ctx context.Context, a socialArchive, state *domain.RoutingState, before int64, limit int) (SECMarketArchivePage, error) {
	out := SECMarketArchivePage{Cases: []ArchivedSECMarketCase{}}
	if before < 0 || limit < 1 || limit > MaxSECMarketArchivePage {
		return out, routing.ErrInvalid
	}
	if state == nil || state.SECMarketArchive == nil {
		return out, nil
	}
	head, anchor := state.SECMarketArchive.Count, state.SECMarketArchive.HeadSHA256
	out.Archived, out.HeadSHA256 = head, anchor
	top := head
	if before > 0 && before-1 < head {
		top = before - 1
	}
	if top < 1 {
		return out, nil
	}
	low := max(1, top-int64(limit)+1)
	rows, err := a.span(ctx, secMarketArchiveKind, low, min(top+1, head))
	if err != nil {
		return out, err
	}
	if int64(len(rows)) != min(top+1, head)-low+1 {
		return out, routing.ErrInvalid
	}
	// Walk down from the row above the page, or from the mark at the head.
	if top < head {
		anchor = ""
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if row.Sequence != low+int64(i) || row.Sequence <= top && row.SHA256 != anchor {
			return out, routing.ErrInvalid
		}
		d, err := secMarketArchivedCase(row)
		if err != nil {
			return out, err
		}
		anchor = d.PreviousSHA256
		if row.Sequence <= top {
			out.Cases = append(out.Cases, d)
		}
	}
	if low > 1 {
		out.NextBefore = low
	} else if anchor != "" {
		return out, routing.ErrInvalid
	}
	return out, nil
}

func (m *Memory) OpenSECMarketResearch(ctx context.Context, c domain.SECMarketResearchCommand, now func() time.Time) (SECMarketResearchReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SECMarketResearchReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next, receipt, err := appendArchivedSECMarket(ctx, m.socialArchive, m.socialArchive.last(secMarketArchiveKind), m.state.Routing, c, now)
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	if !receipt.Duplicate {
		m.state.Routing = next
	}
	return clone(receipt), nil
}

func (m *Memory) SECMarketResearch(ctx context.Context) (SECMarketResearchCatalog, error) {
	if err := ctx.Err(); err != nil {
		return SECMarketResearchCatalog{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := verifySECMarketArchive(ctx, m.socialArchive, m.state.Routing, m.socialArchive.last(secMarketArchiveKind)); err != nil {
		return SECMarketResearchCatalog{}, err
	}
	return secMarketCatalog(m.state.Routing)
}

func (m *Memory) RotateSECMarket(ctx context.Context, now func() time.Time) (SECMarketRotationReceipt, error) {
	if now == nil {
		return SECMarketRotationReceipt{}, routing.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := verifySECMarketArchive(ctx, m.socialArchive, m.state.Routing, m.socialArchive.last(secMarketArchiveKind)); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	plan, err := planSECMarketRotation(m.state.Routing, m.feedRetention, now().UTC())
	if err != nil || plan.receipt.Unchanged {
		return plan.receipt, err
	}
	feed := m.decisionFeedLocked()
	feed.Routing = plan.routing
	if err := validateRetainedFeed(feed); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	if err := m.socialArchive.add(plan.rows); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	m.state.Routing = plan.routing
	return plan.receipt, nil
}

func (m *Memory) SECMarketArchive(ctx context.Context, before int64, limit int) (SECMarketArchivePage, error) {
	if err := ctx.Err(); err != nil {
		return SECMarketArchivePage{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := verifySECMarketArchive(ctx, m.socialArchive, m.state.Routing, m.socialArchive.last(secMarketArchiveKind)); err != nil {
		return SECMarketArchivePage{}, err
	}
	return secMarketArchivePage(ctx, m.socialArchive, m.state.Routing, before, limit)
}

// readSECMarketState reads the routing state and the archive's last sequence.
// With lock the state row stays locked, so no rotation can commit between the
// two statements; otherwise the transaction's snapshot keeps them together.
func readSECMarketState(ctx context.Context, tx pgx.Tx, lock bool) (*domain.RoutingState, int64, error) {
	sql := "SELECT payload FROM mantik_state WHERE id='demo'"
	if lock {
		sql += " FOR UPDATE"
	}
	var raw []byte
	if err := tx.QueryRow(ctx, sql).Scan(&raw); err != nil {
		return nil, 0, err
	}
	var state domain.State
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, 0, err
	}
	var last int64
	if err := tx.QueryRow(ctx, "SELECT coalesce(max(sequence),0) FROM mantik_social_archive WHERE kind=$1", secMarketArchiveKind).Scan(&last); err != nil {
		return nil, 0, err
	}
	return state.Routing, last, nil
}

// writeSECMarketRouting replaces the routing state inside state's payload.
func writeSECMarketRouting(ctx context.Context, tx pgx.Tx, next *domain.RoutingState) error {
	var raw []byte
	if err := tx.QueryRow(ctx, "SELECT payload FROM mantik_state WHERE id='demo'").Scan(&raw); err != nil {
		return err
	}
	var state domain.State
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	state.Routing = next
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE mantik_state SET payload=$1 WHERE id='demo'", raw)
	return err
}

func (p *Postgres) OpenSECMarketResearch(ctx context.Context, c domain.SECMarketResearchCommand, now func() time.Time) (SECMarketResearchReceipt, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	state, last, err := readSECMarketState(ctx, tx, true)
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	next, receipt, err := appendArchivedSECMarket(ctx, pgSocialArchive{tx}, last, state, c, now)
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	if !receipt.Duplicate {
		if err = writeSECMarketRouting(ctx, tx, next); err != nil {
			return SECMarketResearchReceipt{}, err
		}
		if err = tx.Commit(ctx); err != nil {
			return SECMarketResearchReceipt{}, err
		}
	}
	return receipt, nil
}

func (p *Postgres) secMarketRead(ctx context.Context, read func(pgx.Tx, *domain.RoutingState, int64) error) error {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	state, last, err := readSECMarketState(ctx, tx, false)
	if err != nil {
		return err
	}
	if err = verifySECMarketArchive(ctx, pgSocialArchive{tx}, state, last); err != nil {
		return err
	}
	return read(tx, state, last)
}

func (p *Postgres) SECMarketResearch(ctx context.Context) (SECMarketResearchCatalog, error) {
	var out SECMarketResearchCatalog
	err := p.secMarketRead(ctx, func(_ pgx.Tx, state *domain.RoutingState, _ int64) (err error) {
		out, err = secMarketCatalog(state)
		return err
	})
	if err != nil {
		return SECMarketResearchCatalog{}, err
	}
	return out, nil
}

func (p *Postgres) SECMarketArchive(ctx context.Context, before int64, limit int) (SECMarketArchivePage, error) {
	var out SECMarketArchivePage
	err := p.secMarketRead(ctx, func(tx pgx.Tx, state *domain.RoutingState, _ int64) (err error) {
		out, err = secMarketArchivePage(ctx, pgSocialArchive{tx}, state, before, limit)
		return err
	})
	if err != nil {
		return SECMarketArchivePage{}, err
	}
	return out, nil
}

func (p *Postgres) RotateSECMarket(ctx context.Context, now func() time.Time) (SECMarketRotationReceipt, error) {
	if now == nil {
		return SECMarketRotationReceipt{}, routing.ErrInvalid
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return SECMarketRotationReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// The collector -> state order of the feed and social rotation writers, so
	// no feed retention can name an input between this plan and its commit.
	feed, err := readFeedEvidence(ctx, tx, true)
	if err != nil {
		return SECMarketRotationReceipt{}, err
	}
	state, last, err := readSECMarketState(ctx, tx, true)
	if err != nil {
		return SECMarketRotationReceipt{}, err
	}
	if err = verifySECMarketArchive(ctx, pgSocialArchive{tx}, state, last); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	plan, err := planSECMarketRotation(state, feed.Retention, now().UTC())
	if err != nil || plan.receipt.Unchanged {
		return plan.receipt, err
	}
	feed.Routing = plan.routing
	if err = validateRetainedFeed(feed); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	batch := &pgx.Batch{}
	for _, row := range plan.rows {
		batch.Queue("INSERT INTO mantik_social_archive(kind,sequence,sha256,keys,payload) VALUES($1,$2,$3,$4,$5)", row.Kind, row.Sequence, row.SHA256, row.Keys, row.Payload)
	}
	if err = tx.SendBatch(ctx, batch).Close(); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	if err = writeSECMarketRouting(ctx, tx, plan.routing); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return SECMarketRotationReceipt{}, err
	}
	return plan.receipt, nil
}

var _ SECMarketArchiveStore = (*Memory)(nil)
var _ SECMarketArchiveStore = (*Postgres)(nil)
