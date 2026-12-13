package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// PaperBookKind names the durable paper book report.
const PaperBookKind = "kalshi_paper_book"

// ErrPaperBookStale means the book changed since it was read; reload it.
var ErrPaperBookStale = errors.New("paper book changed since it was read; reload it")

// ErrPaperBookPaused refuses new orders and quotes while the owner has paused the book.
var ErrPaperBookPaused = errors.New("paper book is paused")

// PaperBookStore keeps the command log. Postgres and Memory implement it.
type PaperBookStore interface {
	KalshiBookLog(context.Context, string) (storage.KalshiBookLog, error)
	AppendKalshiBookCommands(context.Context, string, int64, []storage.KalshiBookCommand) (int64, error)
}

// PaperBook is a durable Kalshi paper book: a paper balance split into
// labelled sleeves, each a NotionalBook. It is rebuilt by replaying the stored
// command log. Each change is held as pending commands until Save appends
// them at the version this book was read at; a concurrent writer that saved
// first makes Save fail with ErrPaperBookStale.
type PaperBook struct {
	id        string
	initial   int64
	version   int64
	paused    bool
	order     []string
	sleeves   map[string]*paperSleeve
	pending   []storage.KalshiBookCommand
	stale     bool
	lastPause time.Time
}

type paperSleeve struct {
	label   string
	capital int64
	book    *NotionalBook
}

// PaperSleeveReport is one sleeve's notional report and its credit status.
type PaperSleeveReport struct {
	ID            string         `json:"id"`
	Label         string         `json:"label"`
	CapitalMicros int64          `json:"capital_micros"`
	EarnsCredit   bool           `json:"earns_credit"`
	Credit        string         `json:"credit"`
	Report        NotionalReport `json:"report"`
}

// PaperBookReport shows a paper book by sleeve. Like NotionalReport it has no
// return field and is never included in SPY comparisons.
type PaperBookReport struct {
	Kind              string              `json:"kind"`
	BookID            string              `json:"book_id"`
	Version           int64               `json:"version"`
	Paused            bool                `json:"paused"`
	IncludedInSPY     bool                `json:"included_in_spy"`
	SimulationVersion string              `json:"simulation_version"`
	InitialMicros     int64               `json:"initial_micros"`
	UnallocatedMicros int64               `json:"unallocated_micros"`
	Sleeves           []PaperSleeveReport `json:"sleeves"`
}

type paperOrder struct {
	Order SimOrder     `json:"order"`
	At    time.Time    `json:"at"`
	Fills int          `json:"fills"`
	Maker *MakerIntent `json:"maker,omitempty"`
}

type paperFill struct {
	Fill SimFill `json:"fill"`
}

type paperCancel struct {
	OrderID string    `json:"order_id"`
	At      time.Time `json:"at"`
}

type paperClock struct {
	At time.Time `json:"at"`
}

type paperSettlement struct {
	MarketTicker string    `json:"market_ticker"`
	Yes          bool      `json:"yes"`
	SettledAt    time.Time `json:"settled_at"`
	ObservedAt   time.Time `json:"observed_at"`
	SHA256       string    `json:"sha256"`
	At           time.Time `json:"at"`
}

// LoadPaperBook replays a stored log through NotionalBook.
func LoadPaperBook(log storage.KalshiBookLog) (*PaperBook, error) {
	p := &PaperBook{id: log.Book.ID, initial: log.Book.InitialMicros, sleeves: map[string]*paperSleeve{}}
	cmds := log.Commands
	for i := 0; i < len(cmds); i++ {
		c := cmds[i]
		if c.Seq != int64(i+1) {
			return nil, fmt.Errorf("paper book %s: command %d out of sequence", p.id, c.Seq)
		}
		used, err := p.replay(c, cmds[i+1:])
		if err != nil {
			return nil, fmt.Errorf("paper book %s: command %d (%s): %w", p.id, c.Seq, c.Kind, err)
		}
		i += used
	}
	p.version = int64(len(cmds))
	if p.version != log.Version {
		return nil, errors.New("paper book log version does not match its commands")
	}
	return p, nil
}

// OpenPaperBook reads and replays one stored book.
func OpenPaperBook(ctx context.Context, store PaperBookStore, id string) (*PaperBook, error) {
	log, err := store.KalshiBookLog(ctx, id)
	if err != nil {
		return nil, err
	}
	return LoadPaperBook(log)
}

func decodePayload(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return errors.New("invalid command payload")
	}
	return nil
}

