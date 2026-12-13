package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// collectSource answers each series and market from a table of errors and
// records what it was asked for. A market with no error is stored as results
// says, defaulting to a yes.
type collectSource struct {
	errs    map[string]error
	asked   []string
	results map[string]string
	read    []string
}

func (s *collectSource) RecordResult(ctx context.Context, store kalshi.ResultStore, ticker string) (storage.KalshiResult, bool, error) {
	s.read = append(s.read, ticker)
	if err := s.errs[ticker]; err != nil {
		return storage.KalshiResult{}, false, err
	}
	outcome := s.results[ticker]
	if outcome == "" {
		outcome = "yes"
	}
	r := testResult(ticker, outcome)
	stored, err := store.RecordKalshiResult(ctx, r)
	return r, stored, err
}

func testResult(ticker, result string) storage.KalshiResult {
	market := map[string]any{"ticker": ticker, "status": "finalized", "market_type": "binary", "result": result, "close_time": "2026-12-12T06:00:00Z", "settlement_ts": "2026-12-12T15:00:00Z"}
	if result == "void" {
		market["result"] = ""
	}
	raw, _ := json.Marshal(map[string]any{"market": market})
	sum := sha256.Sum256(raw)
	r, err := storage.NewKalshiResult(string(raw), hex.EncodeToString(sum[:]), storage.KalshiResultSourceMarkets, time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	if err != nil {
		panic(err)
	}
	return r
}

func (s *collectSource) CollectSeries(_ context.Context, _ kalshi.CollectStore, series string) (kalshi.SeriesCollection, error) {
	s.asked = append(s.asked, series)
	if err := s.errs[series]; err != nil {
		return kalshi.SeriesCollection{Pages: 1}, err
	}
	return kalshi.SeriesCollection{Pages: 2, Markets: 4, Events: 2, Books: 4}, nil
}

func TestNewKalshiCollectWorkerRefusesBadSettings(t *testing.T) {
	source := &collectSource{}
	for name, err := range map[string]error{
		"no source": func() error { _, err := NewKalshiCollectWorker(nil, []string{"KX"}, time.Hour); return err }(),
		"no series": func() error { _, err := NewKalshiCollectWorker(source, nil, time.Hour); return err }(),
		"too often": func() error { _, err := NewKalshiCollectWorker(source, []string{"KX"}, time.Second); return err }(),
	} {
		if err == nil {
			t.Fatal(name, "admitted")
		}
	}
}

func TestKalshiCollectCycleStopsOnlyForSharedFailures(t *testing.T) {
	store := storage.NewMemory()
	series := []string{"KXA", "KXB", "KXC"}
	for _, tc := range []struct {
		name   string
		errs   map[string]error
		asked  []string
		failed []string
	}{
		{"all succeed", nil, series, []string{}},
		{"provider error moves on", map[string]error{"KXA": errors.New("HTTP 500")}, series, []string{"KXA"}},
		{"capture failure stops the run", map[string]error{"KXA": kalshi.ErrCapture}, []string{"KXA"}, series},
		{"rate limit stops the run", map[string]error{"KXB": kalshi.ErrRateLimited}, []string{"KXA", "KXB"}, []string{"KXB", "KXC"}},
	} {
		source := &collectSource{errs: tc.errs}
		w, err := NewKalshiCollectWorker(source, series, DefaultKalshiCollectInterval)
		if err != nil {
			t.Fatal(err)
		}
		run, err := w.Cycle(context.Background(), store, time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC))
		if (err == nil) != (len(tc.failed) == 0) || !slices.Equal(source.asked, tc.asked) || !slices.Equal(run.Failed, tc.failed) {
			t.Fatal(tc.name, source.asked, run.Failed, err)
		}
		if run.Series["KXA"].Pages == 0 {
			t.Fatal(tc.name, "lost the counts", run.Series)
		}
	}
}

func TestKalshiCollectCycleRecordsResultsOfWatchedMarkets(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	closed := now.Add(-9 * time.Hour)
	if _, err := store.WatchKalshiResults(ctx, []storage.KalshiResultWatch{
		{MarketTicker: "KXA-1", Reason: "position", CloseTime: closed},
		{MarketTicker: "KXA-2", Reason: "intent", CloseTime: closed.Add(time.Minute)},
		{MarketTicker: "KXA-3", Reason: "forecast", CloseTime: closed.Add(2 * time.Minute)},
		{MarketTicker: "KXA-4", Reason: "position", CloseTime: closed.Add(3 * time.Minute)},
		{MarketTicker: "KXA-OPEN", Reason: "position", CloseTime: now.Add(time.Hour)},
		{MarketTicker: "KXA-OLD", Reason: "position", CloseTime: now.AddDate(0, 0, -31)},
	}); err != nil {
		t.Fatal(err)
	}
	source := &collectSource{
		errs:    map[string]error{"KXA-3": kalshi.ErrNoResult, "KXA-4": errors.New("HTTP 500")},
		results: map[string]string{"KXA-2": "void"},
	}
	w, err := NewKalshiCollectWorker(source, []string{"KXA"}, DefaultKalshiCollectInterval)
	if err != nil {
		t.Fatal(err)
	}
	run, err := w.Cycle(ctx, store, now)
	if err == nil || !slices.Equal(source.read, []string{"KXA-1", "KXA-2", "KXA-3", "KXA-4"}) {
		t.Fatal("open, old or settled markets were polled, or the failure was lost", source.read, err)
	}
	if got := run.Results; got.Scored != 1 || got.Unscored != 1 || got.Waiting != 1 || !slices.Equal(got.Failed, []string{"KXA-4"}) {
		t.Fatalf("%+v", got)
	}
	// Stored results are not asked for again; the waiting and failed are.
	source.errs, source.read = nil, nil
	if _, err := w.Cycle(ctx, store, now); err != nil || !slices.Equal(source.read, []string{"KXA-3", "KXA-4"}) {
		t.Fatal(source.read, err)
	}
	// A rate limit stops the result pass.
	if _, err := store.WatchKalshiResults(ctx, []storage.KalshiResultWatch{{MarketTicker: "KXA-5", Reason: "position", CloseTime: closed}, {MarketTicker: "KXA-6", Reason: "position", CloseTime: closed}}); err != nil {
		t.Fatal(err)
	}
	source.errs, source.read = map[string]error{"KXA-5": kalshi.ErrRateLimited}, nil
	if _, err := w.Cycle(ctx, store, now); !errors.Is(err, kalshi.ErrRateLimited) || !slices.Equal(source.read, []string{"KXA-5"}) {
		t.Fatal(source.read, err)
	}
	// A series that stops the run skips the result pass.
	source.errs, source.read = map[string]error{"KXA": kalshi.ErrCapture}, nil
	if _, err := w.Cycle(ctx, store, now); !errors.Is(err, kalshi.ErrCapture) || len(source.read) != 0 {
		t.Fatal(source.read, err)
	}
}

