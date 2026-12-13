package kalshi

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// CycleVersion names the cycle's rules.
const CycleVersion = "kalshi-cycle-v1"

const (
	// DefaultBookRiskFraction caps the whole paper book's exposure at the
	// maker policy's 5% of its paper balance.
	DefaultBookRiskFraction = 0.05
	// MaxBookRiskFraction is the most the book cap may be set to.
	MaxBookRiskFraction = 0.20
	// DefaultBookLossBrakeFraction stops new intents in every sleeve once the
	// book's realized loss today reaches 2.5% of its paper balance, the
	// recipes' own brake on a $1,000 sleeve.
	DefaultBookLossBrakeFraction = 0.025
)

// CycleStore is what one cycle reads: the as-of markets, books, events,
// forecasts and official results, and the result watches it writes. It
// never reaches Kalshi or a model.
type CycleStore interface {
	SimulationStore
	WeatherHistory
	ResultReader
	TradeReader
	KalshiEventAsOf(context.Context, string, time.Time) (storage.KalshiEvent, bool, error)
	WatchKalshiResults(context.Context, []storage.KalshiResultWatch) (int, error)
}

// MakerFillPass fills a sleeve's resting post-only intents from public trade
// prints recorded since they were placed. It runs before expiry and returns
// the intents it filled and those it cancelled. FillMakersFromPrints is the
// pass the service runs; without one, maker intents stay pending until they
// are cancelled, expire or their market settles.
type MakerFillPass func(ctx context.Context, store CycleStore, book *PaperBook, sleeve string, now time.Time) (MakerFillOutcome, error)

// CycleOptions configure a cycle. Recipes is required; zero fractions take
// the defaults.
type CycleOptions struct {
	Recipes               *RecipeRegistry
	BookRiskFraction      float64
	BookLossBrakeFraction float64
	MakerFills            MakerFillPass
	// Controls are the trial and overseer controls by sleeve ID (#413).
	Controls map[string]SleeveControl
}

// SleeveControl limits one sleeve from outside its recipe. Stop, when set,
// is why the sleeve places no new intents: its resting intents are
// withdrawn with that reason and what it holds still settles. A trial
// sleeve stops when its window ends; a promoted sleeve when a review
// demotes or retires it. Scale, when in (0, 1), multiplies the recipe's
// market, event and sleeve caps: a review's cut.
type SleeveControl struct {
	Stop  string  `json:"stop,omitempty"`
	Scale float64 `json:"scale,omitempty"`
}

// CycleCancel is one resting intent the cycle withdrew, and why.
type CycleCancel struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CycleRefusal is one recipe decision the safety checks refused.
type CycleRefusal struct {
	Subject string `json:"subject"`
	Reason  string `json:"reason"`
}

// SleeveCycle is what one cycle did in one sleeve. Stopped says why the
// sleeve placed no new intents, when it did not run its recipe.
type SleeveCycle struct {
	Sleeve         string         `json:"sleeve"`
	Recipe         string         `json:"recipe,omitempty"`
	RecipeLabel    string         `json:"recipe_label,omitempty"`
	Stopped        string         `json:"stopped,omitempty"`
	Filled         []string       `json:"filled"`
	Fills          int            `json:"fills"`
	MakerFilled    int            `json:"maker_filled"`
	Expired        int            `json:"expired"`
	Settled        []string       `json:"settled"`
	Unscored       []string       `json:"unscored"`
	Cancelled      []CycleCancel  `json:"cancelled"`
	Placed         []string       `json:"placed"`
	Refused        []CycleRefusal `json:"refused"`
	Abstained      map[string]int `json:"abstained"`
	RealizedDay    int64          `json:"realized_today_micros"`
	ExposureMicros int64          `json:"exposure_micros"`
}