// replay applies one command; an order consumes the fill commands after it
// and returns how many it used.
func (p *PaperBook) replay(c storage.KalshiBookCommand, rest []storage.KalshiBookCommand) (int, error) {
	if c.Kind == storage.KalshiBookPause || c.Kind == storage.KalshiBookResume {
		var v paperClock
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		return 0, p.applyPause(c.Kind == storage.KalshiBookPause, v.At)
	}
	if c.Kind == storage.KalshiBookOpen {
		var v storage.KalshiSleeveOpen
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		return 0, p.applyOpen(c.Sleeve, v.Label, v.CapitalMicros, c.At)
	}
	s, ok := p.sleeves[c.Sleeve]
	if !ok {
		return 0, errors.New("sleeve is not open")
	}
	switch c.Kind {
	case storage.KalshiBookOrder:
		var v paperOrder
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		if v.Maker != nil {
			if v.Fills != 0 || v.Maker.Order != v.Order || !v.At.Equal(v.Order.At) || !slices.Equal(c.Evidence, makerEvidence(*v.Maker)) {
				return 0, errors.New("maker order payload differs from its evidence")
			}
			return 0, s.book.restoreMaker(*v.Maker)
		}
		if v.Fills < 0 || v.Fills > len(rest) || len(c.Evidence) != 4 {
			return 0, errors.New("order is missing its fills or evidence")
		}
		fills := make([]SimFill, 0, v.Fills)
		for _, f := range rest[:v.Fills] {
			var pf paperFill
			if f.Kind != storage.KalshiBookFill || f.Sleeve != c.Sleeve || decodePayload(f.Payload, &pf) != nil {
				return 0, errors.New("order fills do not follow it")
			}
			if !slices.Equal(f.Evidence, fillEvidence(pf.Fill)) || pf.Fill.SourceSHA256 != c.Evidence[3] || pf.Fill.FeeSourceSHA256 != c.Evidence[1]+"/"+c.Evidence[2] {
				return 0, errors.New("fill evidence differs from its order")
			}
			fills = append(fills, pf.Fill)
		}
		return v.Fills, s.book.replayOrder(v.Order, v.At, fills)
	case storage.KalshiBookFill:
		return 0, errors.New("fill without its order")
	case storage.KalshiBookCancel:
		var v paperCancel
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		q, ok := s.book.makers[v.OrderID]
		if !ok || !slices.Equal(c.Evidence, makerEvidence(q)) {
			return 0, errors.New("cancel evidence differs from its quote")
		}
		return 0, s.book.CancelMaker(v.OrderID, v.At)
	case storage.KalshiBookExpiry:
		var v paperClock
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		return 0, s.book.ExpireMakers(v.At)
	case storage.KalshiBookSettlement:
		var v paperSettlement
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		if !slices.Equal(c.Evidence, []string{v.SHA256}) || v.ObservedAt.After(v.At) || v.SettledAt.After(v.ObservedAt) || v.SettledAt.IsZero() {
			return 0, errors.New("settlement payload differs from its evidence")
		}
		return 0, s.book.applySettlement(v.MarketTicker, v.Yes, v.At)
	}
	return 0, fmt.Errorf("unknown command kind %q", c.Kind)
}

func (p *PaperBook) applyPause(pause bool, at time.Time) error {
	if p.paused == pause {
		return errors.New("book is already in that state")
	}
	if at.IsZero() || at.Before(p.lastPause) {
		return errors.New("pause clock moved backward")
	}
	p.paused, p.lastPause = pause, at
	return nil
}

func (p *PaperBook) unallocated() int64 {
	sum := int64(0)
	for _, s := range p.sleeves {
		sum += s.capital
	}
	return p.initial - sum
}

func (p *PaperBook) applyOpen(id, label string, capital int64, at time.Time) error {
	if _, ok := p.sleeves[id]; ok || id == "" {
		return errors.New("sleeve is already open")
	}
	if !slices.Contains([]string{storage.KalshiSleeveRehearsal, storage.KalshiSleeveTrial, storage.KalshiSleevePromoted}, label) {
		return errors.New("sleeve label must be rehearsal, trial or promoted")
	}
	if capital <= 0 || capital > p.unallocated() {
		return errors.New("sleeve capital must fit the unallocated paper balance")
	}
	if at.IsZero() {
		return errors.New("sleeve needs an open time")
	}
	book, err := NewNotionalBook(capital)
	if err != nil {
		return err
	}
	p.sleeves[id] = &paperSleeve{label: label, capital: capital, book: book}
	p.order = append(p.order, id)
	return nil
}

func makerEvidence(q MakerIntent) []string {
	return []string{q.MarketSHA256, q.EventSHA256, q.BookSHA256, q.CalibrationSHA256, q.PredictionID}
}

