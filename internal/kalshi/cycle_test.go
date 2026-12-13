package kalshi

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// cycleStore is the memory store with an empty weather history: the longshot
// recipe reads no forecasts.
type cycleStore struct{ *storage.Memory }

func (cycleStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return nil, nil
}
func (cycleStore) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return nil, nil
}

const longshotLevels = `{"yes_dollars":[["0.03","50"]],"no_dollars":[["0.90","5"],["0.95","40"]]}`

var cycleStart = time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC) // 10:00 in New York

// recordMarket stores a longshot market, its event and a book.
func recordMarket(t *testing.T, s cycleStore, ticker string, closeAt, observed time.Time) {
	t.Helper()
	ctx := context.Background()
	event := ticker[:strings.LastIndex(ticker, "-")]
	if _, err := s.RecordKalshiData(ctx, []storage.KalshiMarket{longshotMarket(ticker, event, longshotSeries, closeAt, observed)}, []storage.KalshiOrderBook{longshotBook(ticker, longshotLevels, observed.Add(time.Minute))}); err != nil {
		t.Fatal(err)
	}
	e := longshotEvent(t, event, observed.Add(-time.Minute))
	record, err := e.StorageRecord()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiEvents(ctx, []storage.KalshiEvent{record}); err != nil {
		t.Fatal(err)
	}
}

func recordBook(t *testing.T, s cycleStore, ticker string, observed time.Time) {
	t.Helper()
	if _, err := s.RecordKalshiData(context.Background(), nil, []storage.KalshiOrderBook{longshotBook(ticker, longshotLevels, observed)}); err != nil {
		t.Fatal(err)
	}
}

