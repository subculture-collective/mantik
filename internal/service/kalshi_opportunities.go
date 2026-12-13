package service

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// KalshiOpportunityReader lists the arbitrage opportunity log.
type KalshiOpportunityReader interface {
	KalshiOpportunities(context.Context, int) ([]storage.KalshiOpportunity, error)
}

// KalshiOpportunities is the reply of GET /v1/kalshi/opportunities.
type KalshiOpportunities struct {
	Opportunities []storage.KalshiOpportunity `json:"opportunities"`
}

// kalshiOpportunityRoutes lists logged arbitrage opportunities, newest first.
// limit is 1 to 1000 and defaults to 100.
func kalshiOpportunityRoutes(mux *http.ServeMux, store storage.Store) {
	reader, ok := store.(KalshiOpportunityReader)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/kalshi/opportunities", func(w http.ResponseWriter, r *http.Request) {
		limit := 100
		for key, values := range r.URL.Query() {
			n, err := strconv.Atoi(values[0])
			if key != "limit" || len(values) != 1 || err != nil || n < 1 || n > storage.MaxKalshiOpportunityPage {
				write(w, 400, map[string]string{"error": "only limit, 1 to 1000, is supported"})
				return
			}
			limit = n
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
		defer cancel()
		rows, err := reader.KalshiOpportunities(ctx, limit)
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, KalshiOpportunities{Opportunities: rows})
	})
}
