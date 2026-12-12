package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// TheoryRecordListing is how many theory sets one theory-record route reads,
// the latest note first.
const TheoryRecordListing = 100

// TheoryRecords is the reply of the theory-record routes: each theory from
// proposal to outcome, the latest note first.
type TheoryRecords struct {
	Records []theoryrecord.Record `json:"records"`
}

// theoryRecordRoutes reads each theory's whole record (research loop step
// 6): the investigation, the history checks, and the forward trial and its
// outcome. They only read.
func theoryRecordRoutes(mux *http.ServeMux, store storage.Store) {
	s, ok := store.(theoryrecord.Store)
	if !ok {
		return
	}
	read := func(w http.ResponseWriter, r *http.Request, q storage.TheoryRecordQuery) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
		defer cancel()
		records, err := theoryrecord.Load(ctx, s, q, TheoryRecordListing)
		if q.StrategyID != "" {
			// A set may hold other theories besides the strategy's.
			records = slices.DeleteFunc(records, func(r theoryrecord.Record) bool { return r.Theory.StrategyID != q.StrategyID })
		}
		switch {
		case errors.Is(err, theory.ErrInvalid):
			write(w, 400, map[string]string{"error": err.Error()})
		case err != nil:
			failed(w, err)
		default:
			write(w, 200, TheoryRecords{Records: records})
		}
	}
	mux.HandleFunc("GET /v1/theory-records", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, storage.TheoryRecordQuery{})
	})
	mux.HandleFunc("GET /v1/theory-records/stocks/{symbol}", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, storage.TheoryRecordQuery{Symbol: r.PathValue("symbol")})
	})
	mux.HandleFunc("GET /v1/theory-records/strategies/{strategy}", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, storage.TheoryRecordQuery{StrategyID: r.PathValue("strategy")})
	})
}
