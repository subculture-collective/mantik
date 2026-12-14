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

type claimsWorkerStore struct {
	*storage.Memory
	lastDOL     time.Time
	forecast    []string
	unresulted  []string
	predictions []storage.KalshiClaimsPrediction
	asked       [][2]time.Time
	err         error
}

func (s *claimsWorkerStore) RecordKalshiClaimsFetch(context.Context, storage.KalshiClaimsFetch, []storage.KalshiClaimsValue) (int, error) {
	return 0, s.err
}
func (s *claimsWorkerStore) KalshiClaimsValues(context.Context, string, time.Time) ([]storage.KalshiClaimsValue, error) {
	return []storage.KalshiClaimsValue{}, s.err
}
func (s *claimsWorkerStore) RecordKalshiClaimsPrediction(_ context.Context, p storage.KalshiClaimsPrediction) (storage.KalshiClaimsPrediction, error) {
	s.predictions = append(s.predictions, p)
	return p, s.err
}
func (s *claimsWorkerStore) KalshiClaimsLastFetch(context.Context, string) (time.Time, error) {
	return s.lastDOL, s.err
}
func (s *claimsWorkerStore) KalshiClaimsForecastTickers(_ context.Context, version string, _ time.Time) ([]string, error) {
	if version != kalshi.ClaimsModelVersion {
		return nil, errors.New("wrong model version")
	}
	return s.forecast, s.err
}
func (s *claimsWorkerStore) KalshiClaimsUnresulted(_ context.Context, from, to time.Time) ([]string, error) {
	s.asked = append(s.asked, [2]time.Time{from, to})
	return s.unresulted, s.err
}
func (s *claimsWorkerStore) KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error) {
	return s.predictions, s.err
}
func (s *claimsWorkerStore) KalshiClaimsResults(context.Context, time.Time) ([]storage.KalshiResult, error) {
	return []storage.KalshiResult{}, s.err
}

// claimsSource answers from fixed tables and records what it was asked.
type claimsSource struct {
	markets    []kalshi.ClaimsCandidate
	advanceErr error
	historyErr error
	predictErr map[string]error
	resultErr  map[string]error
	predicted  []string
	resulted   []string
	histories  int
}

func (s *claimsSource) CollectClaimsAdvance(context.Context, kalshi.ClaimsStore, time.Time) (int, error) {
	return 1, s.advanceErr
}
func (s *claimsSource) CollectClaimsHistory(context.Context, kalshi.ClaimsStore, time.Time) (int, error) {
	s.histories++
	return 300, s.historyErr
}
func (s *claimsSource) OpenClaimsMarkets(context.Context, time.Time) ([]kalshi.ClaimsCandidate, error) {
	return s.markets, nil
}
func (s *claimsSource) PredictClaims(ctx context.Context, store kalshi.ClaimsStore, ticker string) (storage.KalshiClaimsPrediction, error) {
	s.predicted = append(s.predicted, ticker)
	if err := s.predictErr[ticker]; err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	return store.RecordKalshiClaimsPrediction(ctx, storage.KalshiClaimsPrediction{MarketTicker: ticker})
}
func (s *claimsSource) RecordResult(_ context.Context, _ kalshi.ResultStore, ticker string) (storage.KalshiResult, bool, error) {
	s.resulted = append(s.resulted, ticker)
	return storage.KalshiResult{}, true, s.resultErr[ticker]
}

func TestKalshiClaimsCycleForecastsOnceAndRecordsResults(t *testing.T) {
	now := time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC)
	outage := errors.New("Kalshi is slow")
	source := &claimsSource{
		markets: []kalshi.ClaimsCandidate{
			{Ticker: "KXJOBLESSCLAIMS-26DEC17-200000"},
			{Ticker: "KXJOBLESSCLAIMS-26DEC17-205000"},
			{Ticker: "KXJOBLESSCLAIMS-26DEC17-210000"},
			{Ticker: "KXJOBLESSCLAIMS-26DEC24-200000"},
			{Ticker: "KXJOBLESSCLAIMS-26DEC17-B1", Skip: "unsupported jobless-claims market or rules"},
		},
		predictErr: map[string]error{"KXJOBLESSCLAIMS-26DEC17-210000": outage, "KXJOBLESSCLAIMS-26DEC24-200000": kalshi.ErrNoPriorAdvance},
		resultErr:  map[string]error{"KXJOBLESSCLAIMS-26DEC10-205000": kalshi.ErrNoResult},
	}
	store := &claimsWorkerStore{Memory: storage.NewMemory(), lastDOL: now.Add(-25 * time.Hour), forecast: []string{"KXJOBLESSCLAIMS-26DEC17-205000"}, unresulted: []string{"KXJOBLESSCLAIMS-26DEC10-200000", "KXJOBLESSCLAIMS-26DEC10-205000"}}
	w, err := NewKalshiClaimsWorker(source)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.Cycle(context.Background(), store, now)
	if !errors.Is(err, outage) {
		t.Fatal("a failed forecast was not reported", err)
	}
	// A market waiting for its prior advance figure is not a failure.
	if got.Advance != 1 || !got.Read || got.History != 300 || got.Forecast != 1 || got.Already != 1 || got.Waiting != 1 || got.Failed != 1 || got.Results != 1 || got.Pending != 1 || got.Skipped["unsupported jobless-claims market or rules"] != 1 {
		t.Fatalf("%+v", got)
	}
	if !slices.Equal(source.predicted, []string{"KXJOBLESSCLAIMS-26DEC17-200000", "KXJOBLESSCLAIMS-26DEC17-210000", "KXJOBLESSCLAIMS-26DEC24-200000"}) {
		t.Fatal(source.predicted)
	}
	if from, to := store.asked[0][0], store.asked[0][1]; !to.Equal(now) || !from.Equal(now.AddDate(0, 0, -30)) {
		t.Fatal("result window", from, to)
	}
	// DOL is read again only once its last read is a day old.
	store.lastDOL = now.Add(-time.Hour)
	delete(source.predictErr, "KXJOBLESSCLAIMS-26DEC17-210000")
	got, err = w.Cycle(context.Background(), store, now)
	if err != nil || got.Read || source.histories != 1 {
		t.Fatal(got, err, source.histories)
	}
	// One failed source does not stop the others.
	source.advanceErr = errors.New("Kalshi is down")
	if got, err := w.Cycle(context.Background(), store, now); err == nil || got.Results != 1 {
		t.Fatal("an advance outage stopped results", got, err)
	}
	store.err = errors.New("database is down")
	if _, err := w.Cycle(context.Background(), store, now); !errors.Is(err, store.err) {
		t.Fatal(err)
	}
}

