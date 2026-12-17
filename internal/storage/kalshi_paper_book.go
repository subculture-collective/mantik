package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Kalshi paper book command kinds. Sleeve commands name an opened sleeve;
// pause and resume apply to the whole book.
const (
	KalshiBookOpen       = "open"
	KalshiBookOrder      = "order"
	KalshiBookCancel     = "cancel"
	KalshiBookFill       = "fill"
	KalshiBookExpiry     = "expiry"
	KalshiBookSettlement = "settlement"
	KalshiBookPause      = "pause"
	KalshiBookResume     = "resume"
)

// Kalshi paper book sleeve labels. A rehearsal sleeve earns no credit.
const (
	KalshiSleeveRehearsal = "rehearsal"
	KalshiSleeveTrial     = "trial"
	KalshiSleevePromoted  = "promoted"
)

const (
	kalshiBookMaxMicros   int64 = 1000000000000
	kalshiBookMaxBatch          = 1000
	kalshiBookMaxPayload        = 1 << 20
	kalshiBookMaxEvidence       = 16
)

var (
	// ErrKalshiBookNotFound reports an unknown paper book.
	ErrKalshiBookNotFound = errors.New("no such Kalshi paper book")
	// ErrKalshiBookConflict refuses a write whose expected version is not the
	// book's current version, or a book ID reused with another balance.
	ErrKalshiBookConflict = errors.New("stale Kalshi paper book version")
	kalshiEvidenceHash    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// KalshiBook is one paper book's immutable identity and paper balance.
type KalshiBook struct {
	ID            string    `json:"id"`
	InitialMicros int64     `json:"initial_micros"`
	CreatedAt     time.Time `json:"created_at"`
}

// KalshiBookSleeve is a sleeve row, written in the same transaction as the
// open command that funds it from the book's paper balance.
type KalshiBookSleeve struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	CapitalMicros int64  `json:"capital_micros"`
	OpenedSeq     int64  `json:"opened_seq"`
}

// KalshiSleeveOpen is the payload of an open command. Recipe, when set, is
// the identity (SHA-256) of the Kalshi recipe the cycle runs in the sleeve.
type KalshiSleeveOpen struct {
	Label         string `json:"label"`
	CapitalMicros int64  `json:"capital_micros"`
	Recipe        string `json:"recipe,omitempty"`
}

// KalshiBookCommand is one append-only log entry. Seq is assigned by the
// store. Evidence holds the SHA-256 of each source record the command used.
type KalshiBookCommand struct {
	Seq      int64           `json:"seq"`
	Kind     string          `json:"kind"`
	Sleeve   string          `json:"sleeve,omitempty"`
	At       time.Time       `json:"at"`
	Evidence []string        `json:"evidence"`
	Payload  json.RawMessage `json:"payload"`
}

// KalshiBookLog is a book with its sleeves and every command, in order. Its
// Version is the number of commands; a writer names it when appending.
type KalshiBookLog struct {
	Book     KalshiBook          `json:"book"`
	Sleeves  []KalshiBookSleeve  `json:"sleeves"`
	Commands []KalshiBookCommand `json:"commands"`
	Version  int64               `json:"version"`
}

// KalshiPaperBookStore keeps Kalshi paper books. Replay and trading rules live
// in internal/kalshi; the store checks structure and the expected version.
type KalshiPaperBookStore interface {
	CreateKalshiBook(context.Context, KalshiBook) (KalshiBook, error)
	KalshiBookLog(context.Context, string) (KalshiBookLog, error)
	AppendKalshiBookCommands(context.Context, string, int64, []KalshiBookCommand) (int64, error)
}

var (
	_ KalshiPaperBookStore = (*Memory)(nil)
	_ KalshiPaperBookStore = (*Postgres)(nil)
)

type kalshiPaperBookState struct {
	book     KalshiBook
	sleeves  []KalshiBookSleeve
	commands []KalshiBookCommand
}

func validKalshiBook(b KalshiBook) bool {
	return kalshiTicker.MatchString(b.ID) && b.InitialMicros > 0 && b.InitialMicros <= kalshiBookMaxMicros
}