func TestKalshiCollectRunWaitsAndReportsReadiness(t *testing.T) {
	store := storage.NewMemory()
	start := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	var nilWorker *KalshiCollectWorker
	if got := nilWorker.Readiness(start); got.Status != "not_configured" || got.Code != "kalshi_collection_not_configured" {
		t.Fatal(got)
	}
	source := &collectSource{}
	w, err := NewKalshiCollectWorker(source, DefaultKalshiCollectSeries, DefaultKalshiCollectInterval)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Readiness(start); got.Ready || got.Code != "kalshi_collection_not_started" {
		t.Fatal(got)
	}
	clock := &weatherClock{at: start, stop: 2}
	w.Run(context.Background(), store, clock)
	if !slices.Equal(clock.waits, []time.Duration{15 * time.Minute, 15 * time.Minute}) || len(source.asked) != 4 {
		t.Fatal(clock.waits, source.asked)
	}
	got := w.Readiness(clock.at)
	if !got.Ready || got.Code != "kalshi_collection_running" || !slices.Equal(got.EvidenceRefs, []string{"kalshi_series:KXHIGHCHI", "kalshi_series:KXHIGHNY"}) {
		t.Fatal(got)
	}
	// Failures leave it ready until two intervals pass with no success.
	source.errs = map[string]error{"KXHIGHCHI": errors.New("HTTP 503")}
	clock = &weatherClock{at: clock.at, stop: 1}
	w.Run(context.Background(), store, clock)
	if got := w.Readiness(clock.at); !got.Ready {
		t.Fatal("two intervals since the last success", got)
	}
	if got := w.Readiness(clock.at.Add(time.Minute)); got.Ready || got.Status != "degraded" || got.Code != "kalshi_collection_stale" {
		t.Fatal(got)
	}
	// A rate limit waits two intervals.
	source.errs = map[string]error{"KXHIGHCHI": kalshi.ErrRateLimited}
	clock = &weatherClock{at: clock.at, stop: 1}
	w.Run(context.Background(), store, clock)
	if !slices.Equal(clock.waits, []time.Duration{30 * time.Minute}) {
		t.Fatal(clock.waits)
	}
	// A worker that never succeeded is stale after two intervals.
	never, _ := NewKalshiCollectWorker(&collectSource{errs: map[string]error{"KXHIGHCHI": errors.New("down"), "KXHIGHNY": errors.New("down")}}, DefaultKalshiCollectSeries, DefaultKalshiCollectInterval)
	clock = &weatherClock{at: start, stop: 1}
	never.Run(context.Background(), store, clock)
	if got := never.Readiness(start.Add(30 * time.Minute)); got.Code != "kalshi_collection_not_started" {
		t.Fatal(got)
	}
	if got := never.Readiness(start.Add(31 * time.Minute)); got.Code != "kalshi_collection_stale" {
		t.Fatal(got)
	}
}

func TestKalshiCollectReadinessRoute(t *testing.T) {
	store := storage.NewMemory()
	clock := &weatherClock{at: time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC), stop: 1}
	get := func(h http.Handler) domain.ReadinessReport {
		r := httptest.NewRequest(http.MethodGet, "/v1/readiness/kalshi_collection", nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var report domain.ReadinessReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return report
	}
	if got := get(handlerWithOptions(store, "token", clock, ServiceOptions{})); got.Ready || got.Capabilities[KalshiCollectionCapability].Status != "not_configured" {
		t.Fatalf("%+v", got)
	}
	w, err := NewKalshiCollectWorker(&collectSource{}, DefaultKalshiCollectSeries, DefaultKalshiCollectInterval)
	if err != nil {
		t.Fatal(err)
	}
	w.Run(context.Background(), store, clock)
	if got := get(handlerWithOptions(store, "token", clock, ServiceOptions{KalshiCollect: w})); !got.Ready || !got.Capabilities[KalshiCollectionCapability].Ready {
		t.Fatalf("%+v", got)
	}
}
