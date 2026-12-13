package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type kalshiViewStore struct {
	*storage.Memory
	predictions []storage.KalshiWeatherPrediction
	settlements []storage.KalshiWeatherSettlement
}

func (s *kalshiViewStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return s.predictions, nil
}
func (s *kalshiViewStore) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return s.settlements, nil
}

func kalshiViewGet(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestKalshiMarketsAndForecastsRoutes(t *testing.T) {
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	store := &kalshiViewStore{Memory: storage.NewMemory()}
	for i, ticker := range []string{"KXHIGH-A", "KXHIGH-B"} {
		raw := `{"x":` + string(rune('1'+i)) + `}`
		sum, series := sha256.Sum256([]byte(raw)), sha256.Sum256([]byte(`{"s":1}`))
		m := storage.KalshiMarket{Ticker: ticker, SeriesTicker: "KXHIGH", SeriesOriginal: `{"s":1}`, SeriesSHA256: hex.EncodeToString(series[:]), EventTicker: "KXHIGH-E", ResolutionSource: "Weather", ResolutionURL: "https://weather.test",
			Title: "High " + ticker, Status: "open", CloseTime: "2026-12-14T05:00:00Z", ExpirationTime: "2026-12-14T06:00:00Z", Original: raw, SHA256: hex.EncodeToString(sum[:]), ObservedAt: at.Add(-time.Duration(i) * time.Minute)}
		if _, err := store.RecordKalshiData(context.Background(), []storage.KalshiMarket{m}, nil); err != nil {
			t.Fatal(err)
		}
	}
	store.predictions = []storage.KalshiWeatherPrediction{
		{ID: "p1", MarketTicker: "KXHIGH-A", ModelVersion: kalshi.WeatherModelVersion, AsOf: at.Add(-time.Hour), CloseTime: at.Add(time.Hour), RecordedAt: at.Add(-time.Hour), Probability: 0.8},
		{ID: "p2", MarketTicker: "KXHIGH-B", ModelVersion: kalshi.WeatherModelVersion, AsOf: at.Add(-time.Minute), CloseTime: at.Add(time.Hour), RecordedAt: at.Add(-time.Minute), Probability: 0.3},
	}
	store.settlements = []storage.KalshiWeatherSettlement{{MarketTicker: "KXHIGH-A", Yes: true, SettledAt: at}}
	h := handlerWithOptions(store, "token", &weatherClock{at: at}, ServiceOptions{})

	var markets KalshiMarkets
	w := kalshiViewGet(t, h, "GET", "/v1/kalshi/markets?limit=1")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &markets) != nil || markets.Total != 2 || len(markets.Markets) != 1 || markets.Markets[0].Ticker != "KXHIGH-A" || strings.Contains(w.Body.String(), `"x"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var forecasts KalshiForecasts
	w = kalshiViewGet(t, h, "GET", "/v1/kalshi/forecasts")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &forecasts) != nil || len(forecasts.Forecasts) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	b, a := forecasts.Forecasts[0], forecasts.Forecasts[1] // newest first
	if b.ID != "p2" || b.Settled || b.Brier != nil || a.ID != "p1" || !a.Settled || a.Yes == nil || !*a.Yes || a.Brier == nil || *a.Brier < 0.039 || *a.Brier > 0.041 {
		t.Fatalf("%+v %+v", b, a)
	}
	for _, p := range []string{"/v1/kalshi/markets?limit=0", "/v1/kalshi/forecasts?limit=5001", "/v1/kalshi/forecasts?x=1"} {
		if w := kalshiViewGet(t, h, "GET", p); w.Code != 400 {
			t.Fatal(p, w.Code)
		}
	}
	if w := httptest.NewRecorder(); true {
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/kalshi/markets", nil))
		if w.Code != 401 {
			t.Fatal("unauthenticated read", w.Code)
		}
	}
}

func TestKalshiBookRoutePausesAndResumes(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	store := storage.NewMemory()
	if _, err := store.CreateKalshiBook(ctx, storage.KalshiBook{ID: "weather", InitialMicros: 1000000000}); err != nil {
		t.Fatal(err)
	}
	book, err := kalshi.OpenPaperBook(ctx, store, "weather")
	if err != nil {
		t.Fatal(err)
	}
	if err := book.OpenSleeve("rehearsal-1", storage.KalshiSleeveRehearsal, 100000000, at); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	h := handlerWithOptions(store, "token", &weatherClock{at: at}, ServiceOptions{})
	read := func(method, path string, code int) KalshiBookView {
		t.Helper()
		w := kalshiViewGet(t, h, method, path)
		var v KalshiBookView
		if w.Code != code || (code == 200 && json.Unmarshal(w.Body.Bytes(), &v) != nil) {
			t.Fatal(method, path, w.Code, w.Body.String())
		}
		return v
	}
	if w := kalshiViewGet(t, h, "GET", "/v1/kalshi/book"); w.Code != 404 || !strings.Contains(w.Body.String(), "?book=") {
		t.Fatal("no cycle book configured", w.Code, w.Body.String())
	}
	v := read("GET", "/v1/kalshi/book?book=weather", 200)
	if v.BookID != "weather" || v.Paused || v.IncludedInSPY || len(v.Sleeves) != 1 || v.Sleeves[0].EarnsCredit || !strings.Contains(v.Sleeves[0].Credit, "no credit") || v.UnallocatedMicros != 900000000 {
		t.Fatalf("%+v", v)
	}
	if v := read("POST", "/v1/kalshi/book/pause?book=weather", 200); !v.Paused {
		t.Fatal("not paused")
	}
	read("POST", "/v1/kalshi/book/pause?book=weather", 409)
	if v := read("POST", "/v1/kalshi/book/resume?book=weather", 200); v.Paused {
		t.Fatal("still paused")
	}
	read("GET", "/v1/kalshi/book?book=missing", 404)
	read("GET", "/v1/kalshi/book?book=weather&x=1", 400)

	// The cycle's book is the default.
	worker, err := NewKalshiCycleWorker("weather", time.Minute, mustRecipes(t))
	if err != nil {
		t.Fatal(err)
	}
	h = handlerWithOptions(store, "token", &weatherClock{at: at}, ServiceOptions{KalshiCycle: worker})
	read("GET", "/v1/kalshi/book", 200)
}

func mustRecipes(t *testing.T) *kalshi.RecipeRegistry {
	t.Helper()
	r, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return r
}
