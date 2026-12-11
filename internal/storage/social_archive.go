package storage

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"github.com/jackc/pgx/v5"
)

// MaxSocialArchivePage bounds one page of archived entries or dispatches.
const MaxSocialArchivePage = 100

// A dispatch leaves the working state once every case it opened is closed and
// its post is too old to be current again.
const socialDispatchLife = 24 * time.Hour

// ArchivedSocialDispatch is a finished research dispatch together with the
// routing input, trigger, runtime and closed case it made. Each one names the
// one before it, so the dispatch archive is a hash chain.
type ArchivedSocialDispatch struct {
	Sequence       int64                            `json:"sequence"`
	PreviousSHA256 string                           `json:"previous_sha256"`
	ArchivedAt     time.Time                        `json:"archived_at"`
	Dispatch       domain.SocialResearchDispatch    `json:"dispatch"`
	Inputs         []domain.RetainedRoutingInput    `json:"inputs"`
	Definitions    []domain.TriggerDefinition       `json:"definitions"`
	Runtime        map[string]domain.TriggerRuntime `json:"runtime"`
	Cases          []domain.RoutingCase             `json:"cases"`
	SHA256         string                           `json:"sha256"`
}

func (d ArchivedSocialDispatch) keys() []string {
	keys := []string{"request:" + d.Dispatch.Command.RequestID}
	for _, c := range d.Cases {
		keys = append(keys, "case:"+c.ID)
	}
	return keys
}

// SocialArchivePage is one page of the archive, newest first. Every page is
// checked against the row above it, or against the working journal's mark.
type SocialArchivePage struct {
	ReceiverID string                   `json:"receiver_id"`
	Archived   *socialwatch.ArchiveMark `json:"archived,omitempty"`
	Entries    []socialwatch.Entry      `json:"entries"`
	Dispatches []ArchivedSocialDispatch `json:"dispatches"`
	NextBefore int64                    `json:"next_before,omitempty"`
}

// SocialRotationReceipt reports one rotation. Unchanged means nothing could
// leave the working journal or state, so nothing was written.
type SocialRotationReceipt struct {
	Archived   *socialwatch.ArchiveMark `json:"archived,omitempty"`
	Entries    int                      `json:"entries"`
	Working    int                      `json:"working"`
	Dispatches int                      `json:"dispatches"`
	Unchanged  bool                     `json:"unchanged"`
}

// SocialArchiveStore rotates the social journal and reads its archive.
// SocialHistoryWith reads the working journal together with the archived
// entries the keys name and the entries those cite.
type SocialArchiveStore interface {
	RotateSocial(ctx context.Context, owner string, now func() time.Time, needs []string) (SocialRotationReceipt, error)
	SocialHistoryWith(ctx context.Context, keys []string) (socialwatch.Catalog, error)
	SocialArchive(ctx context.Context, kind string, before int64, limit int) (SocialArchivePage, error)
}

type socialArchiveRow struct {
	Kind     string
	Sequence int64
	SHA256   string
	Keys     []string
	Payload  []byte
}

// socialArchive reads archive rows inside the caller's lock or snapshot.
type socialArchive interface {
	find(ctx context.Context, kind string, keys []string) ([]socialArchiveRow, error)
	at(ctx context.Context, kind string, sequences []int64) ([]socialArchiveRow, error)
	span(ctx context.Context, kind string, low, high int64) ([]socialArchiveRow, error)
}

func socialArchiveEntry(row socialArchiveRow) (socialwatch.Entry, error) {
	var e socialwatch.Entry
	if row.Kind != "entry" || workerplan.ReadBoundedShape(row.Payload, &e, socialwatch.MaxJournalBytes) != nil || socialwatch.VerifyEntry(e) != nil || int64(e.Sequence) != row.Sequence || e.SHA256 != row.SHA256 || !slices.Equal(e.Keys(), row.Keys) {
		return e, socialwatch.ErrInvalid
	}
	return e, nil
}

