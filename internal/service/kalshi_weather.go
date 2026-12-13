package service

import (
	"context"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// kalshiWeatherRoutes reports the weather model's calibration from stored
// forecasts and results. It reads no provider and stays readable when the
// worker is off.
func kalshiWeatherRoutes(mux *http.ServeMux, store storage.Store, clock Clock) {
	history, ok := store.(kalshi.WeatherHistory)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/kalshi/calibration", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
		defer cancel()
		report, err := kalshi.CalibrateWeather(ctx, history, kalshi.WeatherModelVersion, clock.Now())
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, report)
	})
}
