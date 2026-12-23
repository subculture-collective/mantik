package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type failingForecasts struct{ pairedWeather }

func (failingForecasts) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return nil, errors.New("forecast history unavailable")
}

func TestForecastGateStopsOnlySleevesTheMarketBeats(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	book, err := kalshi.OpenPaperBook(ctx, s, "kalshi")
	if err != nil {
		t.Fatal(err)
	}
	_, maker, ok := w.options.Recipes.LookupLabel("kalshi-weather-maker-v1")
	if !ok {
		t.Fatal("no weather maker")
	}
	for _, id := range []string{"weather", "ended"} {
		if err := book.OpenRecipeSleeve(id, storage.KalshiSleeveTrial, maker, 1000000000, at); err != nil {
			t.Fatal(err)
		}
	}
	gate := func(h kalshi.PairedHistory) (map[string]kalshi.SleeveControl, error) {
		controls := map[string]kalshi.SleeveControl{"ended": {Stop: KalshiStopWindowEnded}}
		err := gateKalshiForecasts(ctx, h, w.options.Recipes, book, controls, at)
		if controls["ended"].Stop != KalshiStopWindowEnded || controls["rehearsal"].Stop != "" {
			t.Fatal("changed a sleeve it should leave", controls)
		}
		return controls, err
	}
	if c, err := gate(pairedWeather{settledWeather(40, .55).priced(false)}); err != nil || c["weather"].Stop != KalshiStopForecast {
		t.Fatal(c, err)
	}
	if c, err := gate(calibratedWeather(t)); err != nil || c["weather"].Stop != "" {
		t.Fatal(c, err)
	}
	// An unreadable comparison stops the sleeve and is reported.
	if c, err := gate(failingForecasts{}); err == nil || c["weather"].Stop != KalshiStopForecast {
		t.Fatal(c, err)
	}

	// The worker applies it: with no forecast record the weather sleeve
	// places nothing and says why, and the longshot sleeve still trades.
	if err := book.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	report, err := w.Cycle(ctx, s, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	stopped := map[string]string{}
	placed := map[string]int{}
	for _, sleeve := range report.Sleeves {
		stopped[sleeve.Sleeve], placed[sleeve.Sleeve] = sleeve.Stopped, len(sleeve.Placed)
	}
	if stopped["weather"] != KalshiStopForecast || placed["weather"] != 0 || stopped["rehearsal"] != "" || placed["rehearsal"] == 0 {
		t.Fatal(stopped, placed)
	}
}