func socialArchiveDispatch(row socialArchiveRow) (ArchivedSocialDispatch, error) {
	var d ArchivedSocialDispatch
	if row.Kind != "dispatch" || workerplan.ReadBoundedShape(row.Payload, &d, socialwatch.MaxJournalBytes) != nil {
		return d, socialwatch.ErrInvalid
	}
	unsigned := clone(d)
	unsigned.SHA256 = ""
	if workerplan.Hash(unsigned) != d.SHA256 || d.Sequence != row.Sequence || d.SHA256 != row.SHA256 || !slices.Equal(d.keys(), row.Keys) {
		return d, socialwatch.ErrInvalid
	}
	return d, nil
}

// verifySocialArchive matches a working journal to the archive: the archive
// ends at the mark, and each carried entry is the archived row of its number.
func verifySocialArchive(ctx context.Context, a socialArchive, j socialwatch.Journal, lastEntry, lastDispatch int64) error {
	mark := j.Archived
	if mark == nil {
		if lastEntry != 0 || lastDispatch != 0 {
			return socialwatch.ErrInvalid
		}
		return nil
	}
	if lastEntry != int64(mark.Through) || lastDispatch != mark.Dispatches {
		return socialwatch.ErrInvalid
	}
	carried := map[int64]string{}
	sequences := []int64{}
	for _, e := range j.Entries {
		if e.Sequence <= mark.Through {
			carried[int64(e.Sequence)] = e.SHA256
			sequences = append(sequences, int64(e.Sequence))
		}
	}
	rows, err := a.at(ctx, "entry", sequences)
	if err != nil {
		return err
	}
	if len(rows) != len(carried) {
		return socialwatch.ErrInvalid
	}
	for _, row := range rows {
		if carried[row.Sequence] != row.SHA256 {
			return socialwatch.ErrInvalid
		}
	}
	if mark.Dispatches > 0 {
		rows, err := a.at(ctx, "dispatch", []int64{mark.Dispatches})
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].SHA256 != mark.DispatchHeadSHA256 {
			return socialwatch.ErrInvalid
		}
	}
	return nil
}

// recallSocial adds the archived entries the keys name, and those they cite,
// to the working journal. Each is checked against its own hash and row.
func recallSocial(ctx context.Context, a socialArchive, j socialwatch.Journal, keys []string) (socialwatch.Journal, error) {
	if j.Archived == nil {
		return j, nil
	}
	held := map[int]bool{}
	for _, e := range j.Entries {
		held[e.Sequence] = true
	}
	asked := map[string]bool{}
	for len(keys) > 0 {
		var ask []string
		for _, key := range keys {
			if !asked[key] {
				asked[key] = true
				ask = append(ask, key)
			}
		}
		keys = nil
		if len(ask) == 0 {
			break
		}
		rows, err := a.find(ctx, "entry", ask)
		if err != nil {
			return socialwatch.Journal{}, err
		}
		var add []socialwatch.Entry
		for _, row := range rows {
			if held[int(row.Sequence)] {
				continue
			}
			e, err := socialArchiveEntry(row)
			if err != nil {
				return socialwatch.Journal{}, err
			}
			held[e.Sequence] = true
			add = append(add, e)
			keys = append(keys, e.Cites()...)
		}
		if j, err = j.Carry(add); err != nil {
			return socialwatch.Journal{}, err
		}
	}
	return j, nil
}

