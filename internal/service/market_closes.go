package service

import (
	"context"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// MarketCloses is every stock's latest stored close, as traded. Session is the
// newest stored session.
type MarketCloses struct {
	Session string                `json:"session"`
	Stocks  []storage.LatestClose `json:"stocks"`
}

func marketCloseRoutes(mux *http.ServeMux, store storage.Store, clock Clock) {
	s, ok := store.(storage.LatestCloseStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/market/closes", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*15*time.Second)
		defer cancel()
		stocks, err := s.LatestDailyCloses(ctx, clock.Now())
		if err != nil {
			failed(w, err)
			return
		}
		out := MarketCloses{Stocks: stocks}
		for _, c := range stocks {
			out.Session = max(out.Session, c.Date)
		}
		write(w, 200, out)
	})
}