func recordResult(t *testing.T, s cycleStore, ticker string, closeAt time.Time, result string) {
	t.Helper()
	settled := closeAt.Add(time.Hour)
	raw := fmt.Sprintf(`{"market":{"ticker":%q,"status":"finalized","market_type":"binary","result":%q,"settlement_ts":%q,"close_time":%q}}`, ticker, result, settled.Format(time.RFC3339), closeAt.Format(time.RFC3339))
	r, err := storage.NewKalshiResult(raw, simHash(raw), storage.KalshiResultSourceMarkets, settled)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiResult(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// cycleBook opens a $10,000 paper book with one rehearsal sleeve running the
// recipe, and returns the cycle options.
func cycleBook(t *testing.T, s cycleStore, recipe Recipe) CycleOptions {
	t.Helper()
	registry := NewRecipeRegistry()
	identity, err := registry.Register(recipe)
	if err != nil {
		t.Fatal(err)
	}
	p := newPaperBook(t, s.Memory, 10000*dollarMicros)
	if err := p.OpenRecipeSleeve("rehearsal", storage.KalshiSleeveRehearsal, identity, 1000*dollarMicros, cycleStart.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	return CycleOptions{Recipes: registry}
}

// cycle reloads the book from the store, runs one cycle and saves it, as
// the worker does after a restart.
func cycle(t *testing.T, s cycleStore, opts CycleOptions, now time.Time) (CycleReport, *PaperBook) {
	t.Helper()
	ctx := context.Background()
	p, err := OpenPaperBook(ctx, s, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	report, err := RunCycle(ctx, s, p, opts, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	return report, p
}

func longshotWith(t *testing.T, execution string, brake int64) *LongshotRecipe {
	t.Helper()
	p := DefaultLongshotParameters()
	p.Execution = execution
	safety := DefaultLongshotSafety()
	safety.DailyLossBrakeMicros = brake
	r, err := NewLongshotRecipe(p, RecipeScope{Series: []string{"KXLS"}}, safety, ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCycleTakerIntentFillsOnTheNextBookAndSettles(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	closeAt := cycleStart.Add(6 * time.Hour)
	recordMarket(t, s, "KXLS-E1-B1", closeAt, cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "taker", 5*dollarMicros))

	// The recipe asks for a taker intent; it rests until a later book.
	r, p := cycle(t, s, opts, cycleStart)
	sleeve := r.Sleeves[0]
	if sleeve.RecipeLabel != "kalshi-longshot-v1" || sleeve.Stopped != "" || len(sleeve.Placed) != 1 || len(sleeve.Filled) != 0 {
		t.Fatalf("first cycle %+v", sleeve)
	}
	state, _ := p.SleeveState("rehearsal")
	if len(state.Resting) != 1 || state.Resting[0].Side != "no" || state.Resting[0].Contracts != 10 {
		t.Fatalf("resting %+v", state)
	}
	if r.Watched != 1 {
		t.Fatalf("the quoted market was not watched: %+v", r)
	}

	// No new book: the intent keeps resting and nothing is asked again.
	version := p.Version()
	r, p = cycle(t, s, opts, cycleStart.Add(time.Minute))
	if len(r.Sleeves[0].Placed) != 0 || len(r.Sleeves[0].Filled) != 0 || r.Sleeves[0].Abstained["intent_resting"] != 1 || p.Version() != version {
		t.Fatalf("cycle without a new book %+v, version %d", r.Sleeves[0], p.Version())
	}

	// The next book fills it as a taker: 10 NO at 97 cents.
	recordBook(t, s, "KXLS-E1-B1", cycleStart.Add(5*time.Minute))
	r, p = cycle(t, s, opts, cycleStart.Add(10*time.Minute))
	if len(r.Sleeves[0].Filled) != 1 || r.Sleeves[0].Fills != 1 || r.Sleeves[0].Abstained["position_held"] != 1 {
		t.Fatalf("fill cycle %+v", r.Sleeves[0])
	}
	report := p.Report().Sleeves[0]
	if report.Report.Positions["KXLS-E1-B1/no"] != 10 || report.Report.ReservedMicros != 0 || report.Recipe != opts.Recipes.byLabel["kalshi-longshot-v1"] {
		t.Fatalf("sleeve after fill %+v", report)
	}

	// Kalshi finalizes YES: the sleeve loses, and the brake stops a new market.
	recordResult(t, s, "KXLS-E1-B1", closeAt, "yes")
	later := closeAt.Add(2 * time.Hour)
	recordMarket(t, s, "KXLS-E2-B1", later.Add(6*time.Hour), later.Add(-2*time.Minute))
	r, p = cycle(t, s, opts, later)
	sleeve = r.Sleeves[0]
	if !reflect.DeepEqual(sleeve.Settled, []string{"KXLS-E1-B1"}) || sleeve.Stopped != "daily_loss_brake" || sleeve.RealizedDay >= -5*dollarMicros || len(sleeve.Placed) != 0 {
		t.Fatalf("settlement cycle %+v", sleeve)
	}
	if got := p.Report().Sleeves[0].Report; got.Positions["KXLS-E1-B1/no"] != 0 || got.PayoutMicros != 0 {
		t.Fatalf("settled sleeve %+v", got)
	}

	// A restart repeats nothing: the reloaded book is unchanged by a rerun.
	version = p.Version()
	before := p.Report()
	r, p = cycle(t, s, opts, later)
	if p.Version() != version || !reflect.DeepEqual(p.Report(), before) || len(r.Sleeves[0].Settled) != 0 {
		t.Fatalf("rerun changed the book: version %d -> %d, %+v", version, p.Version(), r.Sleeves[0])
	}
	// The next New York day lifts the brake.
	next := later.Add(12 * time.Hour)
	recordMarket(t, s, "KXLS-E3-B1", next.Add(6*time.Hour), next.Add(-2*time.Minute))
	if r, _ := cycle(t, s, opts, next); r.Sleeves[0].Stopped != "" || len(r.Sleeves[0].Placed) != 1 {
		t.Fatalf("next day %+v", r.Sleeves[0])
	}
}

func TestCycleCancelsOnStaleBookAndStopsWhenPaused(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recordMarket(t, s, "KXLS-E1-B1", cycleStart.Add(6*time.Hour), cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "maker", 25*dollarMicros))

	r, _ := cycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 1 {
		t.Fatalf("maker intent %+v", r.Sleeves[0])
	}
	// A newer market row arrives without a book. At 14m30s the book is more
	// than 15 minutes old, before the quote itself would expire.
	m := longshotMarket("KXLS-E1-B1", "KXLS-E1", longshotSeries, cycleStart.Add(6*time.Hour), cycleStart.Add(10*time.Minute))
	if _, err := s.RecordKalshiData(context.Background(), []storage.KalshiMarket{m}, nil); err != nil {
		t.Fatal(err)
	}
	r, p := cycle(t, s, opts, cycleStart.Add(14*time.Minute+30*time.Second))
	if r.Sleeves[0].Stopped != "no_fresh_book" || len(r.Sleeves[0].Cancelled) != 1 || r.Sleeves[0].Cancelled[0].Reason != "no_fresh_book" {
		t.Fatalf("stale cycle %+v", r.Sleeves[0])
	}
	if state, _ := p.SleeveState("rehearsal"); len(state.Resting) != 0 {
		t.Fatalf("stale book left a resting intent %+v", state)
	}
	log, err := s.KalshiBookLog(context.Background(), "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	last := log.Commands[len(log.Commands)-1]
	if last.Kind != storage.KalshiBookCancel || !strings.Contains(string(last.Payload), `"reason":"no_fresh_book"`) {
		t.Fatalf("cancel reason not recorded: %+v %s", last, last.Payload)
	}

	// Paused, a fresh book places nothing.
	if err := p.Pause(cycleStart.Add(20 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	recordBook(t, s, "KXLS-E1-B1", cycleStart.Add(21*time.Minute))
	r, _ = cycle(t, s, opts, cycleStart.Add(22*time.Minute))
	if r.Sleeves[0].Stopped != "book_paused" || len(r.Sleeves[0].Placed) != 0 || !r.Paused {
		t.Fatalf("paused cycle %+v", r)
	}
}

func TestCycleEnforcesTheBookCapAndSkipsUnknownRecipes(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recordMarket(t, s, "KXLS-E1-B1", cycleStart.Add(6*time.Hour), cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "taker", 25*dollarMicros))
	opts.BookRiskFraction, opts.BookLossBrakeFraction = 0.0005, 0.0005 // $5 of $10,000
	r, _ := cycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 0 || !reflect.DeepEqual(r.Sleeves[0].Refused, []CycleRefusal{{"KXLS-E1-B1", "book_cap"}}) {
		t.Fatalf("book cap %+v", r.Sleeves[0])
	}
	opts.BookRiskFraction = 0.25
	if _, err := RunCycle(context.Background(), s, &PaperBook{}, opts, cycleStart); err == nil {
		t.Fatal("a book cap above 20% was accepted")
	}
	r, _ = cycle(t, s, CycleOptions{Recipes: NewRecipeRegistry()}, cycleStart)
	if r.Sleeves[0].Stopped != "recipe_unknown" {
		t.Fatalf("unknown recipe %+v", r.Sleeves[0])
	}
}

func TestDefaultRecipeRegistryFindsRecipesByLabel(t *testing.T) {
	registry, err := DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"kalshi-weather-maker-v1", "kalshi-longshot-v1", "kalshi-weather-two-sided-v1"} {
		recipe, identity, ok := registry.LookupLabel(label)
		if !ok || recipe.Spec().Label() != label || len(identity) != 64 {
			t.Fatal(label, ok, identity)
		}
		if again, ok := registry.Lookup(identity); !ok || again != recipe {
			t.Fatal("identity lookup differs", label)
		}
	}
	if _, _, ok := registry.LookupLabel("kalshi-unknown-v1"); ok {
		t.Fatal("found an unknown recipe")
	}
}