func fillEvidence(f SimFill) []string {
	fee := []string{f.FeeSourceSHA256}
	for i := range f.FeeSourceSHA256 {
		if f.FeeSourceSHA256[i] == '/' {
			fee = []string{f.FeeSourceSHA256[:i], f.FeeSourceSHA256[i+1:]}
			break
		}
	}
	return append([]string{f.SourceSHA256}, fee...)
}

func command(kind, sleeve string, at time.Time, evidence []string, payload any) (storage.KalshiBookCommand, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return storage.KalshiBookCommand{}, err
	}
	if evidence == nil {
		evidence = []string{}
	}
	return storage.KalshiBookCommand{Kind: kind, Sleeve: sleeve, At: at, Evidence: evidence, Payload: raw}, nil
}

func (p *PaperBook) writable() error {
	if p.stale {
		return ErrPaperBookStale
	}
	return nil
}

func (p *PaperBook) sleeve(id string) (*paperSleeve, error) {
	if err := p.writable(); err != nil {
		return nil, err
	}
	s, ok := p.sleeves[id]
	if !ok {
		return nil, errors.New("sleeve is not open")
	}
	return s, nil
}

// ID returns the book ID.
func (p *PaperBook) ID() string { return p.id }

// Version is the stored version this book was read at, plus saved commands.
func (p *PaperBook) Version() int64 { return p.version }

// Paused reports the owner's pause.
func (p *PaperBook) Paused() bool { return p.paused }

// OpenSleeve funds a labelled sleeve from the unallocated paper balance.
func (p *PaperBook) OpenSleeve(id, label string, capitalMicros int64, at time.Time) error {
	if err := p.writable(); err != nil {
		return err
	}
	c, err := command(storage.KalshiBookOpen, id, at, nil, storage.KalshiSleeveOpen{Label: label, CapitalMicros: capitalMicros})
	if err != nil {
		return err
	}
	if err := p.applyOpen(id, label, capitalMicros, at); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// Pause stops new orders and quotes until Resume. Cancels, expiry and
// settlement still apply.
func (p *PaperBook) Pause(at time.Time) error { return p.setPaused(true, at) }

// Resume lifts the owner's pause.
func (p *PaperBook) Resume(at time.Time) error { return p.setPaused(false, at) }

func (p *PaperBook) setPaused(pause bool, at time.Time) error {
	if err := p.writable(); err != nil {
		return err
	}
	kind := storage.KalshiBookResume
	if pause {
		kind = storage.KalshiBookPause
	}
	c, err := command(kind, "", at, nil, paperClock{at})
	if err != nil {
		return err
	}
	if err := p.applyPause(pause, at); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// Execute runs a taker order in one sleeve and records the order and each fill.
// Repeating an executed order returns its fills and records nothing.
func (p *PaperBook) Execute(ctx context.Context, store SimulationStore, sleeve string, o SimOrder, at time.Time, event EventObservation) ([]SimFill, error) {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return nil, err
	}
	if _, seen := s.book.orders[o.ID]; seen {
		return s.book.Execute(ctx, store, o, at, event)
	}
	if p.paused {
		return nil, ErrPaperBookPaused
	}
	var evidence orderEvidence
	fills, err := s.book.execute(ctx, store, o, at, event, &evidence)
	if err != nil {
		return nil, err
	}
	cmds := make([]storage.KalshiBookCommand, 0, len(fills)+1)
	c, err := command(storage.KalshiBookOrder, sleeve, at, evidence.hashes(), paperOrder{Order: o, At: at, Fills: len(fills)})
	cmds = append(cmds, c)
	for _, f := range fills {
		if err != nil {
			break
		}
		c, err = command(storage.KalshiBookFill, sleeve, f.At, fillEvidence(f), paperFill{f})
		cmds = append(cmds, c)
	}
	if err != nil {
		p.stale = true // the sleeve changed but its commands could not be recorded
		return nil, err
	}
	p.pending = append(p.pending, cmds...)
	return fills, nil
}

// PlaceWeatherMaker places a maker quote in one sleeve and records it as an
// order. An abstention records nothing. Maker quotes never fill yet.
func (p *PaperBook) PlaceWeatherMaker(ctx context.Context, store WeatherTradingStore, sleeve, id, ticker, predictionID string, at time.Time, event EventObservation, policy MakerPolicy) (MakerDecision, error) {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return MakerDecision{}, err
	}
	_, seen := s.book.makers[id]
	if !seen && p.paused {
		return MakerDecision{}, ErrPaperBookPaused
	}
	d, err := s.book.PlaceWeatherMaker(ctx, store, id, ticker, predictionID, at, event, policy)
	if err != nil || seen || d.Intent == nil {
		return d, err
	}
	c, err := command(storage.KalshiBookOrder, sleeve, at, makerEvidence(*d.Intent), paperOrder{Order: d.Intent.Order, At: at, Maker: d.Intent})
	if err != nil {
		p.stale = true
		return MakerDecision{}, err
	}
	p.pending = append(p.pending, c)
	return d, nil
}