// CycleReport is what one cycle did in a paper book.
type CycleReport struct {
	Version             string        `json:"version"`
	BookID              string        `json:"book_id"`
	AsOf                time.Time     `json:"as_of"`
	Paused              bool          `json:"paused"`
	RealizedTodayMicros int64         `json:"realized_today_micros"`
	ExposureMicros      int64         `json:"exposure_micros"`
	Watched             int           `json:"watched"`
	Sleeves             []SleeveCycle `json:"sleeves"`
}

// cycleSnapshot is the as-of record shared by every sleeve in one cycle.
type cycleSnapshot struct {
	all     map[string]storage.KalshiMarket // every market's newest row
	markets []storage.KalshiMarket          // open markets in some sleeve's scope
	books   map[string]storage.KalshiOrderBook
	events  map[string]SnapshotEvent
	base    RecipeSnapshot
}

// RunCycle runs every sleeve of the book once at now. For each sleeve it
// executes resting taker intents against the next recorded book, runs the
// maker fill pass when one is set, expires elapsed intents and settles
// markets Kalshi has finalized. Then, from one as-of snapshot, each sleeve
// with a known recipe is checked for fresh data, the owner's pause and the
// daily loss brakes, its recipe is asked for intents, and each decision that
// fits the caps per market, event, sleeve and book is written as resting
// intents. Last, every market held or quoted is watched for its result.
//
// It changes the book in memory only; the caller saves it. It reads stored
// records and calls no model, provider or venue. Errors in one sleeve do not
// stop the others; they are returned joined with the report.
func RunCycle(ctx context.Context, store CycleStore, book *PaperBook, opts CycleOptions, now time.Time) (CycleReport, error) {
	if store == nil || book == nil || opts.Recipes == nil || now.IsZero() {
		return CycleReport{}, errors.New("cycle needs a store, a book, recipes and a clock")
	}
	if opts.BookRiskFraction == 0 {
		opts.BookRiskFraction = DefaultBookRiskFraction
	}
	if opts.BookLossBrakeFraction == 0 {
		opts.BookLossBrakeFraction = DefaultBookLossBrakeFraction
	}
	if !(opts.BookRiskFraction > 0 && opts.BookRiskFraction <= MaxBookRiskFraction) || !(opts.BookLossBrakeFraction > 0 && opts.BookLossBrakeFraction <= opts.BookRiskFraction) {
		return CycleReport{}, errors.New("cycle book cap must be within 20% and its loss brake within the cap")
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return CycleReport{}, err
	}
	local := now.In(zone)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)

	report := CycleReport{Version: CycleVersion, BookID: book.ID(), AsOf: now.UTC(), Paused: book.Paused(), Sleeves: []SleeveCycle{}}
	markets, err := store.KalshiMarketsAsOf(ctx, now)
	if err != nil {
		return report, fmt.Errorf("markets: %w", err)
	}
	all := map[string]storage.KalshiMarket{}
	for _, m := range markets {
		all[m.Ticker] = m
	}
	var problems []error
	sleeves := book.Sleeves()
	for _, s := range sleeves {
		out := SleeveCycle{Sleeve: s.ID, Recipe: s.Recipe, Filled: []string{}, Settled: []string{}, Unscored: []string{}, Cancelled: []CycleCancel{}, Placed: []string{}, Refused: []CycleRefusal{}, Abstained: map[string]int{}}
		if err := maintainSleeve(ctx, store, book, s.ID, all, opts, now, &out); err != nil {
			problems = append(problems, fmt.Errorf("sleeve %s: %w", s.ID, err))
		}
		report.Sleeves = append(report.Sleeves, out)
	}
	if err := ctx.Err(); err != nil {
		return report, errors.Join(append(problems, err)...)
	}

	recipes := map[string]Recipe{}
	for _, s := range sleeves {
		if recipe, ok := opts.Recipes.Lookup(s.Recipe); ok {
			recipes[s.ID] = recipe
		}
	}
	snap, err := readCycleSnapshot(ctx, store, slices.Collect(maps.Values(recipes)), all, now)
	if err != nil {
		return report, errors.Join(append(problems, fmt.Errorf("snapshot: %w", err))...)
	}

	// Exposure and realized results across the book, before new intents.
	exposure := newCycleExposure(all)
	for i, s := range sleeves {
		state, _ := book.SleeveState(s.ID)
		exposure.addState(s.ID, state)
		realized, _ := book.SleeveRealized(s.ID, dayStart)
		report.Sleeves[i].RealizedDay = realized
		report.RealizedTodayMicros += realized
	}
	bookCap := int64(float64(book.InitialMicros()) * opts.BookRiskFraction)
	bookBrake := int64(float64(book.InitialMicros()) * opts.BookLossBrakeFraction)

	for i, s := range sleeves {
		out := &report.Sleeves[i]
		if s.Recipe == "" {
			continue
		}
		recipe, ok := recipes[s.ID]
		if !ok {
			out.Stopped = "recipe_unknown"
			continue
		}
		spec := recipe.Spec()
		out.RecipeLabel = spec.Label()
		control := opts.Controls[s.ID]
		if control.Stop != "" {
			out.Stopped = control.Stop
			if err := cancelResting(book, s.ID, control.Stop, now, out); err != nil {
				problems = append(problems, fmt.Errorf("sleeve %s: %w", s.ID, err))
			}
			continue
		}
		if stale := snap.stale(spec, now); stale != "" {
			out.Stopped = stale
			if err := cancelResting(book, s.ID, stale, now, out); err != nil {
				problems = append(problems, fmt.Errorf("sleeve %s: %w", s.ID, err))
			}
			continue
		}
		switch {
		case book.Paused():
			out.Stopped = "book_paused"
			continue
		case -out.RealizedDay >= spec.Safety.DailyLossBrakeMicros:
			out.Stopped = "daily_loss_brake"
			continue
		case -report.RealizedTodayMicros >= bookBrake:
			out.Stopped = "book_loss_brake"
			continue
		}
		if err := runSleeveRecipe(book, s.ID, recipe, control.Scale, snap, exposure, bookCap, now, out); err != nil {
			problems = append(problems, fmt.Errorf("sleeve %s: %w", s.ID, err))
		}
	}
	final := newCycleExposure(all)
	for i, s := range sleeves {
		state, _ := book.SleeveState(s.ID)
		final.addState(s.ID, state)
		report.Sleeves[i].ExposureMicros = final.sleeve[s.ID]
	}
	report.ExposureMicros = final.book

	watched, err := watchResults(ctx, store, book, all)
	report.Watched = watched
	if err != nil {
		problems = append(problems, fmt.Errorf("watch results: %w", err))
	}
	return report, errors.Join(problems...)
}

