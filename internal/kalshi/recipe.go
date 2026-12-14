package kalshi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// ProspectiveKalshiEventPolicy is the owner-approved assessment of a Kalshi
// forward trial: the unit is a settled event in which the sleeve had a fill.
const ProspectiveKalshiEventPolicy = "prospective-kalshi-event-v1"

// WeatherMakerRecipeName names the maker policy in recipe form.
const WeatherMakerRecipeName = "kalshi-weather-maker"

const maxRecipeCapMicros = 10000 * dollarMicros // the whole $10,000 paper book

// Recipe is one versioned Kalshi strategy. Decide sees a single as-of snapshot
// and nothing else: it gets no context, client or store, so it cannot call a
// provider or read data recorded after the snapshot. Run it with RunRecipe.
type Recipe interface {
	Spec() RecipeSpec
	Decide(RecipeSnapshot) ([]RecipeDecision, error)
}

// RecipeSpec is everything a recipe version declares. Its identity is the
// SHA-256 of its canonical JSON, so a change to any part is a new recipe.
type RecipeSpec struct {
	Name       string           `json:"name"`
	Version    int              `json:"version"`
	Parameters json.RawMessage  `json:"parameters"`
	Scope      RecipeScope      `json:"scope"`
	Safety     SafetyConditions `json:"safety"`
	Evaluation RecipeEvaluation `json:"evaluation"`
}

// Label is the recipe's human name, such as kalshi-weather-maker-v1.
func (s RecipeSpec) Label() string { return fmt.Sprintf("%s-v%d", s.Name, s.Version) }

// RecipeScope lists the Kalshi series a recipe may trade.
type RecipeScope struct {
	Series []string `json:"series"`
}

// Contains reports whether a market or event ticker belongs to a series in
// scope. Kalshi tickers start with their series ticker and a hyphen.
func (s RecipeScope) Contains(ticker string) bool {
	for _, series := range s.Series {
		if ticker == series || strings.HasPrefix(ticker, series+"-") {
			return true
		}
	}
	return false
}

// SafetyConditions are a recipe version's declared limits. Caps cover pending
// reserves plus worst-case $1-per-contract inventory. Stale-data limits bound
// the age of the newest market, book and forecast a decision may use; a zero
// forecast age declares that the recipe reads no forecasts. The cycle enforces
// these conditions; the recipe declares them and its identity includes them.
type SafetyConditions struct {
	MaxMarketMicros      int64         `json:"max_market_micros"`
	MaxEventMicros       int64         `json:"max_event_micros"`
	MaxSleeveMicros      int64         `json:"max_sleeve_micros"`
	MaxMarketAge         time.Duration `json:"max_market_age_ns"`
	MaxBookAge           time.Duration `json:"max_book_age_ns"`
	MaxForecastAge       time.Duration `json:"max_forecast_age_ns"`
	DailyLossBrakeMicros int64         `json:"daily_loss_brake_micros"`
}

func (c SafetyConditions) validate() error {
	if c.MaxMarketMicros <= 0 || c.MaxEventMicros < c.MaxMarketMicros || c.MaxSleeveMicros < c.MaxEventMicros || c.MaxSleeveMicros > maxRecipeCapMicros {
		return errors.New("recipe needs caps with 0 < market <= event <= sleeve <= book")
	}
	day := 24 * time.Hour
	if c.MaxMarketAge <= 0 || c.MaxMarketAge > day || c.MaxBookAge <= 0 || c.MaxBookAge > day || c.MaxForecastAge < 0 || c.MaxForecastAge > day {
		return errors.New("recipe needs stale-data limits within a day")
	}
	if c.DailyLossBrakeMicros <= 0 || c.DailyLossBrakeMicros > c.MaxSleeveMicros {
		return errors.New("recipe needs a daily loss brake within its sleeve cap")
	}
	return nil
}

// RecipeEvaluation names how a forward trial of the recipe is assessed.
type RecipeEvaluation struct {
	Policy          string   `json:"policy"`
	MinimumEvents   int      `json:"minimum_events"`
	WindowSessions  int      `json:"window_sessions"`
	MaximumDrawdown float64  `json:"maximum_drawdown"`
	SharedFamily    bool     `json:"shared_family"`
	Diagnostics     []string `json:"diagnostics"`
}

