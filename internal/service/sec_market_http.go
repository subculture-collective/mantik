package service

import (
	"context"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// secMarketRoutes shows what the market-wide SEC intake read and the
// research cases it opened. Both are read-only.
func secMarketRoutes(mux *http.ServeMux, store storage.Store, worker *SecMarketWorker) {
	mux.HandleFunc("GET /v1/sec-market-filings", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "sec market filings do not accept query parameters"})
			return
		}
		write(w, 200, worker.Filings())
	})
	cases, ok := store.(storage.SECMarketResearchStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/sec-market-research", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "sec market research does not accept query parameters"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v, err := cases.SECMarketResearch(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, v)
	})
}
