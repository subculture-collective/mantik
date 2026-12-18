package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// EntryEvidence identifies the retained sources for a single funded buy.
type EntryEvidence struct {
	EventTicker, CloseTime, MarketSHA256, SeriesSHA256, EventSHA256, BookSHA256 string
	MarketAt, BookAt                                                            time.Time
	BidMicros, AskMicros, AskQuantity                                           int64
}

var errEntry = errors.New("invalid or stale Kalshi portfolio entry")

// ErrPortfolioBookCap distinguishes a replayable intent that exceeds the
// simulator's native exposure ceiling from missing or stale market data.
var ErrPortfolioBookCap = fmt.Errorf("%w: book_cap", errEntry)

// CheckPortfolioEntry replays a single recipe decision against the bound
// sleeve. Only a promoted sleeve without an automatic recipe can use it.
func (p *PaperBook) CheckPortfolioEntry(ctx context.Context, store CycleStore, sleeve string, recipe Recipe, d RecipeDecision, at time.Time) (EntryEvidence, error) {
	var none EntryEvidence
	s := p.sleeves[sleeve]
	if s == nil || len(p.sleeves) != 1 || s.label != storage.KalshiSleevePromoted || s.recipe != "" || p.paused || len(d.Intents) != 1 || recipe == nil {
		return none, errEntry
	}
	in := d.Intents[0]
	o := in.Order
	if o.At.After(at) || o.Action != "buy" || o.At.Before(s.book.last) || d.Subject != o.MarketTicker {
		return none, errEntry
	}
	// Never issue a second entry for the same resting or held market,
	// or re-key an intent the ordinary cycle has already processed.
	if _, ok := s.book.orders[o.ID]; ok {
		return none, errEntry
	}
	for _, q := range s.book.makers {
		if q.Order.ID == o.ID || q.RecipeOrderID == o.ID || q.Active && q.Order.MarketTicker == o.MarketTicker {
			return none, errEntry
		}
	}
	state := s.book.SleeveState()
	if state.Positions[o.MarketTicker+"/yes"] != 0 || state.Positions[o.MarketTicker+"/no"] != 0 || slices.Contains(state.Settled, o.MarketTicker) {
		return none, errEntry
	}
	markets, err := store.KalshiMarketsAsOf(ctx, o.At)
	if err != nil {
		return none, err
	}
	all := map[string]storage.KalshiMarket{}
	for _, m := range markets {
		all[m.Ticker] = m
	}
	snap, err := readCycleSnapshot(ctx, store, []Recipe{recipe}, all, o.At)
	if err != nil {
		return none, err
	}
	spec := recipe.Spec()
	if reason := snap.stale(spec, at); reason != "" {
		return none, fmt.Errorf("%w: %s", errEntry, reason)
	}
	snap.base.Sleeve = state
	rows, err := RunRecipe(recipe, snap.base)
	if err != nil {
		return none, err
	}
	if !slices.ContainsFunc(rows, func(row RecipeDecision) bool { return reflect.DeepEqual(row, d) }) {
		return none, errEntry
	}
	x := newCycleExposure(all)
	x.addState(sleeve, state)
	if reason := x.refuse(sleeve, spec.Safety, int64(float64(p.initial)*DefaultBookRiskFraction), d.Intents); reason != "" {
		if reason == "book_cap" {
			return none, ErrPortfolioBookCap
		}
		return none, fmt.Errorf("%w: %s", errEntry, reason)
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return none, err
	}
	local := at.In(zone)
	loss := -s.book.realizedSince(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone))
	if loss >= min(spec.Safety.DailyLossBrakeMicros, int64(float64(p.initial)*DefaultBookLossBrakeFraction)) {
		return none, errEntry
	}
	return s.book.entryEvidence(snap, in, spec.Safety, at)
}

