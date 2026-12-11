package service

import (
	"context"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// tradingRecordRoutes lists books, gates, windows and collected history, so a
// client can find records without knowing their IDs.
func tradingRecordRoutes(mux *http.ServeMux, store storage.Store) {
	s, ok := store.(storage.TradingRecordStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/trading-records", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		records, err := s.TradingRecords(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, records)
	})
}
