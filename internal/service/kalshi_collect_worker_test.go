package service

import (
	"context"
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

// collectSource answers each series from a table of errors and records the
// series it was asked for.
type collectSource struct {
	errs  map[string]error
	asked []string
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
		run, err := w.Cycle(context.Background(), store)
		if (err == nil) != (len(tc.failed) == 0) || !slices.Equal(source.asked, tc.asked) || !slices.Equal(run.Failed, tc.failed) {
			t.Fatal(tc.name, source.asked, run.Failed, err)
		}
		if run.Series["KXA"].Pages == 0 {
			t.Fatal(tc.name, "lost the counts", run.Series)
		}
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