// maintainSleeve runs the fill pass, the maker fill hook, expiry and
// settlement for one sleeve.
func maintainSleeve(ctx context.Context, store CycleStore, book *PaperBook, sleeve string, all map[string]storage.KalshiMarket, opts CycleOptions, now time.Time, out *SleeveCycle) error {
	var problems []error
	if err := fillTakers(ctx, store, book, sleeve, all, now, out); err != nil {
		problems = append(problems, err)
	}
	if opts.MakerFills != nil {
		got, err := opts.MakerFills(ctx, store, book, sleeve, now)
		out.MakerFilled = len(got.Filled)
		out.Cancelled = append(out.Cancelled, got.Cancelled...)
		if err != nil {
			problems = append(problems, fmt.Errorf("maker fills: %w", err))
		}
	}
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return errors.Join(append(problems, err)...)
	}
	for _, r := range state.Resting {
		if !r.ExpiresAt.After(now) {
			out.Expired++
		}
	}
	if out.Expired > 0 {
		if err := book.ExpireMakers(sleeve, now); err != nil {
			return errors.Join(append(problems, fmt.Errorf("expiry: %w", err))...)
		}
	}
	for _, ticker := range heldOrQuoted(book, sleeve) {
		if ctx.Err() != nil {
			return errors.Join(append(problems, ctx.Err())...)
		}
		r, ok, err := store.KalshiResultAsOf(ctx, ticker, now)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("result %s: %w", ticker, err))
			continue
		case !ok:
			continue
		case !r.Scored():
			out.Unscored = append(out.Unscored, ticker)
			continue
		}
		if err := book.SettleResult(ctx, store, sleeve, ticker, now); err != nil {
			problems = append(problems, fmt.Errorf("settle %s: %w", ticker, err))
			continue
		}
		out.Settled = append(out.Settled, ticker)
	}
	return errors.Join(problems...)
}