// appendSocialCommand applies a command as the full history would. A retry of
// an archived command returns its archived entry, even when the journal is
// full. Otherwise the archived entries the command reads, or that its result
// names, are carried back into the working journal first.
func appendSocialCommand(ctx context.Context, a socialArchive, j socialwatch.Journal, c socialwatch.Command, now func() time.Time) (socialwatch.Journal, socialwatch.Receipt, error) {
	id := c.ID()
	if j.Archived == nil || id == "" || slices.ContainsFunc(j.Entries, func(e socialwatch.Entry) bool { return e.Command.ID() == id }) {
		return socialwatch.Append(j, c, now)
	}
	rows, err := a.find(ctx, "entry", []string{socialwatch.CommandKey(id)})
	if err != nil {
		return socialwatch.Journal{}, socialwatch.Receipt{}, err
	}
	if len(rows) > 0 {
		e, err := socialArchiveEntry(rows[0])
		if err != nil || len(rows) != 1 {
			return socialwatch.Journal{}, socialwatch.Receipt{}, socialwatch.ErrInvalid
		}
		if !reflect.DeepEqual(c, e.Command) {
			return socialwatch.Journal{}, socialwatch.Receipt{}, socialwatch.ErrConflict
		}
		return j, socialwatch.Receipt{Entry: e, Duplicate: true}, nil
	}
	if now != nil {
		now = sync.OnceValue(now)
	}
	trial, err := recallSocial(ctx, a, j, c.Cites())
	for err == nil {
		next, r, e := socialwatch.Append(trial, c, now)
		if e != nil || r.Duplicate {
			return next, r, e
		}
		// The new entry may name a request or record the archive already
		// holds. Read it as the full history would, then apply again.
		var wider socialwatch.Journal
		if wider, err = recallSocial(ctx, a, trial, r.Entry.Cites()); err == nil && len(wider.Entries) == len(trial.Entries) {
			return next, r, nil
		}
		trial = wider
	}
	return socialwatch.Journal{}, socialwatch.Receipt{}, err
}

// archivedSocialDispatch finds the archived dispatch of a request.
func archivedSocialDispatch(ctx context.Context, a socialArchive, j socialwatch.Journal, request string) (*ArchivedSocialDispatch, error) {
	if j.Archived == nil || j.Archived.Dispatches == 0 {
		return nil, nil
	}
	rows, err := a.find(ctx, "dispatch", []string{"request:" + request})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	d, err := socialArchiveDispatch(rows[0])
	if err != nil || len(rows) != 1 || d.Dispatch.Command.RequestID != request {
		return nil, socialwatch.ErrInvalid
	}
	return &d, nil
}

// dispatchArchivedSocial is appendSocialDispatch with the archive: an archived
// dispatch is a duplicate, and an archived request is no longer current.
func dispatchArchivedSocial(ctx context.Context, a socialArchive, owner string, j socialwatch.Journal, state *domain.RoutingState, c SocialResearchDispatchCommand, now func() time.Time) (*domain.RoutingState, SocialResearchDispatchReceipt, error) {
	working := slices.ContainsFunc(state.SocialDispatches, func(r domain.SocialResearchDispatch) bool { return r.Command.RequestID == c.RequestID })
	if j.Archived == nil || !validSocialDispatch(c) || working {
		return appendSocialDispatch(owner, j, state, c, now)
	}
	old, err := archivedSocialDispatch(ctx, a, j, c.RequestID)
	if err != nil {
		return state, SocialResearchDispatchReceipt{}, err
	}
	archived := false
	if old == nil && retainedResearchRequest(j, c.RequestID) == nil {
		rows, err := a.find(ctx, "entry", []string{socialwatch.RecordKey(c.RequestID)})
		if err != nil {
			return state, SocialResearchDispatchReceipt{}, err
		}
		archived = len(rows) > 0
	}
	if old == nil && !archived {
		return appendSocialDispatch(owner, j, state, c, now)
	}
	// The archive answers only for a working state that replays.
	if _, err := socialDispatchCatalog(owner, j, state); err != nil {
		return state, SocialResearchDispatchReceipt{}, err
	}
	if old == nil || old.Dispatch.Command != c {
		return state, SocialResearchDispatchReceipt{}, socialwatch.ErrConflict
	}
	return state, SocialResearchDispatchReceipt{Record: old.Dispatch, Duplicate: true}, nil
}

// socialRotation is one planned rotation: the rows to append, and the working
// journal and routing state that replace the current ones.
type socialRotation struct {
	journal socialwatch.Journal
	routing *domain.RoutingState
	rows    []socialArchiveRow
	receipt SocialRotationReceipt
}