func (s *NotionalBook) entryEvidence(snap *cycleSnapshot, in RecipeIntent, safety SafetyConditions, at time.Time) (EntryEvidence, error) {
	var none EntryEvidence
	o := in.Order
	m := snap.all[o.MarketTicker]
	b := snap.books[o.MarketTicker]
	event := snap.events[m.EventTicker]
	mult, err := simulationFee(m, event.EventObservation, at)
	if err != nil {
		return none, err
	}
	if simHash(m.Original) != m.SHA256 || simHash(m.SeriesOriginal) != m.SeriesSHA256 || checkMarketPage(m) != nil ||
		simHash(b.Original) != b.SHA256 || at.Sub(m.ObservedAt) > safety.MaxMarketAge || at.Sub(b.ObservedAt) > safety.MaxBookAge {
		return none, errEntry
	}
	if q := in.Maker; q != nil && (q.Order != o || !q.Active || !q.PostOnly || q.FilledContracts != 0 ||
		q.ReservedMicros != in.ReservedMicros || q.FeeBoundMicros != in.FeeBoundMicros || !q.ExpiresAt.Equal(in.ExpiresAt) ||
		q.MarketSHA256 != m.SHA256 || q.BookSHA256 != b.SHA256 || q.EventSHA256 != event.SHA256 || q.FeeSourceSHA256 != m.SeriesSHA256+"/"+event.SHA256) {
		return none, errEntry
	}
	var raw struct {
		Book json.RawMessage `json:"orderbook_fp"`
	}
	var original, normalized any
	if json.Unmarshal([]byte(b.Original), &raw) != nil || json.Unmarshal(raw.Book, &original) != nil ||
		json.Unmarshal(b.Book, &normalized) != nil || !reflect.DeepEqual(original, normalized) {
		return none, errEntry
	}
	bid, opp, err := bookBids(b)
	if o.Side == "no" {
		bid, opp = opp, bid
	}
	if err != nil || bid.price == 0 || opp.price == 0 || bid.price+opp.price >= dollarMicros {
		return none, errEntry
	}
	limit, err := micros(o.Limit)
	if err != nil || !in.PostOnly && limit != dollarMicros-opp.price {
		return none, errEntry
	}
	fee, err := takerFee(limit, 1, mult)
	if err != nil || in.FeeBoundMicros < ((fee+99)/100*100)*o.Contracts || in.ReservedMicros-limit*o.Contracts != in.FeeBoundMicros {
		return none, errEntry
	}
	key := fmt.Sprintf("%s/%s/%d", o.MarketTicker, makerTakerSide(o.Side), opp.price)
	return EntryEvidence{m.EventTicker, m.CloseTime, m.SHA256, m.SeriesSHA256, event.SHA256, b.SHA256, m.ObservedAt, b.ObservedAt,
		bid.price, dollarMicros - opp.price, max(0, opp.qty-s.consumed[key])}, nil
}

// CheckCurrent rejects repricing, changed fee evidence and revised closes.
// The caller must obtain a new decision after a change.
func (e EntryEvidence) CheckCurrent(ctx context.Context, store CycleStore, ticker string, at time.Time) error {
	markets, err := store.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		return err
	}
	marketFound := false
	for _, m := range markets {
		if m.Ticker != ticker {
			continue
		}
		if marketFound || m.SHA256 != e.MarketSHA256 || m.SeriesSHA256 != e.SeriesSHA256 || m.EventTicker != e.EventTicker ||
			m.CloseTime != e.CloseTime || !m.ObservedAt.Equal(e.MarketAt) || checkMarketPage(m) != nil {
			return errEntry
		}
		marketFound = true
	}
	event, ok, err := store.KalshiEventAsOf(ctx, e.EventTicker, at)
	if err != nil {
		return err
	}
	if !marketFound || !ok || event.SHA256 != e.EventSHA256 {
		return errEntry
	}
	books, err := store.KalshiBooksAsOf(ctx, ticker, at)
	if err != nil {
		return err
	}
	bookFound := false
	for _, b := range books {
		if b.ObservedAt.After(e.BookAt) {
			return errEntry
		}
		if b.ObservedAt.Equal(e.BookAt) && b.SHA256 == e.BookSHA256 {
			bookFound = true
		}
	}
	if !bookFound {
		return errEntry
	}
	return nil
}
