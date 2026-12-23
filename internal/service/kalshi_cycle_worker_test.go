package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// cycleStore is the memory store with an empty weather history. Before its
// first append it can let another writer save first, as a concurrent CLI
// command would.
type cycleStore struct {
	*storage.Memory
	mu        sync.Mutex
	interrupt func()
}

func (*cycleStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return nil, nil
}
func (*cycleStore) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return nil, nil
}
func (*cycleStore) KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error) {
	return nil, nil
}
func (s *cycleStore) AppendKalshiBookCommands(ctx context.Context, id string, version int64, cmds []storage.KalshiBookCommand) (int64, error) {
	s.mu.Lock()
	interrupt := s.interrupt
	s.interrupt = nil
	s.mu.Unlock()
	if interrupt != nil {
		interrupt()
	}
	return s.Memory.AppendKalshiBookCommands(ctx, id, version, cmds)
}

func cycleHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// recordLongshotMarket stores a New York high-temperature market whose YES
// ask is 5 cents, so the default longshot recipe buys NO.
func recordLongshotMarket(t *testing.T, s interface {
	RecordKalshiData(context.Context, []storage.KalshiMarket, []storage.KalshiOrderBook) (storage.KalshiReceipt, error)
	RecordKalshiEvents(context.Context, []storage.KalshiEvent) (storage.KalshiEventReceipt, error)
}, at time.Time) {
	t.Helper()
	ctx := context.Background()
	series := `{"series":{"ticker":"KXHIGHNY","category":"Climate and Weather","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://www.weather.gov/"}]}}`
	closeAt := at.Add(6 * time.Hour).Format(time.RFC3339)
	page := fmt.Sprintf(`{"markets":[{"ticker":"KXHIGHNY-26DEC15-B50","event_ticker":"KXHIGHNY-26DEC15","status":"active","close_time":%q}]}`, closeAt)
	market := storage.KalshiMarket{Ticker: "KXHIGHNY-26DEC15-B50", EventTicker: "KXHIGHNY-26DEC15", SeriesTicker: "KXHIGHNY", ResolutionSource: "NWS", ResolutionURL: "https://www.weather.gov/", Status: "active", CloseTime: closeAt, ObservedAt: at.Add(-2 * time.Minute), Original: page, SHA256: cycleHash(page), SeriesOriginal: series, SeriesSHA256: cycleHash(series)}
	levels := `{"yes_dollars":[["0.03","50"]],"no_dollars":[["0.95","40"]]}`
	source := `{"orderbook_fp":` + levels + `}`
	book := storage.KalshiOrderBook{MarketTicker: market.Ticker, ObservedAt: at.Add(-time.Minute), Book: json.RawMessage(levels), Original: source, SHA256: cycleHash(source)}
	if _, err := s.RecordKalshiData(ctx, []storage.KalshiMarket{market}, []storage.KalshiOrderBook{book}); err != nil {
		t.Fatal(err)
	}
	raw := `{"event":{"event_ticker":"KXHIGHNY-26DEC15","series_ticker":"KXHIGHNY","mutually_exclusive":true,"fee_type_override":null,"fee_multiplier_override":null}}`
	event, err := storage.NewKalshiEvent(raw, cycleHash(raw), at.Add(-3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiEvents(ctx, []storage.KalshiEvent{event}); err != nil {
		t.Fatal(err)
	}
}

func newCycleFixture(t *testing.T, at time.Time) (*cycleStore, *KalshiCycleWorker) {
	t.Helper()
	ctx := context.Background()
	s := &cycleStore{Memory: storage.NewMemory()}
	recordLongshotMarket(t, s, at)
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, identity, _ := registry.LookupLabel("kalshi-longshot-v1")
	if _, err := s.CreateKalshiBook(ctx, storage.KalshiBook{ID: "kalshi", InitialMicros: 10000000000}); err != nil {
		t.Fatal(err)
	}
	book, err := kalshi.OpenPaperBook(ctx, s, "kalshi")
	if err != nil {
		t.Fatal(err)
	}
	if err := book.OpenRecipeSleeve("rehearsal", storage.KalshiSleeveRehearsal, identity, 1000000000, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	w, err := NewKalshiCycleWorker("kalshi", DefaultKalshiCycleInterval, registry)
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

func orders(t *testing.T, s *cycleStore) int {
	t.Helper()
	log, err := s.KalshiBookLog(context.Background(), "kalshi")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range log.Commands {
		if c.Kind == storage.KalshiBookOrder {
			n++
		}
	}
	return n
}

func TestNewKalshiCycleWorkerRefusesBadSettings(t *testing.T) {
	registry := kalshi.NewRecipeRegistry()
	for _, c := range []struct {
		book     string
		interval time.Duration
		recipes  *kalshi.RecipeRegistry
	}{{"", time.Minute, registry}, {"bad book", time.Minute, registry}, {"kalshi", time.Second, registry}, {"kalshi", time.Minute, nil}} {
		if _, err := NewKalshiCycleWorker(c.book, c.interval, c.recipes); err == nil {
			t.Fatal("accepted", c)
		}
	}
}

func TestKalshiCycleRetriesOnceAfterAnotherWriterAndRepeatsNothing(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	ctx := context.Background()
	// Another writer opens a sleeve between the cycle's read and its save.
	s.interrupt = func() {
		other, err := kalshi.OpenPaperBook(ctx, s.Memory, "kalshi")
		if err != nil {
			t.Error(err)
			return
		}
		if err := other.OpenSleeve("manual", storage.KalshiSleeveTrial, 1000000000, at); err != nil {
			t.Error(err)
		}
		if err := other.Save(ctx, s.Memory); err != nil {
			t.Error(err)
		}
	}
	report, err := w.Cycle(ctx, s, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Sleeves) != 2 || len(report.Sleeves[0].Placed) != 1 || report.Sleeves[0].RecipeLabel != "kalshi-longshot-v1" || orders(t, s) != 1 {
		t.Fatalf("%+v orders %d", report, orders(t, s))
	}
	// A restart in the same cycle finds the intent resting and asks nothing.
	if report, err := w.Cycle(ctx, s, at.Add(time.Minute)); err != nil || len(report.Sleeves[0].Placed) != 0 || orders(t, s) != 1 {
		t.Fatalf("%+v %v orders %d", report, err, orders(t, s))
	}
}

func TestKalshiCycleRunReportsReadiness(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	if got := w.Readiness(at); got.Ready || got.Code != "kalshi_cycle_not_started" {
		t.Fatal(got)
	}
	clock := &weatherClock{at: at, stop: 2}
	w.Run(context.Background(), s, clock)
	if !slices.Equal(clock.waits, []time.Duration{15 * time.Minute, 15 * time.Minute}) {
		t.Fatal(clock.waits)
	}
	if got := w.Readiness(clock.at); !got.Ready || got.Code != "kalshi_cycle_running" || !slices.Equal(got.EvidenceRefs, []string{"kalshi_paper_book:kalshi"}) {
		t.Fatal(got)
	}
	if got := w.Readiness(clock.at.Add(31 * time.Minute)); got.Ready || got.Code != "kalshi_cycle_stale" {
		t.Fatal(got)
	}
	var none *KalshiCycleWorker
	if got := none.Readiness(at); got.Status != "not_configured" {
		t.Fatal(got)
	}
	// A missing book fails every cycle, so readiness never turns ready.
	missing, err := NewKalshiCycleWorker("missing", DefaultKalshiCycleInterval, kalshi.NewRecipeRegistry())
	if err != nil {
		t.Fatal(err)
	}
	clock = &weatherClock{at: at, stop: 3}
	missing.Run(context.Background(), s, clock)
	if got := missing.Readiness(clock.at); got.Ready || got.Code != "kalshi_cycle_stale" {
		t.Fatal(got)
	}
}

func TestKalshiCycleReadinessRoute(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	clock := &weatherClock{at: at, stop: 1}
	get := func(h http.Handler) domain.ReadinessReport {
		r := httptest.NewRequest(http.MethodGet, "/v1/readiness/kalshi_cycle", nil)
		r.Header.Set("Authorization", "Bearer token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var report domain.ReadinessReport
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return report
	}
	if got := get(handlerWithOptions(s.Memory, "token", clock, ServiceOptions{})); got.Ready || got.Capabilities[KalshiCycleCapability].Status != "not_configured" {
		t.Fatalf("%+v", got)
	}
	w.Run(context.Background(), s, clock)
	if got := get(handlerWithOptions(s.Memory, "token", clock, ServiceOptions{KalshiCycle: w})); !got.Ready || !got.Capabilities[KalshiCycleCapability].Ready {
		t.Fatalf("%+v", got)
	}
}
