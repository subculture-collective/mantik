package service

import (
	"context"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
)

func pairedScoreHandler(history kalshi.PairedHistory, clock Clock) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
		defer cancel()
		report, err := kalshi.CompareForecasts(ctx, history, clock.Now())
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, report)
	}
}
