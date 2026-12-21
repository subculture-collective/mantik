package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	recipe  string
	capital int64
	book    *NotionalBook
}

// PaperSleeveReport is one sleeve's notional report and its credit status.
type PaperSleeveReport struct {
	ID            string         `json:"id"`
	Label         string         `json:"label"`
	Recipe        string         `json:"recipe,omitempty"`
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
	Reason  string    `json:"reason,omitempty"`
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
		return 0, p.applyOpen(c.Sleeve, v.Label, v.Recipe, v.CapitalMicros, c.At)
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
		if q, ok := s.book.makers[v.Order.ID]; ok && q.Active && !q.PostOnly {
			// A resting taker intent executed by the fill pass.
			if q.Order != v.Order {
				return 0, errors.New("executed order differs from its resting intent")
			}
			q.Active = false
			s.book.makers[q.Order.ID] = q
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
		var v paperMakerFill
		if err := decodePayload(c.Payload, &v); err != nil {
			return 0, err
		}
		if v.MakerFill == nil {
			return 0, errors.New("fill without its order")
		}
		// PostgreSQL keeps the command clock to the microsecond. The payload
		// keeps the original nanoseconds.
		if !v.MakerFill.At.Truncate(time.Microsecond).Equal(c.At.Truncate(time.Microsecond)) {
			return 0, errors.New("maker fill clock differs from its command")
		}
		return 0, s.book.replayMakerFill(*v.MakerFill, c.Evidence)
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

func (p *PaperBook) applyOpen(id, label, recipe string, capital int64, at time.Time) error {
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
	p.sleeves[id] = &paperSleeve{label: label, recipe: recipe, capital: capital, book: book}
	p.order = append(p.order, id)
	return nil
}

// makerEvidence names an intent's source records. An intent placed by a
// recipe without forecasts has no calibration or prediction to name.
func makerEvidence(q MakerIntent) []string {
	out := []string{}
	for _, h := range []string{q.MarketSHA256, q.EventSHA256, q.BookSHA256, q.CalibrationSHA256, q.PredictionID} {
		if h != "" {
			out = append(out, h)
		}
	}
	return out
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

// OpenSleeve funds a labelled sleeve from the unallocated paper balance. The
// cycle runs no recipe in it.
func (p *PaperBook) OpenSleeve(id, label string, capitalMicros int64, at time.Time) error {
	return p.OpenRecipeSleeve(id, label, "", capitalMicros, at)
}

// OpenRecipeSleeve funds a labelled sleeve that runs the recipe with the
// given identity on the cycle. An empty identity runs no recipe.
func (p *PaperBook) OpenRecipeSleeve(id, label, recipe string, capitalMicros int64, at time.Time) error {
	if err := p.writable(); err != nil {
		return err
	}
	if recipe != "" && (len(recipe) != 64 || strings.Trim(recipe, "0123456789abcdef") != "") {
		return errors.New("sleeve recipe must be a recipe identity")
	}
	c, err := command(storage.KalshiBookOpen, id, at, nil, storage.KalshiSleeveOpen{Label: label, CapitalMicros: capitalMicros, Recipe: recipe})
	if err != nil {
		return err
	}
	if err := p.applyOpen(id, label, recipe, capitalMicros, at); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// Pause stops ordinary orders and quotes until Resume. Protective sales,
// cancels, expiry and settlement still apply.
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
	return p.execute(ctx, store, sleeve, o, at, event, false)
}

// ExecuteReduction allows only a covered taker sale during an entry pause.
// The caller authenticates the request against the position journal.
func (p *PaperBook) ExecuteReduction(ctx context.Context, store SimulationStore, sleeve string, o SimOrder, at time.Time, event EventObservation) ([]SimFill, error) {
	if o.Action != "sell" {
		return nil, errors.New("Kalshi reduction requires a sale")
	}
	return p.execute(ctx, store, sleeve, o, at, event, true)
}

func (p *PaperBook) execute(ctx context.Context, store SimulationStore, sleeve string, o SimOrder, at time.Time, event EventObservation, reduction bool) ([]SimFill, error) {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return nil, err
	}
	if _, seen := s.book.orders[o.ID]; seen {
		return s.book.Execute(ctx, store, o, at, event)
	}
	if p.paused && !reduction {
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
// order. An abstention records nothing. The cycle's maker fill pass fills it
// from trade prints.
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
	return p.CancelIntent(sleeve, id, "", at)
}

// CancelIntent withdraws one resting intent in a sleeve, maker or taker, and
// records why.
func (p *PaperBook) CancelIntent(sleeve, id, reason string, at time.Time) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	q, ok := s.book.makers[id]
	if !ok {
		return errors.New("no active maker quote")
	}
	c, err := command(storage.KalshiBookCancel, sleeve, at, makerEvidence(q), paperCancel{id, at, reason})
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

// SettleResult pays a sleeve's position in one market from the general table
// of official results, as Settle does from the weather table. Settling an
// already settled market records nothing; an unscored result settles
// nothing and returns ErrUnscoredResult.
func (p *PaperBook) SettleResult(ctx context.Context, store ResultReader, sleeve, ticker string, at time.Time) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	_, done := s.book.settlements[ticker]
	var r storage.KalshiResult
	if err := s.book.SettleResult(ctx, resultCapture{store, &r}, ticker, at); err != nil || done {
		return err
	}
	c, err := command(storage.KalshiBookSettlement, sleeve, at, []string{r.SHA256}, paperSettlement{r.MarketTicker, r.Outcome == storage.KalshiOutcomeYes, r.SettledAt, r.ObservedAt, r.SHA256, at})
	if err != nil {
		p.stale = true
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// resultCapture keeps the result SettleResult read, to record it.
type resultCapture struct {
	ResultReader
	row *storage.KalshiResult
}

func (c resultCapture) KalshiResultAsOf(ctx context.Context, ticker string, at time.Time) (storage.KalshiResult, bool, error) {
	r, ok, err := c.ResultReader.KalshiResultAsOf(ctx, ticker, at)
	*c.row = r
	return r, ok, err
}

// PlaceIntent records a recipe's intent in a sleeve as a resting intent and
// reserves its cash. A post-only intent is a maker quote that stays pending
// until it is cancelled, expires or its market settles. Any other intent is
// a taker intent: FillTaker executes it against the next recorded book. An
// intent without the maker policy's provenance records the market, event
// and book hashes it was decided from. Repeating a placed intent records
// nothing.
func (p *PaperBook) PlaceIntent(sleeve string, in RecipeIntent, marketSHA256, eventSHA256, bookSHA256 string) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	q := MakerIntent{MarketSHA256: marketSHA256, EventSHA256: eventSHA256, BookSHA256: bookSHA256, Order: in.Order, PostOnly: in.PostOnly, Active: true, ExpiresAt: in.ExpiresAt, ReservedMicros: in.ReservedMicros, FeeBoundMicros: in.FeeBoundMicros}
	if in.Maker != nil {
		q = *in.Maker
		if q.Order != in.Order || q.PostOnly != in.PostOnly || !q.ExpiresAt.Equal(in.ExpiresAt) || q.ReservedMicros != in.ReservedMicros || !q.Active {
			return errors.New("intent differs from its maker provenance")
		}
	}
	if old, ok := s.book.makers[q.Order.ID]; ok {
		if old.Order != q.Order {
			return errors.New("intent identity conflicts")
		}
		return nil
	}
	if _, ok := s.book.orders[q.Order.ID]; ok {
		return errors.New("intent identity conflicts")
	}
	if p.paused {
		return ErrPaperBookPaused
	}
	for _, h := range []string{q.MarketSHA256, q.EventSHA256, q.BookSHA256} {
		if len(h) != 64 {
			return errors.New("intent needs its market, event and book hashes")
		}
	}
	c, err := command(storage.KalshiBookOrder, sleeve, q.Order.At, makerEvidence(q), paperOrder{Order: q.Order, At: q.Order.At, Maker: &q})
	if err != nil {
		return err
	}
	if err := s.book.restoreMaker(q); err != nil {
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// FillTaker executes a resting taker intent as a taker order at the clock
// at, against the newest book recorded by then, and records the order and
// its fills as Execute does. The intent's reserve is released first; what
// does not fill is not kept. A failed execution leaves the intent resting.
func (p *PaperBook) FillTaker(ctx context.Context, store SimulationStore, sleeve, id string, at time.Time, event EventObservation) ([]SimFill, error) {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return nil, err
	}
	q, ok := s.book.makers[id]
	if !ok || !q.Active || q.PostOnly {
		return nil, errors.New("no resting taker intent")
	}
	if p.paused {
		return nil, ErrPaperBookPaused
	}
	q.Active = false
	s.book.makers[id] = q
	fills, err := p.Execute(ctx, store, sleeve, q.Order, at, event)
	if err != nil && !p.stale {
		q.Active = true
		s.book.makers[id] = q
	}
	return fills, err
}

// PaperSleeve names one sleeve and the recipe it runs.
type PaperSleeve struct {
	ID, Label, Recipe string
	CapitalMicros     int64
}

// Sleeves lists the book's sleeves in the order they were opened.
func (p *PaperBook) Sleeves() []PaperSleeve {
	out := make([]PaperSleeve, 0, len(p.order))
	for _, id := range p.order {
		s := p.sleeves[id]
		out = append(out, PaperSleeve{id, s.label, s.recipe, s.capital})
	}
	return out
}

// SleeveState copies one sleeve's cash, positions, resting intents and
// settled markets, as a recipe snapshot holds them.
func (p *PaperBook) SleeveState(sleeve string) (SleeveState, error) {
	s, ok := p.sleeves[sleeve]
	if !ok {
		return SleeveState{}, errors.New("sleeve is not open")
	}
	return s.book.SleeveState(), nil
}

// SleeveRealized is a sleeve's realized result in the markets settled at or
// after since: payouts and sale proceeds less purchase costs and fees.
func (p *PaperBook) SleeveRealized(sleeve string, since time.Time) (int64, error) {
	s, ok := p.sleeves[sleeve]
	if !ok {
		return 0, errors.New("sleeve is not open")
	}
	return s.book.realizedSince(since), nil
}

// InitialMicros is the book's paper balance.
func (p *PaperBook) InitialMicros() int64 { return p.initial }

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
		sr := PaperSleeveReport{ID: id, Label: s.label, Recipe: s.recipe, CapitalMicros: s.capital, EarnsCredit: s.label != storage.KalshiSleeveRehearsal, Report: s.book.Report()}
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

// CoversSale checks held-side inventory without placing or simulating a sale.
func (p *PaperBook) CoversSale(sleeve, ticker, side string, contracts int64) bool {
	s, err := p.sleeve(sleeve)
	return err == nil && s.book.coversSale(ticker+"/"+side, contracts)
}

// TakerExecution returns the immutable terms and fills of a replayed order,
// including executions with no fills. Unfilled taker quantity never rests.
func (p *PaperBook) TakerExecution(sleeve, id string) (SimOrder, time.Time, []SimFill, bool) {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return SimOrder{}, time.Time{}, nil, false
	}
	e, ok := s.book.orders[id]
	return e.order, e.at, slices.Clone(e.fills), ok
}