// planSocialRotation archives every journal entry not yet archived, and every
// finished dispatch. The working journal keeps what open work still reads:
// working dispatches and their requests, active source-bound decision reviews,
// and the caller's needs, such as copy-follow orders still at the venue. A
// dispatch whose input a feed retention still names waits for the next one.
func planSocialRotation(owner string, j socialwatch.Journal, state *domain.RoutingState, retention *FeedRetention, reviews map[string]DecisionReviewRecord, at time.Time, needs []string) (socialRotation, error) {
	cat, err := socialDispatchCatalog(owner, j, state)
	if err != nil {
		return socialRotation{}, err
	}
	if !declarationTime(at) {
		return socialRotation{}, socialwatch.ErrInvalid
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
	needs = slices.Clone(needs)
	var finished []domain.SocialResearchDispatch
	for _, r := range cat.Records {
		done := at.Sub(r.At) > socialDispatchLife
		for _, l := range r.Links {
			done = done && cases[l.CaseID].Status == "closed" && !pinned[l.InputID]
		}
		if done {
			finished = append(finished, r)
			continue
		}
		needs = append(needs, socialwatch.EntryKey(r.SocialHeadSHA256), socialwatch.RecordKey(r.Command.RequestID))
	}
	for _, r := range reviews {
		if r.Source != nil {
			needs = append(needs, socialwatch.EntryKey(r.Source.JournalHeadSHA256), socialwatch.CommandKey(r.Source.CaptureID))
		}
	}
	journal, fresh, err := socialwatch.Rotate(j, at, needs)
	if err != nil {
		return socialRotation{}, err
	}
	out := socialRotation{journal: j, routing: state, receipt: SocialRotationReceipt{Archived: j.Archived, Working: len(j.Entries), Unchanged: true}}
	if len(journal.Entries) == len(j.Entries) && len(finished) == 0 {
		return out, nil
	}
	for _, e := range fresh {
		raw, err := json.Marshal(e)
		if err != nil {
			return socialRotation{}, err
		}
		out.rows = append(out.rows, socialArchiveRow{Kind: "entry", Sequence: int64(e.Sequence), SHA256: e.SHA256, Keys: e.Keys(), Payload: raw})
	}
	next := clone(state)
	gone := map[string]bool{}
	mark := journal.Archived
	for _, r := range finished {
		d := ArchivedSocialDispatch{Sequence: mark.Dispatches + 1, PreviousSHA256: mark.DispatchHeadSHA256, ArchivedAt: at.UTC(), Dispatch: r, Inputs: []domain.RetainedRoutingInput{}, Definitions: []domain.TriggerDefinition{}, Runtime: map[string]domain.TriggerRuntime{}, Cases: []domain.RoutingCase{}}
		for _, l := range r.Links {
			d.Inputs = append(d.Inputs, state.Inputs[l.InputID])
			for _, def := range state.Definitions {
				if def.ID == l.DefinitionID {
					d.Definitions = append(d.Definitions, def)
				}
			}
			d.Runtime[l.DefinitionID] = state.Runtime[l.DefinitionID]
			d.Cases = append(d.Cases, cases[l.CaseID])
			delete(next.Inputs, l.InputID)
			delete(next.Runtime, l.DefinitionID)
			gone[l.DefinitionID], gone[l.CaseID] = true, true
		}
		d.SHA256 = workerplan.Hash(d)
		raw, err := json.Marshal(d)
		if err != nil {
			return socialRotation{}, err
		}
		out.rows = append(out.rows, socialArchiveRow{Kind: "dispatch", Sequence: d.Sequence, SHA256: d.SHA256, Keys: d.keys(), Payload: raw})
		gone["request:"+r.Command.RequestID] = true
		mark.Dispatches, mark.DispatchHeadSHA256 = d.Sequence, d.SHA256
	}
	next.Definitions = slices.DeleteFunc(next.Definitions, func(d domain.TriggerDefinition) bool { return gone[d.ID] })
	next.Cases = slices.DeleteFunc(next.Cases, func(c domain.RoutingCase) bool { return gone[c.ID] })
	next.SocialDispatches = slices.DeleteFunc(next.SocialDispatches, func(r domain.SocialResearchDispatch) bool { return gone["request:"+r.Command.RequestID] })
	if len(next.SocialDispatches) == 0 {
		next.SocialDispatches = nil
	}
	if _, err := socialDispatchCatalog(owner, journal, next); err != nil {
		return socialRotation{}, err
	}
	out.journal, out.routing = journal, next
	out.receipt = SocialRotationReceipt{Archived: clone(journal.Archived), Entries: len(fresh), Working: len(journal.Entries), Dispatches: len(finished)}
	return out, nil
}

// socialArchivePage reads one verified page, newest first, below before (zero
// starts at the head).
func socialArchivePage(ctx context.Context, a socialArchive, j socialwatch.Journal, kind string, before int64, limit int) (SocialArchivePage, error) {
	out := SocialArchivePage{ReceiverID: j.ReceiverID, Archived: clone(j.Archived), Entries: []socialwatch.Entry{}, Dispatches: []ArchivedSocialDispatch{}}
	if kind != "entry" && kind != "dispatch" || before < 0 || limit < 1 || limit > MaxSocialArchivePage {
		return out, socialwatch.ErrInvalid
	}
	if j.Archived == nil {
		return out, nil
	}
	head, anchor := int64(j.Archived.Through), j.Archived.HeadSHA256
	if kind == "dispatch" {
		head, anchor = j.Archived.Dispatches, j.Archived.DispatchHeadSHA256
	}
	top := head
	if before > 0 && before-1 < head {
		top = before - 1
	}
	if top < 1 {
		return out, nil
	}
	low := max(1, top-int64(limit)+1)
	rows, err := a.span(ctx, kind, low, min(top+1, head))
	if err != nil {
		return out, err
	}
	if int64(len(rows)) != min(top+1, head)-low+1 {
		return out, socialwatch.ErrInvalid
	}
	// Walk down from the row above the page, or from the mark at the head.
	if top < head {
		anchor = ""
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if row.Sequence != low+int64(i) || row.Sequence <= top && row.SHA256 != anchor {
			return out, socialwatch.ErrInvalid
		}
		if kind == "entry" {
			e, err := socialArchiveEntry(row)
			if err != nil {
				return out, err
			}
			anchor = e.PreviousSHA256
			if row.Sequence <= top {
				out.Entries = append(out.Entries, e)
			}
			continue
		}
		d, err := socialArchiveDispatch(row)
		if err != nil {
			return out, err
		}
		anchor = d.PreviousSHA256
		if row.Sequence <= top {
			out.Dispatches = append(out.Dispatches, d)
		}
	}
	if low > 1 {
		out.NextBefore = low
	} else if anchor != "" {
		return out, socialwatch.ErrInvalid
	}
	return out, nil
}

// memorySocialArchive keeps archive rows by kind; a row's sequence is its
// position plus one.
type memorySocialArchive struct {
	rows map[string][]socialArchiveRow
	keys map[string][]int64
}

func (a memorySocialArchive) last(kind string) int64 { return int64(len(a.rows[kind])) }
func (a memorySocialArchive) find(ctx context.Context, kind string, keys []string) ([]socialArchiveRow, error) {
	var sequences []int64
	for _, key := range keys {
		sequences = append(sequences, a.keys[kind+"\x00"+key]...)
	}
	slices.Sort(sequences)
	return a.at(ctx, kind, slices.Compact(sequences))
}
func (a memorySocialArchive) at(ctx context.Context, kind string, sequences []int64) ([]socialArchiveRow, error) {
	out := []socialArchiveRow{}
	for _, n := range sequences {
		if n >= 1 && n <= a.last(kind) {
			out = append(out, clone(a.rows[kind][n-1]))
		}
	}
	return out, ctx.Err()
}
func (a memorySocialArchive) span(ctx context.Context, kind string, low, high int64) ([]socialArchiveRow, error) {
	var sequences []int64
	for n := low; n <= high; n++ {
		sequences = append(sequences, n)
	}
	return a.at(ctx, kind, sequences)
}
func (a *memorySocialArchive) add(rows []socialArchiveRow) error {
	if a.rows == nil {
		a.rows, a.keys = map[string][]socialArchiveRow{}, map[string][]int64{}
	}
	next := map[string]int64{}
	for _, row := range rows {
		if _, ok := next[row.Kind]; !ok {
			next[row.Kind] = a.last(row.Kind)
		}
		if next[row.Kind]++; row.Sequence != next[row.Kind] {
			return socialwatch.ErrConflict
		}
	}
	for _, row := range rows {
		a.rows[row.Kind] = append(a.rows[row.Kind], clone(row))
		for _, key := range row.Keys {
			a.keys[row.Kind+"\x00"+key] = append(a.keys[row.Kind+"\x00"+key], row.Sequence)
		}
	}
	return nil
}

func (m *Memory) SocialHistoryWith(ctx context.Context, keys []string) (socialwatch.Catalog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return socialwatch.Catalog{}, err
	}
	j, err := m.socialJournalLocked()
	if err != nil {
		return socialwatch.Catalog{}, err
	}
	if j, err = recallSocial(ctx, m.socialArchive, j, keys); err != nil {
		return socialwatch.Catalog{}, err
	}
	return socialwatch.Read(j)
}