func cloneKalshiCommand(c KalshiBookCommand) KalshiBookCommand {
	c.Evidence = slices.Clone(c.Evidence)
	c.Payload = bytes.Clone(c.Payload)
	return c
}

// validateKalshiBookBatch checks a batch against the book's sleeves and
// returns the normalized commands and the sleeves the batch opens.
func validateKalshiBookBatch(book KalshiBook, sleeves []KalshiBookSleeve, version int64, cmds []KalshiBookCommand) ([]KalshiBookCommand, []KalshiBookSleeve, error) {
	if len(cmds) == 0 || len(cmds) > kalshiBookMaxBatch || version < 0 {
		return nil, nil, fmt.Errorf("%w: command batch must hold 1 to %d commands", ErrInvalidKalshiRecord, kalshiBookMaxBatch)
	}
	open := map[string]bool{}
	allocated := int64(0)
	for _, s := range sleeves {
		open[s.ID] = true
		allocated += s.CapitalMicros
	}
	out := make([]KalshiBookCommand, len(cmds))
	opened := []KalshiBookSleeve{}
	for i, c := range cmds {
		c = cloneKalshiCommand(c)
		c.Seq = version + int64(i) + 1
		c.At = c.At.UTC().Truncate(time.Microsecond)
		if c.At.IsZero() || len(c.Payload) > kalshiBookMaxPayload || len(c.Evidence) > kalshiBookMaxEvidence {
			return nil, nil, fmt.Errorf("%w: command %d clock, payload or evidence", ErrInvalidKalshiRecord, c.Seq)
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(c.Payload, &object) != nil || object == nil {
			return nil, nil, fmt.Errorf("%w: command %d payload must be a JSON object", ErrInvalidKalshiRecord, c.Seq)
		}
		if c.Evidence == nil {
			c.Evidence = []string{}
		}
		for _, h := range c.Evidence {
			if !kalshiEvidenceHash.MatchString(h) {
				return nil, nil, fmt.Errorf("%w: command %d evidence must be SHA-256 hex", ErrInvalidKalshiRecord, c.Seq)
			}
		}
		switch c.Kind {
		case KalshiBookPause, KalshiBookResume:
			if c.Sleeve != "" {
				return nil, nil, fmt.Errorf("%w: %s applies to the whole book", ErrInvalidKalshiRecord, c.Kind)
			}
			out[i] = c
			continue
		case KalshiBookOpen, KalshiBookOrder, KalshiBookCancel, KalshiBookFill, KalshiBookExpiry, KalshiBookSettlement:
		default:
			return nil, nil, fmt.Errorf("%w: unknown command kind %q", ErrInvalidKalshiRecord, c.Kind)
		}
		if !kalshiTicker.MatchString(c.Sleeve) {
			return nil, nil, fmt.Errorf("%w: command %d needs a sleeve", ErrInvalidKalshiRecord, c.Seq)
		}
		if (c.Kind == KalshiBookOrder || c.Kind == KalshiBookFill || c.Kind == KalshiBookSettlement) && len(c.Evidence) == 0 {
			return nil, nil, fmt.Errorf("%w: %s command needs evidence hashes", ErrInvalidKalshiRecord, c.Kind)
		}
		if c.Kind != KalshiBookOpen {
			if !open[c.Sleeve] {
				return nil, nil, fmt.Errorf("%w: sleeve %q is not open", ErrInvalidKalshiRecord, c.Sleeve)
			}
			out[i] = c
			continue
		}
		var o KalshiSleeveOpen
		if json.Unmarshal(c.Payload, &o) != nil || !slices.Contains([]string{KalshiSleeveRehearsal, KalshiSleeveTrial, KalshiSleevePromoted}, o.Label) || o.CapitalMicros <= 0 || o.CapitalMicros > book.InitialMicros-allocated {
			return nil, nil, fmt.Errorf("%w: open needs a label and capital within the unallocated balance", ErrInvalidKalshiRecord)
		}
		if o.Recipe != "" && !kalshiEvidenceHash.MatchString(o.Recipe) {
			return nil, nil, fmt.Errorf("%w: open names a recipe that is not a SHA-256 identity", ErrInvalidKalshiRecord)
		}
		if open[c.Sleeve] {
			return nil, nil, fmt.Errorf("%w: sleeve %q is already open", ErrInvalidKalshiRecord, c.Sleeve)
		}
		open[c.Sleeve] = true
		allocated += o.CapitalMicros
		opened = append(opened, KalshiBookSleeve{ID: c.Sleeve, Label: o.Label, CapitalMicros: o.CapitalMicros, OpenedSeq: c.Seq})
		out[i] = c
	}
	return out, opened, nil
}

// CreateKalshiBook creates a paper book, or returns the same book again.
func (m *Memory) CreateKalshiBook(ctx context.Context, b KalshiBook) (KalshiBook, error) {
	if err := ctx.Err(); err != nil {
		return KalshiBook{}, err
	}
	if !validKalshiBook(b) {
		return KalshiBook{}, ErrInvalidKalshiRecord
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.kalshiPaperBooks[b.ID]; ok {
		if old.book.InitialMicros != b.InitialMicros {
			return KalshiBook{}, ErrKalshiBookConflict
		}
		return old.book, nil
	}
	if m.kalshiPaperBooks == nil {
		m.kalshiPaperBooks = map[string]*kalshiPaperBookState{}
	}
	b.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
	m.kalshiPaperBooks[b.ID] = &kalshiPaperBookState{book: b}
	return b, nil
}

// KalshiBookLog returns a detached copy of a book's log.
func (m *Memory) KalshiBookLog(ctx context.Context, id string) (KalshiBookLog, error) {
	if err := ctx.Err(); err != nil {
		return KalshiBookLog{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kalshiLogLocked(id)
}

func (m *Memory) kalshiLogLocked(id string) (KalshiBookLog, error) {
	s, ok := m.kalshiPaperBooks[id]
	if !ok {
		return KalshiBookLog{}, ErrKalshiBookNotFound
	}
	log := KalshiBookLog{Book: s.book, Sleeves: slices.Clone(s.sleeves), Commands: make([]KalshiBookCommand, len(s.commands)), Version: int64(len(s.commands))}
	if log.Sleeves == nil {
		log.Sleeves = []KalshiBookSleeve{}
	}
	for i, c := range s.commands {
		log.Commands[i] = cloneKalshiCommand(c)
	}
	return log, nil
}

// AppendKalshiBookCommands appends a batch at the version the writer read.
func (m *Memory) AppendKalshiBookCommands(ctx context.Context, id string, version int64, cmds []KalshiBookCommand) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.kalshiPaperBooks[id]
	if !ok {
		return 0, ErrKalshiBookNotFound
	}
	if version != int64(len(s.commands)) {
		return 0, ErrKalshiBookConflict
	}
	out, opened, err := validateKalshiBookBatch(s.book, s.sleeves, version, cmds)
	if err != nil {
		return 0, err
	}
	s.sleeves = append(s.sleeves, opened...)
	s.commands = append(s.commands, out...)
	return int64(len(s.commands)), nil
}

// CreateKalshiBook creates a paper book, or returns the same book again.
func (p *Postgres) CreateKalshiBook(ctx context.Context, b KalshiBook) (KalshiBook, error) {
	if !validKalshiBook(b) {
		return KalshiBook{}, ErrInvalidKalshiRecord
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO mantik_kalshi_books(id,initial_micros,created_at) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, b.ID, b.InitialMicros, time.Now().UTC()); err != nil {
		return KalshiBook{}, err
	}
	old, err := kalshiBookRow(ctx, p.pool, b.ID, false)
	if err != nil {
		return KalshiBook{}, err
	}
	if old.InitialMicros != b.InitialMicros {
		return KalshiBook{}, ErrKalshiBookConflict
	}
	return old, nil
}

func kalshiBookRow(ctx context.Context, q cappedQuery, id string, lock bool) (KalshiBook, error) {
	sql := `SELECT id,initial_micros,created_at FROM mantik_kalshi_books WHERE id=$1`
	if lock {
		sql += ` FOR UPDATE`
	}
	var b KalshiBook
	err := q.QueryRow(ctx, sql, id).Scan(&b.ID, &b.InitialMicros, &b.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return KalshiBook{}, ErrKalshiBookNotFound
	}
	b.CreatedAt = b.CreatedAt.UTC()
	return b, err
}

func kalshiBookSleeves(ctx context.Context, q cappedQuery, id string) ([]KalshiBookSleeve, error) {
	rows, err := q.Query(ctx, `SELECT sleeve_id,label,capital_micros,opened_seq FROM mantik_kalshi_book_sleeves WHERE book_id=$1 ORDER BY opened_seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiBookSleeve{}
	for rows.Next() {
		var s KalshiBookSleeve
		if err := rows.Scan(&s.ID, &s.Label, &s.CapitalMicros, &s.OpenedSeq); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// KalshiBookLog reads a book, its sleeves and its commands in order.
func (p *Postgres) KalshiBookLog(ctx context.Context, id string) (KalshiBookLog, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return KalshiBookLog{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	return readKalshiLog(ctx, tx, id, false)
}

func readKalshiLog(ctx context.Context, tx pgx.Tx, id string, lock bool) (KalshiBookLog, error) {
	book, err := kalshiBookRow(ctx, tx, id, lock)
	if err != nil {
		return KalshiBookLog{}, err
	}
	sleeves, err := kalshiBookSleeves(ctx, tx, id)
	if err != nil {
		return KalshiBookLog{}, err
	}
	rows, err := tx.Query(ctx, `SELECT seq,kind,coalesce(sleeve_id,''),at,evidence,payload::text FROM mantik_kalshi_book_commands WHERE book_id=$1 ORDER BY seq`, id)
	if err != nil {
		return KalshiBookLog{}, err
	}
	defer rows.Close()
	log := KalshiBookLog{Book: book, Sleeves: sleeves, Commands: []KalshiBookCommand{}}
	for rows.Next() {
		var c KalshiBookCommand
		var payload string
		if err := rows.Scan(&c.Seq, &c.Kind, &c.Sleeve, &c.At, &c.Evidence, &payload); err != nil {
			return KalshiBookLog{}, err
		}
		c.At = c.At.UTC()
		c.Payload = json.RawMessage(payload)
		if c.Seq != int64(len(log.Commands))+1 {
			return KalshiBookLog{}, fmt.Errorf("%w: command log has a gap at %d", ErrInvalidKalshiRecord, c.Seq)
		}
		log.Commands = append(log.Commands, c)
	}
	if err := rows.Err(); err != nil {
		return KalshiBookLog{}, err
	}
	log.Version = int64(len(log.Commands))
	return log, nil
}

// AppendKalshiBookCommands locks the book and appends a batch only when the
// book is still at the version the writer read.
func (p *Postgres) AppendKalshiBookCommands(ctx context.Context, id string, version int64, cmds []KalshiBookCommand) (int64, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	book, err := kalshiBookRow(ctx, tx, id, true)
	if err != nil {
		return 0, err
	}
	var current int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(seq),0) FROM mantik_kalshi_book_commands WHERE book_id=$1`, id).Scan(&current); err != nil {
		return 0, err
	}
	if current != version {
		return 0, ErrKalshiBookConflict
	}
	sleeves, err := kalshiBookSleeves(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	out, opened, err := validateKalshiBookBatch(book, sleeves, version, cmds)
	if err != nil {
		return 0, err
	}
	for _, s := range opened {
		if _, err := tx.Exec(ctx, `INSERT INTO mantik_kalshi_book_sleeves(book_id,sleeve_id,label,capital_micros,opened_seq) VALUES($1,$2,$3,$4,$5)`, id, s.ID, s.Label, s.CapitalMicros, s.OpenedSeq); err != nil {
			return 0, kalshiBookWriteError(err)
		}
	}
	for _, c := range out {
		var sleeve any
		if c.Sleeve != "" {
			sleeve = c.Sleeve
		}
		if _, err := tx.Exec(ctx, `INSERT INTO mantik_kalshi_book_commands(book_id,seq,kind,sleeve_id,at,evidence,payload) VALUES($1,$2,$3,$4,$5,$6,$7::jsonb)`, id, c.Seq, c.Kind, sleeve, c.At, c.Evidence, string(c.Payload)); err != nil {
			return 0, kalshiBookWriteError(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, kalshiBookWriteError(err)
	}
	return version + int64(len(out)), nil
}

func kalshiBookWriteError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrKalshiBookConflict
	}
	return err
}