// ProspectiveKalshiEventEvaluation is the owner's decision of 2026-12-13: at
// least 60 settled events with a fill, a one-sided t at level alpha/K where K
// counts stock and Kalshi trials together, drawdown within 30% and a
// 126-session window. Brier scores against the market are diagnostics only.
func ProspectiveKalshiEventEvaluation() RecipeEvaluation {
	return RecipeEvaluation{Policy: ProspectiveKalshiEventPolicy, MinimumEvents: 60, WindowSessions: 126, MaximumDrawdown: .30, SharedFamily: true, Diagnostics: []string{"brier_vs_market_implied"}}
}

// validate accepts only the approved policy, at least as strict as approved:
// no fewer events, no longer window, no deeper drawdown and the shared K.
func (e RecipeEvaluation) validate() error {
	want := ProspectiveKalshiEventEvaluation()
	if e.Policy != want.Policy || e.MinimumEvents < want.MinimumEvents || e.MinimumEvents > 10000 || e.WindowSessions < 1 || e.WindowSessions > want.WindowSessions || !(e.MaximumDrawdown > 0 && e.MaximumDrawdown <= want.MaximumDrawdown) || !e.SharedFamily {
		return errors.New("recipe needs the approved prospective-kalshi-event-v1 evaluation, no weaker")
	}
	for _, d := range e.Diagnostics {
		if !slices.Contains(want.Diagnostics, d) {
			return errors.New("recipe evaluation names an unknown diagnostic")
		}
	}
	return nil
}

var recipeName = regexp.MustCompile(`^[a-z][a-z0-9-]{2,62}[a-z0-9]$`)

// ValidateRecipeSpec refuses a recipe version without a name, version,
// parameters, scope, safety conditions or an approved evaluation.
func ValidateRecipeSpec(s RecipeSpec) error {
	if !recipeName.MatchString(s.Name) || s.Version < 1 || s.Version > 1000 {
		return errors.New("recipe needs a name and a positive version")
	}
	var params map[string]any
	if json.Unmarshal(s.Parameters, &params) != nil || len(params) == 0 {
		return errors.New("recipe parameters must be a non-empty JSON object")
	}
	if len(s.Scope.Series) == 0 || len(s.Scope.Series) > 100 || !slices.IsSorted(s.Scope.Series) || len(slices.Compact(slices.Clone(s.Scope.Series))) != len(s.Scope.Series) {
		return errors.New("recipe scope must list sorted, distinct series")
	}
	for _, series := range s.Scope.Series {
		if !validTicker(series) {
			return errors.New("recipe scope has an invalid series")
		}
	}
	if err := s.Safety.validate(); err != nil {
		return err
	}
	return s.Evaluation.validate()
}