func (m *Memory) SocialArchive(ctx context.Context, kind string, before int64, limit int) (SocialArchivePage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return SocialArchivePage{}, err
	}
	j, err := m.socialJournalLocked()
	if err != nil {
		return SocialArchivePage{}, err
	}
	return socialArchivePage(ctx, m.socialArchive, j, kind, before, limit)
}

func (m *Memory) RotateSocial(ctx context.Context, owner string, now func() time.Time, needs []string) (SocialRotationReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return SocialRotationReceipt{}, err
	}
	if owner != m.receiverID {
		return SocialRotationReceipt{}, ErrReceiverMismatch
	}
	if now == nil {
		return SocialRotationReceipt{}, socialwatch.ErrInvalid
	}
	j, err := m.socialJournalLocked()
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	plan, err := planSocialRotation(owner, j, m.state.Routing, m.feedRetention, m.decisionReviews, now().UTC(), needs)
	if err != nil || plan.receipt.Unchanged {
		return plan.receipt, err
	}
	feed := m.decisionFeedLocked()
	feed.Routing = plan.routing
	if err := validateRetainedFeed(feed); err != nil {
		return SocialRotationReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return SocialRotationReceipt{}, err
	}
	if err := m.socialArchive.add(plan.rows); err != nil {
		return SocialRotationReceipt{}, err
	}
	m.socialJournal, m.state.Routing = &plan.journal, plan.routing
	return plan.receipt, nil
}

