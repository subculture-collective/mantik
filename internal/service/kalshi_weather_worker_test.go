package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type weatherWorkerStore struct {
	*storage.Memory
	forecast    []string
	forecastV2  []string
	unsettled   []string
	predictions []storage.KalshiWeatherPrediction
	settlements []storage.KalshiWeatherSettlement
	asked       [][2]time.Time
	err         error
}

func (s *weatherWorkerStore) RecordKalshiWeatherPrediction(_ context.Context, p storage.KalshiWeatherPrediction) (storage.KalshiWeatherPrediction, error) {
	s.predictions = append(s.predictions, p)
	return p, nil
}
func (s *weatherWorkerStore) RecordKalshiWeatherSettlement(_ context.Context, v storage.KalshiWeatherSettlement) error {
	s.settlements = append(s.settlements, v)
	return nil
}
func (s *weatherWorkerStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return s.predictions, nil
}
func (s *weatherWorkerStore) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return s.settlements, nil
}
func (s *weatherWorkerStore) KalshiWeatherForecastTickers(_ context.Context, version string, _ time.Time) ([]string, error) {
	switch version {
	case kalshi.WeatherModelVersion:
		return s.forecast, s.err
	case kalshi.WeatherModelVersionV2:
		return s.forecastV2, s.err
	}
	return nil, errors.New("wrong model version")
}
func (s *weatherWorkerStore) KalshiWeatherUnsettled(_ context.Context, from, to time.Time) ([]string, error) {
	s.asked = append(s.asked, [2]time.Time{from, to})
	return s.unsettled, s.err
}

// weatherSource answers from fixed tables and records what it was asked.
type weatherSource struct {
	markets    []kalshi.WeatherCandidate
	listErr    error
	predictErr map[string]error
	settleErr  map[string]error
	predicted  []string
	settled    []string
	lists      int
}

func (s *weatherSource) OpenWeatherMarkets(context.Context, time.Time) ([]kalshi.WeatherCandidate, error) {
	s.lists++
	return s.markets, s.listErr
}
func (s *weatherSource) PredictWeather(ctx context.Context, store kalshi.WeatherStore, ticker string) (storage.KalshiWeatherPrediction, error) {
	s.predicted = append(s.predicted, ticker)
	if err := s.predictErr[ticker]; err != nil {
		return storage.KalshiWeatherPrediction{}, err
	}
	return store.RecordKalshiWeatherPrediction(ctx, storage.KalshiWeatherPrediction{MarketTicker: ticker})
}
func (s *weatherSource) SettleWeather(ctx context.Context, store kalshi.WeatherStore, ticker string) error {
	s.settled = append(s.settled, ticker)
	if err := s.settleErr[ticker]; err != nil {
		return err
	}
	return store.RecordKalshiWeatherSettlement(ctx, storage.KalshiWeatherSettlement{MarketTicker: ticker})
}

// weatherClock moves time forward by each wait and stops after stop waits.
type weatherClock struct {
	at    time.Time
	waits []time.Duration
	stop  int
}

func (c *weatherClock) Now() time.Time { return c.at }
func (c *weatherClock) Wait(_ context.Context, d time.Duration) error {
	c.waits = append(c.waits, d)
	c.at = c.at.Add(d)
	if len(c.waits) >= c.stop {
		return context.Canceled
	}
	return nil
}

func newYork(t *testing.T, value string) time.Time {
	t.Helper()
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", value, zone)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestKalshiWeatherCycleForecastsOnceFromTenNewYork(t *testing.T) {
	outage := errors.New("NOAA is down")
	source := &weatherSource{
		markets: []kalshi.WeatherCandidate{
			{Ticker: "KXHIGHNY-26DEC14-T40"},
			{Ticker: "KXHIGHNY-26DEC14-T41"},
			{Ticker: "KXHIGHCHI-26DEC14-T30"},
			{Ticker: "KXHIGHAUS-26DEC14-T60"},
			{Ticker: "KXHIGHNY-26DEC13-T40", Skip: "weather baseline requires an open next-day market"},
		},
		predictErr: map[string]error{"KXHIGHCHI-26DEC14-T30": outage},
		settleErr:  map[string]error{"KXHIGHNY-26DEC12-T39": kalshi.ErrNoSettlement},
	}
	store := &weatherWorkerStore{Memory: storage.NewMemory(), forecast: []string{"KXHIGHNY-26DEC14-T41"}, forecastV2: []string{"KXHIGHAUS-26DEC14-T60"}, unsettled: []string{"KXHIGHNY-26DEC11-T38", "KXHIGHNY-26DEC12-T39"}}
	w, err := NewKalshiWeatherWorker(source)
	if err != nil {
		t.Fatal(err)
	}

	early := newYork(t, "2026-12-13 09:59")
	got, err := w.Cycle(context.Background(), store, early)
	if err != nil || got.Forecasts || source.lists != 0 || got.Settled != 1 || got.Waiting != 1 {
		t.Fatalf("before 10:00: %+v %v", got, err)
	}
	if from, to := store.asked[0][0], store.asked[0][1]; !to.Equal(early) || !from.Equal(early.AddDate(0, 0, -30)) {
		t.Fatal("settlement window", from, to)
	}

	// One market's missing data, while another market is forecast, is a gap
	// for the next cycle and does not fail this one.
	got, err = w.Cycle(context.Background(), store, newYork(t, "2026-12-13 10:00"))
	if err != nil || len(got.Gaps) != 1 || !strings.Contains(got.Gaps[0], "KXHIGHCHI-26DEC14-T30") {
		t.Fatal("a one-market gap failed the cycle", got.Gaps, err)
	}
	if got.Forecast != 1 || got.Already != 2 || got.Failed != 1 || got.Settled != 1 || got.Waiting != 1 || got.Skipped[source.markets[4].Skip] != 1 || len(got.Skipped) != 1 || !got.Forecasts {
		t.Fatalf("%+v", got)
	}
	// The market already forecast and the skipped one are never read.
	if !slices.Equal(source.predicted, []string{"KXHIGHNY-26DEC14-T40", "KXHIGHCHI-26DEC14-T30"}) {
		t.Fatal(source.predicted)
	}
	// When nothing can be forecast, the outage fails the cycle.
	store.forecast = append(store.forecast, "KXHIGHNY-26DEC14-T40")
	got, err = w.Cycle(context.Background(), store, newYork(t, "2026-12-13 10:30"))
	if !errors.Is(err, outage) || got.Forecast != 0 || len(got.Gaps) != 0 {
		t.Fatal("an outage was not reported", got, err)
	}

	source.listErr = errors.New("Kalshi is down")
	if got, err := w.Cycle(context.Background(), store, newYork(t, "2026-12-13 11:00")); err == nil || got.Settled != 1 {
		t.Fatal("a listing outage stopped settlement", got, err)
	}
	store.err = errors.New("database is down")
	if _, err := w.Cycle(context.Background(), store, early); !errors.Is(err, store.err) {
		t.Fatal(err)
	}
}