// RecipeIdentity is the hex SHA-256 of the spec's canonical JSON: name,
// version, parameters (keys sorted, whitespace removed), scope, safety
// conditions and evaluation. It refuses an invalid spec.
func RecipeIdentity(s RecipeSpec) (string, error) {
	if err := ValidateRecipeSpec(s); err != nil {
		return "", err
	}
	d := json.NewDecoder(bytes.NewReader(s.Parameters))
	d.UseNumber()
	var params any
	if err := d.Decode(&params); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	s.Parameters = canonical
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// RecipeRegistry holds validated recipes by identity. A label (name and
// version) can name only one identity: changing anything needs a new version.
type RecipeRegistry struct {
	byIdentity map[string]Recipe
	byLabel    map[string]string
}

// NewRecipeRegistry returns an empty registry.
func NewRecipeRegistry() *RecipeRegistry {
	return &RecipeRegistry{byIdentity: map[string]Recipe{}, byLabel: map[string]string{}}
}

// Register validates a recipe and returns its identity. A recipe missing
// safety conditions or its evaluation is refused.
func (r *RecipeRegistry) Register(recipe Recipe) (string, error) {
	if recipe == nil {
		return "", errors.New("nil recipe")
	}
	spec := recipe.Spec()
	identity, err := RecipeIdentity(spec)
	if err != nil {
		return "", err
	}
	if old, ok := r.byLabel[spec.Label()]; ok && old != identity {
		return "", fmt.Errorf("%s is already registered with another identity", spec.Label())
	}
	r.byLabel[spec.Label()] = identity
	r.byIdentity[identity] = recipe
	return identity, nil
}

// Lookup returns the recipe registered under an identity.
func (r *RecipeRegistry) Lookup(identity string) (Recipe, bool) {
	recipe, ok := r.byIdentity[identity]
	return recipe, ok
}

// LookupLabel returns the recipe registered under a label, such as
// kalshi-weather-maker-v1, and its identity.
func (r *RecipeRegistry) LookupLabel(label string) (Recipe, string, bool) {
	identity, ok := r.byLabel[label]
	if !ok {
		return nil, "", false
	}
	return r.byIdentity[identity], identity, true
}

// Labels lists the registered recipes' labels, sorted.
func (r *RecipeRegistry) Labels() []string {
	return slices.Sorted(maps.Keys(r.byLabel))
}

// DefaultRecipeRegistry holds the recipes the cycle can run, each with its
// default parameters: kalshi-weather-maker-v1, kalshi-longshot-v1 and
// kalshi-weather-two-sided-v1.
func DefaultRecipeRegistry() (*RecipeRegistry, error) {
	registry := NewRecipeRegistry()
	maker, err := DefaultWeatherMakerRecipe()
	if err != nil {
		return nil, err
	}
	longshot, err := DefaultLongshotRecipe()
	if err != nil {
		return nil, err
	}
	twoSided, err := DefaultTwoSidedRecipe()
	if err != nil {
		return nil, err
	}
	for _, recipe := range []Recipe{maker, longshot, twoSided} {
		if _, err := registry.Register(recipe); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// RecipeSnapshot is one as-of view of the retained public record and the
// sleeve's own state. It is a plain value: nothing in it reads more data.
// Calibration is derived inside the snapshot from Forecasts and Outcomes, so
// its hash is reproducible. Every row must be known at AsOf.
type RecipeSnapshot struct {
	AsOf      time.Time
	Markets   []storage.KalshiMarket
	Books     []storage.KalshiOrderBook
	Events    []SnapshotEvent
	Forecasts []storage.KalshiWeatherPrediction
	Outcomes  []storage.KalshiWeatherSettlement
	Sleeve    SleeveState
}

// SnapshotEvent is a retained event with the terms recipes need: whether its
// markets are mutually exclusive and any fee override of the series' fees.
// Empty overrides mean the series' fee terms apply.
type SnapshotEvent struct {
	EventObservation
	SeriesTicker                           string
	MutuallyExclusive                      bool
	FeeTypeOverride, FeeMultiplierOverride string
}

// NewSnapshotEvent reads the event terms from its retained original.
func NewSnapshotEvent(o EventObservation) (SnapshotEvent, error) {
	var wire struct {
		Event struct {
			Ticker            string       `json:"event_ticker"`
			Series            string       `json:"series_ticker"`
			MutuallyExclusive bool         `json:"mutually_exclusive"`
			FeeType           *string      `json:"fee_type_override"`
			Multiplier        *json.Number `json:"fee_multiplier_override"`
		} `json:"event"`
	}
	if o.ObservedAt.IsZero() || simHash(o.Original) != o.SHA256 || json.Unmarshal([]byte(o.Original), &wire) != nil || wire.Event.Ticker != o.Ticker || wire.Event.Series == "" {
		return SnapshotEvent{}, errors.New("invalid retained event")
	}
	e := SnapshotEvent{EventObservation: o, SeriesTicker: wire.Event.Series, MutuallyExclusive: wire.Event.MutuallyExclusive}
	if wire.Event.FeeType != nil {
		e.FeeTypeOverride = *wire.Event.FeeType
	}
	if wire.Event.Multiplier != nil {
		e.FeeMultiplierOverride = wire.Event.Multiplier.String()
	}
	return e, nil
}

// SleeveState is the sleeve's own paper-book state at AsOf. Positions are
// keyed "TICKER/yes" or "TICKER/no". Settled lists markets the paper book has
// already settled.
type SleeveState struct {
	CashMicros int64
	Positions  map[string]int64
	Resting    []RestingIntent
	Settled    []string
}

// RestingIntent is a pending simulated quote and the cash it reserves.
type RestingIntent struct {
	ID, MarketTicker, Side    string
	Contracts, ReservedMicros int64
	ExpiresAt                 time.Time
}

func (s SleeveState) pendingMicros() int64 {
	sum := int64(0)
	for _, r := range s.Resting {
		sum += r.ReservedMicros
	}
	return sum
}

func (s SleeveState) inventoryMicros() int64 {
	sum := int64(0)
	for _, q := range s.Positions {
		sum += q * dollarMicros
	}
	return sum
}

// SleeveState copies the in-memory book's cash, positions, active maker
// quotes and settled markets for a recipe snapshot.
func (b *NotionalBook) SleeveState() SleeveState {
	s := SleeveState{CashMicros: b.cash, Positions: maps.Clone(b.positions)}
	for _, q := range b.makers {
		if q.Active {
			s.Resting = append(s.Resting, RestingIntent{q.Order.ID, q.Order.MarketTicker, q.Order.Side, q.Order.Contracts - q.FilledContracts, q.ReservedMicros, q.ExpiresAt})
		}
	}
	slices.SortFunc(s.Resting, func(a, c RestingIntent) int { return strings.Compare(a.ID, c.ID) })
	for ticker := range b.settlements {
		s.Settled = append(s.Settled, ticker)
	}
	slices.Sort(s.Settled)
	return s
}

// Validate refuses a snapshot holding any row observed after AsOf, an event
// whose terms differ from its original, or an impossible sleeve state.
func (s RecipeSnapshot) Validate() error {
	if s.AsOf.IsZero() {
		return errors.New("snapshot needs an as-of time")
	}
	later := func(t time.Time) bool { return t.IsZero() || t.After(s.AsOf) }
	for _, m := range s.Markets {
		if later(m.ObservedAt) {
			return errors.New("snapshot market observed after as-of")
		}
	}
	for _, b := range s.Books {
		if later(b.ObservedAt) {
			return errors.New("snapshot book observed after as-of")
		}
	}
	for _, e := range s.Events {
		if later(e.ObservedAt) {
			return errors.New("snapshot event observed after as-of")
		}
		if parsed, err := NewSnapshotEvent(e.EventObservation); err != nil || parsed != e {
			return errors.New("snapshot event terms differ from source")
		}
	}
	for _, p := range s.Forecasts {
		if later(p.RecordedAt) || later(p.AsOf) {
			return errors.New("snapshot forecast recorded after as-of")
		}
	}
	for _, o := range s.Outcomes {
		if later(o.ObservedAt) {
			return errors.New("snapshot outcome observed after as-of")
		}
	}
	if s.Sleeve.CashMicros < 0 || s.Sleeve.pendingMicros() > s.Sleeve.CashMicros {
		return errors.New("sleeve reserves exceed its cash")
	}
	for _, q := range s.Sleeve.Positions {
		if q < 0 {
			return errors.New("sleeve holds a negative position")
		}
	}
	ids := map[string]bool{}
	for _, r := range s.Sleeve.Resting {
		if r.ID == "" || ids[r.ID] || r.ReservedMicros < 0 {
			return errors.New("invalid resting intent")
		}
		ids[r.ID] = true
	}
	return nil
}

// RecipeIntent is a simulated order a recipe asks for. Order.At is the
// snapshot's AsOf. Maker carries the maker policy's provenance when PostOnly.
type RecipeIntent struct {
	Order                          SimOrder
	PostOnly                       bool
	ExpiresAt                      time.Time
	ReservedMicros, FeeBoundMicros int64
	Maker                          *MakerIntent
}

// RecipeDecision is one market's (or one event's) decision. No intents means
// an abstention, and Reason says why; with intents, Reason says why they were
// placed. A decision's intents belong together, such as an arbitrage's legs.
type RecipeDecision struct {
	Subject, Reason string
	Intents         []RecipeIntent
}

// RunRecipe validates the recipe and snapshot, asks the recipe once and
// checks what it returned: every intent stays in scope, at the snapshot's
// clock, with a new identifier and cash the sleeve has free.
func RunRecipe(recipe Recipe, s RecipeSnapshot) ([]RecipeDecision, error) {
	if recipe == nil {
		return nil, errors.New("nil recipe")
	}
	spec := recipe.Spec()
	if err := ValidateRecipeSpec(spec); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	decisions, err := recipe.Decide(s)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, r := range s.Sleeve.Resting {
		ids[r.ID] = true
	}
	free := s.Sleeve.CashMicros - s.Sleeve.pendingMicros()
	for _, d := range decisions {
		if d.Subject == "" || d.Reason == "" {
			return nil, errors.New("recipe decision needs a subject and a reason")
		}
		for _, in := range d.Intents {
			o := in.Order
			limit, err := micros(o.Limit)
			if err != nil || o.ID == "" || len(o.ID) > 128 || ids[o.ID] || !spec.Scope.Contains(o.MarketTicker) || !o.At.Equal(s.AsOf) || !slices.Contains([]string{"yes", "no"}, o.Side) || !slices.Contains([]string{"buy", "sell"}, o.Action) || o.Contracts < 1 || o.Contracts > 1000000 || limit <= 0 || limit >= dollarMicros || !in.ExpiresAt.After(s.AsOf) || in.ReservedMicros < 0 || in.FeeBoundMicros < 0 {
				return nil, fmt.Errorf("%s returned an invalid intent", spec.Label())
			}
			ids[o.ID] = true
			free -= in.ReservedMicros
		}
	}
	if free < 0 {
		return nil, fmt.Errorf("%s reserved more cash than the sleeve has free", spec.Label())
	}
	return decisions, nil
}

// WeatherMakerParameters are kalshi-weather-maker-v1's parameters: the
// forecast model it trusts and the maker policy.
type WeatherMakerParameters struct {
	ModelVersion string      `json:"model_version"`
	Policy       MakerPolicy `json:"policy"`
}

// WeatherMakerRecipe is the maker policy in recipe form. For each market in
// scope it takes the newest open forecast of its model version and decides as
// PlaceWeatherMaker does, reserving each new quote before the next market.
type WeatherMakerRecipe struct {
	spec     RecipeSpec
	identity string
	params   WeatherMakerParameters
}

// DefaultWeatherMakerSafety matches the maker policy's 5% risk cap on a
// $1,000 trial sleeve, with 15-minute stale-data limits.
func DefaultWeatherMakerSafety() SafetyConditions {
	return SafetyConditions{MaxMarketMicros: 50 * dollarMicros, MaxEventMicros: 50 * dollarMicros, MaxSleeveMicros: 50 * dollarMicros, MaxMarketAge: 15 * time.Minute, MaxBookAge: 15 * time.Minute, MaxForecastAge: 15 * time.Minute, DailyLossBrakeMicros: 25 * dollarMicros}
}

// DefaultWeatherMakerRecipe is kalshi-weather-maker-v1 over the supported
// daily-high series with the default policy and the baseline forecast model.
func DefaultWeatherMakerRecipe() (*WeatherMakerRecipe, error) {
	series := WeatherSeries(WeatherModelVersion)
	return NewWeatherMakerRecipe(WeatherMakerParameters{ModelVersion: WeatherModelVersion, Policy: DefaultMakerPolicy()}, RecipeScope{Series: series}, DefaultWeatherMakerSafety(), ProspectiveKalshiEventEvaluation())
}

// NewWeatherMakerRecipe builds kalshi-weather-maker-v1. The policy must be
// valid and may not use data older than the declared stale-data limits.
func NewWeatherMakerRecipe(params WeatherMakerParameters, scope RecipeScope, safety SafetyConditions, evaluation RecipeEvaluation) (*WeatherMakerRecipe, error) {
	if params.ModelVersion == "" || !params.Policy.valid() {
		return nil, errors.New("weather maker needs a model version and a valid policy")
	}
	if params.Policy.MaximumAge > safety.MaxMarketAge || params.Policy.MaximumAge > safety.MaxBookAge || params.Policy.MaximumAge > safety.MaxForecastAge {
		return nil, errors.New("weather maker policy accepts data staler than its safety conditions")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	spec := RecipeSpec{Name: WeatherMakerRecipeName, Version: 1, Parameters: raw, Scope: scope, Safety: safety, Evaluation: evaluation}
	identity, err := RecipeIdentity(spec)
	if err != nil {
		return nil, err
	}
	return &WeatherMakerRecipe{spec, identity, params}, nil
}

// Spec returns a copy of the recipe's declaration.
func (r *WeatherMakerRecipe) Spec() RecipeSpec {
	s := r.spec
	s.Parameters = slices.Clone(s.Parameters)
	s.Scope.Series = slices.Clone(s.Scope.Series)
	s.Evaluation.Diagnostics = slices.Clone(s.Evaluation.Diagnostics)
	return s
}

// IntentID derives a quote's identifier from the recipe identity, market,
// forecast and clock, so a repeated run asks for the same order.
func (r *WeatherMakerRecipe) IntentID(ticker, predictionID string, at time.Time) string {
	return "kwm1-" + simHash(r.identity + "\n" + ticker + "\n" + predictionID + "\n" + at.UTC().Format(time.RFC3339Nano))[:32]
}

// Decide applies the maker policy to every market in scope with an open
// forecast. A market already settled or already quoted is left alone.
func (r *WeatherMakerRecipe) Decide(s RecipeSnapshot) ([]RecipeDecision, error) {
	latest := map[string]storage.KalshiWeatherPrediction{}
	for _, p := range s.Forecasts {
		if p.ModelVersion != r.params.ModelVersion || !p.CloseTime.After(s.AsOf) || !r.spec.Scope.Contains(p.MarketTicker) {
			continue
		}
		old, ok := latest[p.MarketTicker]
		if !ok || p.AsOf.After(old.AsOf) || p.AsOf.Equal(old.AsOf) && (p.RecordedAt.After(old.RecordedAt) || p.RecordedAt.Equal(old.RecordedAt) && p.ID > old.ID) {
			latest[p.MarketTicker] = p
		}
	}
	resting := map[string]bool{}
	for _, q := range s.Sleeve.Resting {
		resting[q.MarketTicker] = true
	}
	in := makerInputs{predictions: s.Forecasts, settlements: s.Outcomes, markets: s.Markets, cash: s.Sleeve.CashMicros, pending: s.Sleeve.pendingMicros(), inventory: s.Sleeve.inventoryMicros()}
	decisions := []RecipeDecision{}
	for _, ticker := range slices.Sorted(maps.Keys(latest)) {
		abstain := func(reason string) { decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: reason}) }
		if slices.Contains(s.Sleeve.Settled, ticker) {
			abstain("market_settled")
			continue
		}
		if resting[ticker] {
			abstain("quote_resting")
			continue
		}
		var market *storage.KalshiMarket
		for i := range s.Markets {
			if s.Markets[i].Ticker == ticker {
				market = &s.Markets[i]
				break
			}
		}
		if market == nil {
			abstain("known_open_market_unavailable")
			continue
		}
		var event *SnapshotEvent
		for i := range s.Events {
			e := &s.Events[i]
			if e.Ticker == market.EventTicker && (event == nil || e.ObservedAt.After(event.ObservedAt)) {
				event = e
			}
		}
		if event == nil {
			abstain("fee_evidence_unavailable")
			continue
		}
		in.event = event.EventObservation
		in.books = nil
		for _, b := range s.Books {
			if b.MarketTicker == ticker {
				in.books = append(in.books, b)
			}
		}
		prediction := latest[ticker]
		d, err := decideWeatherMaker(in, r.IntentID(ticker, prediction.ID, s.AsOf), ticker, prediction.ID, s.AsOf, r.params.Policy)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ticker, err)
		}
		if d.Intent == nil {
			abstain(d.Reason)
			continue
		}
		q := *d.Intent
		in.pending += q.ReservedMicros
		decisions = append(decisions, RecipeDecision{Subject: ticker, Reason: "calibrated_net_edge", Intents: []RecipeIntent{{Order: q.Order, PostOnly: q.PostOnly, ExpiresAt: q.ExpiresAt, ReservedMicros: q.ReservedMicros, FeeBoundMicros: q.FeeBoundMicros, Maker: &q}}})
	}
	return decisions, nil
}

// CalibrationNeed is the maker policy's calibration rule.
func (r *WeatherMakerRecipe) CalibrationNeed() CalibrationNeed {
	return CalibrationNeed{ModelVersion: r.params.ModelVersion, MinimumBucketSettled: r.params.Policy.MinimumBucketSettled, MinimumProbability: r.params.Policy.MinimumProbability}
}