type pgSocialArchive struct{ tx pgx.Tx }

const socialArchiveColumns = "SELECT kind,sequence,sha256,keys,payload FROM mantik_social_archive WHERE kind=$1 AND "

func (a pgSocialArchive) query(ctx context.Context, sql string, args ...any) ([]socialArchiveRow, error) {
	rows, err := a.tx.Query(ctx, socialArchiveColumns+sql+" ORDER BY sequence LIMIT "+strconv.Itoa(socialwatch.MaxEntries+1), args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[socialArchiveRow])
	if err == nil && len(out) > socialwatch.MaxEntries {
		return nil, socialwatch.ErrCapacity
	}
	return out, err
}
func (a pgSocialArchive) find(ctx context.Context, kind string, keys []string) ([]socialArchiveRow, error) {
	return a.query(ctx, "keys && $2::text[]", kind, keys)
}
func (a pgSocialArchive) at(ctx context.Context, kind string, sequences []int64) ([]socialArchiveRow, error) {
	return a.query(ctx, "sequence = ANY($2::bigint[])", kind, sequences)
}
func (a pgSocialArchive) span(ctx context.Context, kind string, low, high int64) ([]socialArchiveRow, error) {
	return a.query(ctx, "sequence BETWEEN $2 AND $3", kind, low, high)
}