func TestKalshiWeatherRunRetriesAndReportsReadiness(t *testing.T) {
	if (*KalshiWeatherWorker)(nil).Readiness(time.Now()).Status != "not_configured" {
		t.Fatal("nil worker")
	}
	if _, err := NewKalshiWeatherWorker(nil); err == nil {
		t.Fatal("worker without a source")
	}
	source := &weatherSource{markets: []kalshi.WeatherCandidate{{Ticker: "KXHIGHNY-26DEC14-T40"}}, predictErr: map[string]error{"KXHIGHNY-26DEC14-T40": errors.New("Open-Meteo is down")}}
	store := &weatherWorkerStore{Memory: storage.NewMemory()}
	w, err := NewKalshiWeatherWorker(source)
	if err != nil {
		t.Fatal(err)
	}
	start := newYork(t, "2026-12-13 12:00")
	if got := w.Readiness(start); got.Ready || got.Code != "kalshi_weather_not_started" {
		t.Fatalf("%+v", got)
	}
	clock := &weatherClock{at: start, stop: 1}
	w.Run(context.Background(), store, clock)
	if got := w.Readiness(clock.at); !got.Ready {
		t.Fatalf("one failed cycle is not yet degraded: %+v", got)
	}
	clock = &weatherClock{at: start, stop: 4}
	w.Run(context.Background(), store, clock)
	if !slices.Equal(clock.waits, []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, time.Hour}) {
		t.Fatal("retry waits", clock.waits)
	}
	if got := w.Readiness(clock.at); got.Ready || got.Status != "degraded" || got.Code != "kalshi_weather_failing" {
		t.Fatalf("%+v", got)
	}
	source.predictErr = nil
	clock = &weatherClock{at: newYork(t, "2026-12-13 09:30"), stop: 2}
	w.Run(context.Background(), store, clock)
	// The first wait ends at 10:00, so the forecast pass starts on time.
	if clock.waits[0] != 30*time.Minute || clock.waits[1] != time.Hour {
		t.Fatal("waits", clock.waits)
	}
	got := w.Readiness(clock.at)
	if !got.Ready || got.Code != "kalshi_weather_running" || !slices.Equal(got.EvidenceRefs, []string{"kalshi_market:KXHIGHNY-26DEC14-T40"}) {
		t.Fatalf("%+v", got)
	}
	if got := w.Readiness(clock.at.Add(4 * time.Hour)); got.Ready || got.Code != "kalshi_weather_stalled" {
		t.Fatalf("%+v", got)
	}
}

func TestKalshiWeatherRoutes(t *testing.T) {
	store := &weatherWorkerStore{Memory: storage.NewMemory()}
	clock := &weatherClock{at: newYork(t, "2026-12-13 12:00"), stop: 1}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	off := handlerWithOptions(store, "token", clock, ServiceOptions{})
	var report domain.ReadinessReport
	if err := json.Unmarshal(get(off, "/v1/readiness/kalshi_weather").Body.Bytes(), &report); err != nil || report.Ready || report.Capabilities[KalshiWeatherCapability].Status != "not_configured" {
		t.Fatalf("%+v %v", report, err)
	}
	var calibration kalshi.WeatherCalibration
	if w := get(off, "/v1/kalshi/calibration"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &calibration) != nil || calibration.ModelVersion != kalshi.WeatherModelVersion || calibration.Predictions != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v2 kalshi.WeatherCalibration
	if w := get(off, "/v1/kalshi/calibration/daily-high-normal-v2"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v2) != nil || v2.ModelVersion != kalshi.WeatherModelVersionV2 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get(off, "/v1/kalshi/calibration?model_version=x"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	source := &weatherSource{}
	worker, err := NewKalshiWeatherWorker(source)
	if err != nil {
		t.Fatal(err)
	}
	worker.Run(context.Background(), store, clock)
	on := handlerWithOptions(store, "token", clock, ServiceOptions{KalshiWeather: worker})
	report = domain.ReadinessReport{}
	if err := json.Unmarshal(get(on, "/v1/readiness/kalshi_weather").Body.Bytes(), &report); err != nil || !report.Ready || !report.Capabilities[KalshiWeatherCapability].Ready {
		t.Fatalf("%+v %v", report, err)
	}
	// A store without weather tables has no calibration route.
	if w := get(handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{}), "/v1/kalshi/calibration"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