// fillTakers executes each resting taker intent against the newest book
// recorded after it was placed and before it expires, at that book's clock,
// oldest book first. An intent with no such book yet keeps resting; one whose
// market closed or whose evidence is missing is cancelled with the reason.
func fillTakers(ctx context.Context, store CycleStore, book *PaperBook, sleeve string, all map[string]storage.KalshiMarket, now time.Time, out *SleeveCycle) error {
	s := book.sleeves[sleeve]
	type due struct {
		q    MakerIntent
		book time.Time
	}
	var queue []due
	var problems []error
	var refused []CycleCancel
	for _, id := range slices.Sorted(maps.Keys(s.book.makers)) {
		q := s.book.makers[id]
		if !q.Active || q.PostOnly {
			continue
		}
		books, err := store.KalshiBooksAsOf(ctx, q.Order.MarketTicker, now)
		if err != nil {
			problems = append(problems, fmt.Errorf("books %s: %w", q.Order.MarketTicker, err))
			continue
		}
		var newest time.Time
		for _, b := range books {
			if b.MarketTicker == q.Order.MarketTicker && b.ObservedAt.After(newest) && !b.ObservedAt.After(now) {
				newest = b.ObservedAt
			}
		}
		if !newest.After(q.Order.At) || newest.After(q.ExpiresAt) || newest.Before(s.book.last) {
			continue
		}
		queue = append(queue, due{q, newest})
	}
	sort.SliceStable(queue, func(i, j int) bool { return queue[i].book.Before(queue[j].book) })
	for _, d := range queue {
		market, ok := all[d.q.Order.MarketTicker]
		if !ok {
			refused = append(refused, CycleCancel{d.q.Order.ID, "fill_evidence_unavailable"})
			continue
		}
		e, ok, err := store.KalshiEventAsOf(ctx, market.EventTicker, d.book)
		if err != nil {
			problems = append(problems, fmt.Errorf("event %s: %w", market.EventTicker, err))
			continue
		}
		if !ok {
			refused = append(refused, CycleCancel{d.q.Order.ID, "fill_evidence_unavailable"})
			continue
		}
		fills, err := book.FillTaker(ctx, store, sleeve, d.q.Order.ID, d.book, EventObservation{Ticker: e.EventTicker, Original: e.Original, SHA256: e.SHA256, ObservedAt: e.ObservedAt})
		switch {
		case errors.Is(err, ErrPaperBookPaused):
			return errors.Join(problems...) // left resting until it expires
		case errors.Is(err, ErrPaperBookStale):
			return errors.Join(append(problems, err)...)
		case err != nil:
			refused = append(refused, CycleCancel{d.q.Order.ID, "fill_refused"})
			continue
		}
		out.Filled = append(out.Filled, d.q.Order.ID)
		out.Fills += len(fills)
	}
	for _, c := range refused {
		if err := book.CancelIntent(sleeve, c.ID, c.Reason, now); err != nil {
			problems = append(problems, fmt.Errorf("cancel %s: %w", c.ID, err))
			continue
		}
		out.Cancelled = append(out.Cancelled, c)
	}
	return errors.Join(problems...)
}