func (p *Postgres) SocialHistoryWith(ctx context.Context, keys []string) (socialwatch.Catalog, error) {
	var out socialwatch.Catalog
	err := p.socialArchiveRead(ctx, func(tx pgx.Tx, j socialwatch.Journal) error {
		j, err := recallSocial(ctx, pgSocialArchive{tx}, j, keys)
		if err == nil {
			out, err = socialwatch.Read(j)
		}
		return err
	})
	if err != nil {
		return socialwatch.Catalog{}, err
	}
	return out, nil
}

func (p *Postgres) SocialArchive(ctx context.Context, kind string, before int64, limit int) (SocialArchivePage, error) {
	var out SocialArchivePage
	err := p.socialArchiveRead(ctx, func(tx pgx.Tx, j socialwatch.Journal) error {
		var err error
		out, err = socialArchivePage(ctx, pgSocialArchive{tx}, j, kind, before, limit)
		return err
	})
	if err != nil {
		return SocialArchivePage{}, err
	}
	return out, nil
}

// socialArchiveRead reads the journal and its archive from one snapshot.
func (p *Postgres) socialArchiveRead(ctx context.Context, read func(pgx.Tx, socialwatch.Journal) error) error {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var owner string
	if err = tx.QueryRow(ctx, "SELECT id FROM mantik_research_receiver WHERE singleton").Scan(&owner); err != nil {
		return err
	}
	j, err := readSocialJournal(ctx, tx, owner)
	if err != nil {
		return err
	}
	if err = read(tx, j); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) RotateSocial(ctx context.Context, owner string, now func() time.Time, needs []string) (SocialRotationReceipt, error) {
	if now == nil {
		return SocialRotationReceipt{}, socialwatch.ErrInvalid
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// The collector -> state -> receiver order of dispatch and review writers.
	feed, err := readFeedEvidence(ctx, tx, true)
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	var receiver string
	if err = tx.QueryRow(ctx, "SELECT id FROM mantik_research_receiver WHERE singleton FOR UPDATE").Scan(&receiver); err != nil {
		return SocialRotationReceipt{}, err
	}
	if receiver != owner || feed.ReceiverID != owner {
		return SocialRotationReceipt{}, ErrReceiverMismatch
	}
	j, err := readSocialJournal(ctx, tx, owner)
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	var raw []byte
	if err = tx.QueryRow(ctx, "SELECT payload FROM mantik_state WHERE id='demo'").Scan(&raw); err != nil {
		return SocialRotationReceipt{}, err
	}
	var state domain.State
	if err = json.Unmarshal(raw, &state); err != nil {
		return SocialRotationReceipt{}, err
	}
	reviews, err := readDecisionReviews(ctx, tx)
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	plan, err := planSocialRotation(owner, j, state.Routing, feed.Retention, reviews, now().UTC(), needs)
	if err != nil {
		return SocialRotationReceipt{}, err
	}
	if !plan.receipt.Unchanged {
		feed.Routing = plan.routing
		if err = validateRetainedFeed(feed); err != nil {
			return SocialRotationReceipt{}, err
		}
		batch := &pgx.Batch{}
		for _, row := range plan.rows {
			batch.Queue("INSERT INTO mantik_social_archive(kind,sequence,sha256,keys,payload) VALUES($1,$2,$3,$4,$5)", row.Kind, row.Sequence, row.SHA256, row.Keys, row.Payload)
		}
		journal, err := json.Marshal(plan.journal)
		if err != nil {
			return SocialRotationReceipt{}, err
		}
		batch.Queue("UPDATE mantik_social_watch_journal SET payload=$1 WHERE singleton", journal)
		state.Routing = plan.routing
		if raw, err = json.Marshal(state); err != nil {
			return SocialRotationReceipt{}, err
		}
		batch.Queue("UPDATE mantik_state SET payload=$1 WHERE id='demo'", raw)
		if err = tx.SendBatch(ctx, batch).Close(); err != nil {
			return SocialRotationReceipt{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return SocialRotationReceipt{}, err
	}
	return plan.receipt, nil
}

var _ SocialArchiveStore = (*Memory)(nil)
var _ SocialArchiveStore = (*Postgres)(nil)
