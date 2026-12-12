package service

import (
	"context"
	"errors"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// MarketScanListing is how many recorded scans GET /v1/market/scans returns,
// the latest first.
const MarketScanListing = 100

// marketScanRoutes reads recorded scans. They stay readable when the worker
// is off.
func marketScanRoutes(mux *http.ServeMux, store storage.Store) {
	s, ok := store.(storage.MarketScanStore)
	if !ok {
		return
	}
	read := func(w http.ResponseWriter, r *http.Request, load func(context.Context) (any, error)) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		value, err := load(ctx)
		switch {
		case errors.Is(err, storage.ErrMarketScanNotFound):
			write(w, 404, map[string]string{"code": "market_scan_not_found", "error": err.Error()})
		case errors.Is(err, marketscan.ErrInvalid):
			write(w, 400, map[string]string{"error": err.Error()})
		case err != nil:
			failed(w, err)
		default:
			write(w, 200, value)
		}
	}
	mux.HandleFunc("GET /v1/market/scan", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, func(ctx context.Context) (any, error) { return s.LatestMarketScan(ctx) })
	})
	mux.HandleFunc("GET /v1/market/scans", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, func(ctx context.Context) (any, error) {
			scans, err := s.MarketScans(ctx, MarketScanListing)
			return map[string]any{"scans": scans}, err
		})
	})
	mux.HandleFunc("GET /v1/market/scans/{date}", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, func(ctx context.Context) (any, error) { return s.MarketScan(ctx, r.PathValue("date")) })
	})
}