// cancelResting withdraws every resting intent in a sleeve with one reason.
func cancelResting(book *PaperBook, sleeve, reason string, now time.Time, out *SleeveCycle) error {
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return err
	}
	var problems []error
	for _, r := range state.Resting {
		if err := book.CancelIntent(sleeve, r.ID, reason, now); err != nil {
			problems = append(problems, fmt.Errorf("cancel %s: %w", r.ID, err))
			continue
		}
		out.Cancelled = append(out.Cancelled, CycleCancel{r.ID, reason})
	}
	return errors.Join(problems...)
}

// heldOrQuoted lists the unsettled markets a sleeve holds or has resting
// intents in, sorted.
func heldOrQuoted(book *PaperBook, sleeve string) []string {
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for key, q := range state.Positions {
		if ticker, _, _ := strings.Cut(key, "/"); q > 0 {
			set[ticker] = true
		}
	}
	for _, r := range state.Resting {
		set[r.MarketTicker] = true
	}
	for _, ticker := range state.Settled {
		delete(set, ticker)
	}
	return slices.Sorted(maps.Keys(set))
}

// readCycleSnapshot reads one as-of view for every recipe: the open markets
// in their scopes, each market's newest book, each event's newest terms, and
// the forecasts and outcomes when a recipe reads forecasts.
func readCycleSnapshot(ctx context.Context, store CycleStore, recipes []Recipe, all map[string]storage.KalshiMarket, now time.Time) (*cycleSnapshot, error) {
	snap := &cycleSnapshot{all: all, books: map[string]storage.KalshiOrderBook{}, events: map[string]SnapshotEvent{}, base: RecipeSnapshot{AsOf: now}}
	if len(recipes) == 0 {
		return snap, nil
	}
	forecasts := false
	inScope := func(ticker string) bool {
		for _, r := range recipes {
			if r.Spec().Scope.Contains(ticker) {
				return true
			}
		}
		return false
	}
	for _, r := range recipes {
		forecasts = forecasts || r.Spec().Safety.MaxForecastAge > 0
	}
	for _, ticker := range slices.Sorted(maps.Keys(all)) {
		m := all[ticker]
		closeAt, err := time.Parse(time.RFC3339, m.CloseTime)
		if !inScope(ticker) || !slices.Contains([]string{"active", "open"}, m.Status) || err != nil || !closeAt.After(now) {
			continue
		}
		snap.markets = append(snap.markets, m)
		books, err := store.KalshiBooksAsOf(ctx, ticker, now)
		if err != nil {
			return nil, fmt.Errorf("books %s: %w", ticker, err)
		}
		for _, b := range books {
			if old, ok := snap.books[ticker]; b.MarketTicker == ticker && !b.ObservedAt.After(now) && (!ok || b.ObservedAt.After(old.ObservedAt)) {
				snap.books[ticker] = b
			}
		}
		if _, ok := snap.events[m.EventTicker]; ok || m.EventTicker == "" {
			continue
		}
		e, ok, err := store.KalshiEventAsOf(ctx, m.EventTicker, now)
		if err != nil {
			return nil, fmt.Errorf("event %s: %w", m.EventTicker, err)
		}
		if !ok {
			continue
		}
		se, err := NewSnapshotEvent(EventObservation{Ticker: e.EventTicker, Original: e.Original, SHA256: e.SHA256, ObservedAt: e.ObservedAt})
		if err != nil {
			return nil, fmt.Errorf("event %s: %w", m.EventTicker, err)
		}
		snap.events[m.EventTicker] = se
	}
	snap.base.Markets = snap.markets
	snap.base.Books = slices.Collect(maps.Values(snap.books))
	slices.SortFunc(snap.base.Books, func(a, b storage.KalshiOrderBook) int { return strings.Compare(a.MarketTicker, b.MarketTicker) })
	for _, ticker := range slices.Sorted(maps.Keys(snap.events)) {
		snap.base.Events = append(snap.base.Events, snap.events[ticker])
	}
	if forecasts {
		var err error
		if snap.base.Forecasts, err = store.KalshiWeatherPredictions(ctx, now); err != nil {
			return nil, fmt.Errorf("forecasts: %w", err)
		}
		if snap.base.Outcomes, err = store.KalshiWeatherSettlements(ctx, now); err != nil {
			return nil, fmt.Errorf("outcomes: %w", err)
		}
	}
	return snap, nil
}