// CancelMaker withdraws one active quote in a sleeve.
func (p *PaperBook) CancelMaker(sleeve, id string, at time.Time) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	q, ok := s.book.makers[id]
	if !ok {
		return errors.New("no active maker quote")
	}
	c, err := command(storage.KalshiBookCancel, sleeve, at, makerEvidence(q), paperCancel{id, at})
	if err != nil {
		return err
	}
	if err := s.book.CancelMaker(id, at); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// ExpireMakers ends a sleeve's elapsed quotes.
func (p *PaperBook) ExpireMakers(sleeve string, at time.Time) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	c, err := command(storage.KalshiBookExpiry, sleeve, at, nil, paperClock{at})
	if err != nil {
		return err
	}
	if err := s.book.ExpireMakers(at); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// Settle pays a sleeve's position in one market from Kalshi's official
// result. Settling an already settled market records nothing.
func (p *PaperBook) Settle(ctx context.Context, store SettlementReader, sleeve, ticker string, at time.Time) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	_, done := s.book.settlements[ticker]
	var rows []storage.KalshiWeatherSettlement
	if err := s.book.Settle(ctx, settlementCapture{store, &rows}, ticker, at); err != nil || done {
		return err
	}
	for _, r := range rows {
		if r.MarketTicker == ticker {
			c, err := command(storage.KalshiBookSettlement, sleeve, at, []string{r.SHA256}, paperSettlement{r.MarketTicker, r.Yes, r.SettledAt, r.ObservedAt, r.SHA256, at})
			if err != nil {
				p.stale = true
				return err
			}
			p.pending = append(p.pending, c)
			return nil
		}
	}
	p.stale = true
	return errors.New("settled market has no retained result")
}

// settlementCapture keeps the rows Settle read, to record the one it used.
type settlementCapture struct {
	SettlementReader
	rows *[]storage.KalshiWeatherSettlement
}

func (c settlementCapture) KalshiWeatherSettlements(ctx context.Context, at time.Time) ([]storage.KalshiWeatherSettlement, error) {
	rows, err := c.SettlementReader.KalshiWeatherSettlements(ctx, at)
	*c.rows = rows
	return rows, err
}

// Pending returns the commands not yet saved.
func (p *PaperBook) Pending() []storage.KalshiBookCommand { return slices.Clone(p.pending) }

// Save appends pending commands at the version this book was read at. When
// another writer saved first it returns ErrPaperBookStale and the book must be
// reloaded; its in-memory state no longer matches the store.
func (p *PaperBook) Save(ctx context.Context, store PaperBookStore) error {
	if err := p.writable(); err != nil {
		return err
	}
	if len(p.pending) == 0 {
		return nil
	}
	version, err := store.AppendKalshiBookCommands(ctx, p.id, p.version, p.pending)
	if errors.Is(err, storage.ErrKalshiBookConflict) {
		p.stale = true
		return ErrPaperBookStale
	}
	if err != nil {
		p.stale = true
		return err
	}
	p.version, p.pending = version, nil
	return nil
}

// Report shows the book by sleeve, in the order sleeves were opened.
func (p *PaperBook) Report() PaperBookReport {
	r := PaperBookReport{Kind: PaperBookKind, BookID: p.id, Version: p.version, Paused: p.paused, SimulationVersion: SimulationVersion, InitialMicros: p.initial, UnallocatedMicros: p.unallocated(), Sleeves: []PaperSleeveReport{}}
	for _, id := range p.order {
		s := p.sleeves[id]
		sr := PaperSleeveReport{ID: id, Label: s.label, CapitalMicros: s.capital, EarnsCredit: s.label != storage.KalshiSleeveRehearsal, Report: s.book.Report()}
		switch s.label {
		case storage.KalshiSleeveRehearsal:
			sr.Credit = "none: a rehearsal sleeve earns no credit"
		case storage.KalshiSleeveTrial:
			sr.Credit = "forward trial: credit only from its assessment"
		default:
			sr.Credit = "promoted: passed its forward trial"
		}
		r.Sleeves = append(r.Sleeves, sr)
	}
	return r
}

// DollarsMicros parses a non-negative decimal dollar amount, such as "250"
// or "12.50", into microdollars.
func DollarsMicros(text string) (int64, error) { return micros(text) }