func TestKalshiClaimsRunRetriesAndReportsReadiness(t *testing.T) {
	if (*KalshiClaimsWorker)(nil).Readiness(time.Now()).Status != "not_configured" {
		t.Fatal("nil worker")
	}
	if _, err := NewKalshiClaimsWorker(nil); err == nil {
		t.Fatal("worker without a source")
	}
	source := &claimsSource{markets: []kalshi.ClaimsCandidate{{Ticker: "KXJOBLESSCLAIMS-26DEC17-200000"}}, historyErr: errors.New("DOL is down")}
	store := &claimsWorkerStore{Memory: storage.NewMemory()}
	w, err := NewKalshiClaimsWorker(source)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC)
	if got := w.Readiness(start); got.Ready || got.Code != "kalshi_claims_not_started" {
		t.Fatalf("%+v", got)
	}
	clock := &weatherClock{at: start, stop: 4}
	w.Run(context.Background(), store, clock)
	if !slices.Equal(clock.waits, []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, time.Hour}) {
		t.Fatal("retry waits", clock.waits)
	}
	if got := w.Readiness(clock.at); got.Ready || got.Code != "kalshi_claims_failing" {
		t.Fatalf("%+v", got)
	}
	source.historyErr = nil
	clock = &weatherClock{at: start, stop: 1}
	w.Run(context.Background(), store, clock)
	got := w.Readiness(clock.at)
	if !got.Ready || got.Code != "kalshi_claims_running" || !slices.Equal(got.EvidenceRefs, []string{"kalshi_market:KXJOBLESSCLAIMS-26DEC17-200000"}) {
		t.Fatalf("%+v", got)
	}
	if got := w.Readiness(clock.at.Add(4 * time.Hour)); got.Ready || got.Code != "kalshi_claims_stalled" {
		t.Fatalf("%+v", got)
	}
}

func TestKalshiClaimsRoutes(t *testing.T) {
	store := &claimsWorkerStore{Memory: storage.NewMemory()}
	clock := &weatherClock{at: time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC), stop: 1}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	off := handlerWithOptions(store, "token", clock, ServiceOptions{})
	var report domain.ReadinessReport
	if err := json.Unmarshal(get(off, "/v1/readiness/kalshi_claims").Body.Bytes(), &report); err != nil || report.Capabilities[KalshiClaimsCapability].Status != "not_configured" {
		t.Fatalf("%+v %v", report, err)
	}
	var calibration kalshi.ClaimsCalibration
	if w := get(off, "/v1/kalshi/claims/calibration"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &calibration) != nil || calibration.ModelVersion != kalshi.ClaimsModelVersion || calibration.Rule != kalshi.ClaimsRule || !calibration.SourceHistory.Revised || len(calibration.Forecasts.Buckets) != 10 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get(off, "/v1/kalshi/claims/calibration?x=1"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	worker, err := NewKalshiClaimsWorker(&claimsSource{})
	if err != nil {
		t.Fatal(err)
	}
	worker.Run(context.Background(), store, clock)
	on := handlerWithOptions(store, "token", clock, ServiceOptions{KalshiClaims: worker})
	report = domain.ReadinessReport{}
	if err := json.Unmarshal(get(on, "/v1/readiness/kalshi_claims").Body.Bytes(), &report); err != nil || !report.Capabilities[KalshiClaimsCapability].Ready {
		t.Fatalf("%+v %v", report, err)
	}
	if w := get(handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{}), "/v1/kalshi/claims/calibration"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