// stale names the first input a recipe needs that is missing or older than
// its safety conditions allow, in its scope: the newest open market, the
// newest book and, when the recipe reads forecasts, the newest forecast.
func (c *cycleSnapshot) stale(spec RecipeSpec, now time.Time) string {
	var market, book, forecast time.Time
	for _, m := range c.markets {
		if spec.Scope.Contains(m.Ticker) && m.ObservedAt.After(market) {
			market = m.ObservedAt
		}
	}
	for ticker, b := range c.books {
		if spec.Scope.Contains(ticker) && b.ObservedAt.After(book) {
			book = b.ObservedAt
		}
	}
	for _, f := range c.base.Forecasts {
		if spec.Scope.Contains(f.MarketTicker) && f.AsOf.After(forecast) {
			forecast = f.AsOf
		}
	}
	switch {
	case market.IsZero() || now.Sub(market) > spec.Safety.MaxMarketAge:
		return "no_fresh_market"
	case book.IsZero() || now.Sub(book) > spec.Safety.MaxBookAge:
		return "no_fresh_book"
	case spec.Safety.MaxForecastAge > 0 && (forecast.IsZero() || now.Sub(forecast) > spec.Safety.MaxForecastAge):
		return "no_fresh_forecast"
	}
	return ""
}

// cycleExposure is pending reserves plus worst-case $1-per-contract
// inventory, by market, event and sleeve and for the whole book.
type cycleExposure struct {
	all    map[string]storage.KalshiMarket
	market map[string]map[string]int64 // sleeve, market
	event  map[string]map[string]int64 // sleeve, event
	sleeve map[string]int64
	book   int64
}

func newCycleExposure(all map[string]storage.KalshiMarket) *cycleExposure {
	return &cycleExposure{all: all, market: map[string]map[string]int64{}, event: map[string]map[string]int64{}, sleeve: map[string]int64{}}
}

func (x *cycleExposure) eventOf(ticker string) string { return eventOf(x.all, ticker) }

func (x *cycleExposure) add(sleeve, ticker string, micros int64) {
	if x.market[sleeve] == nil {
		x.market[sleeve], x.event[sleeve] = map[string]int64{}, map[string]int64{}
	}
	x.market[sleeve][ticker] += micros
	x.event[sleeve][x.eventOf(ticker)] += micros
	x.sleeve[sleeve] += micros
	x.book += micros
}

func (x *cycleExposure) addState(sleeve string, s SleeveState) {
	for key, q := range s.Positions {
		if ticker, _, _ := strings.Cut(key, "/"); q > 0 {
			x.add(sleeve, ticker, q*dollarMicros)
		}
	}
	for _, r := range s.Resting {
		x.add(sleeve, r.MarketTicker, r.ReservedMicros)
	}
}

// intentExposure is the most an intent can add: $1 a contract once a buy
// fills, or its reserve.
func intentExposure(in RecipeIntent) int64 {
	if in.Order.Action == "buy" {
		return max(in.ReservedMicros, in.Order.Contracts*dollarMicros)
	}
	return in.ReservedMicros
}

// refuse checks one decision's intents together against the caps and
// returns the first cap they would break.
func (x *cycleExposure) refuse(sleeve string, safety SafetyConditions, bookCap int64, intents []RecipeIntent) string {
	market, event := map[string]int64{}, map[string]int64{}
	total := int64(0)
	for _, in := range intents {
		n := intentExposure(in)
		market[in.Order.MarketTicker] += n
		event[x.eventOf(in.Order.MarketTicker)] += n
		total += n
	}
	for ticker, n := range market {
		if x.market[sleeve][ticker]+n > safety.MaxMarketMicros {
			return "market_cap"
		}
	}
	for e, n := range event {
		if x.event[sleeve][e]+n > safety.MaxEventMicros {
			return "event_cap"
		}
	}
	switch {
	case x.sleeve[sleeve]+total > safety.MaxSleeveMicros:
		return "sleeve_cap"
	case x.book+total > bookCap:
		return "book_cap"
	}
	return ""
}

