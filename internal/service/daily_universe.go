package service

import (
	"net/http"
	"slices"
)

// DailyUniverse is the reviewed stock universe the daily collector keeps
// current. Configured is false when the service collects no daily prices.
// The market scan and the history check store bars for other stocks too, so
// the stored bars are not this list.
type DailyUniverse struct {
	Configured bool     `json:"configured"`
	Symbols    []string `json:"symbols"`
}

// Symbols lists the worker's reviewed universe in symbol order.
func (w *DailyBarWorker) Symbols() []string {
	out := []string{}
	if w == nil {
		return out
	}
	for _, a := range w.assets {
		out = append(out, a.Symbol)
	}
	slices.Sort(out)
	return out
}

func dailyUniverseRoutes(mux *http.ServeMux, bars *DailyBarWorker) {
	mux.HandleFunc("GET /v1/market/daily-universe", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		write(w, 200, DailyUniverse{Configured: bars != nil, Symbols: bars.Symbols()})
	})
}