// runSleeveRecipe asks a sleeve's recipe for intents on the shared snapshot
// and writes each decision whose intents all fit the caps, scaled by a
// review's cut when scale is in (0, 1).
func runSleeveRecipe(book *PaperBook, sleeve string, recipe Recipe, scale float64, snap *cycleSnapshot, exposure *cycleExposure, bookCap int64, now time.Time, out *SleeveCycle) error {
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return err
	}
	s := snap.base
	s.Sleeve = state
	decisions, err := RunRecipe(recipe, s)
	if err != nil {
		out.Stopped = "recipe_failed"
		return err
	}
	safety := recipe.Spec().Safety
	if scale > 0 && scale < 1 {
		safety.MaxMarketMicros = int64(float64(safety.MaxMarketMicros) * scale)
		safety.MaxEventMicros = int64(float64(safety.MaxEventMicros) * scale)
		safety.MaxSleeveMicros = int64(float64(safety.MaxSleeveMicros) * scale)
	}
	var problems []error
	for _, d := range decisions {
		if len(d.Intents) == 0 {
			out.Abstained[d.Reason]++
			continue
		}
		if reason := exposure.refuse(sleeve, safety, bookCap, d.Intents); reason != "" {
			out.Refused = append(out.Refused, CycleRefusal{d.Subject, reason})
			continue
		}
		for _, in := range d.Intents {
			ticker := in.Order.MarketTicker
			market := snap.all[ticker]
			event := snap.events[market.EventTicker]
			b := snap.books[ticker]
			if err := book.PlaceIntent(sleeve, in, market.SHA256, event.SHA256, b.SHA256); err != nil {
				out.Refused = append(out.Refused, CycleRefusal{d.Subject, "intent_refused"})
				problems = append(problems, fmt.Errorf("place %s: %w", in.Order.ID, err))
				if errors.Is(err, ErrPaperBookStale) {
					return errors.Join(problems...)
				}
				continue
			}
			exposure.add(sleeve, ticker, intentExposure(in))
			out.Placed = append(out.Placed, in.Order.ID)
		}
	}
	return errors.Join(problems...)
}

// watchResults asks the collection worker to poll the result of every market
// a sleeve holds or quotes, after its close.
func watchResults(ctx context.Context, store CycleStore, book *PaperBook, all map[string]storage.KalshiMarket) (int, error) {
	seen := map[string]bool{}
	var watches []storage.KalshiResultWatch
	for _, s := range book.Sleeves() {
		state, err := book.SleeveState(s.ID)
		if err != nil {
			return 0, err
		}
		add := func(ticker, reason string) {
			m, ok := all[ticker]
			closeAt, err := time.Parse(time.RFC3339, m.CloseTime)
			if !ok || err != nil || seen[ticker+"/"+reason] || slices.Contains(state.Settled, ticker) {
				return
			}
			seen[ticker+"/"+reason] = true
			watches = append(watches, storage.KalshiResultWatch{MarketTicker: ticker, Reason: reason, CloseTime: closeAt})
		}
		for _, key := range slices.Sorted(maps.Keys(state.Positions)) {
			if ticker, _, _ := strings.Cut(key, "/"); state.Positions[key] > 0 {
				add(ticker, "position")
			}
		}
		for _, r := range state.Resting {
			add(r.MarketTicker, "intent")
		}
	}
	if len(watches) == 0 {
		return 0, nil
	}
	return store.WatchKalshiResults(ctx, watches)
}
