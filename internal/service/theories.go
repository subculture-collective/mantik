package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// TheoryListing is how many theory sets GET /v1/theories returns, the latest
// note first.
const TheoryListing = 100

// theoryRoutes records the theories investigations propose (research loop
// step 2) and reads them back. The service checks every proposal itself:
// what research sends is the model's word, not a checked theory.
func theoryRoutes(mux *http.ServeMux, store storage.Store, clock Clock) {
	s, ok := store.(storage.TheoryStore)
	if !ok {
		return
	}
	answer := func(w http.ResponseWriter, status int, value any, err error) {
		switch {
		case errors.Is(err, storage.ErrTheorySetNotFound):
			write(w, 404, map[string]string{"code": "theory_set_not_found", "error": err.Error()})
		case errors.Is(err, theory.ErrInvalid):
			write(w, 400, map[string]string{"error": err.Error()})
		case err != nil:
			failed(w, err)
		default:
			write(w, status, value)
		}
	}
	noQuery := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return false
		}
		return true
	}
	mux.HandleFunc("POST /v1/theories", func(w http.ResponseWriter, r *http.Request) {
		if !noQuery(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, theory.MaxBytes)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var sub theory.Submission
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err != nil || decoder.Decode(&sub) != nil || decoder.Decode(new(any)) != io.EOF {
			write(w, 400, map[string]string{"error": "send one theory submission as JSON of at most 384 KiB"})
			return
		}
		set, err := theorycheck.Build(sub, clock.Now())
		if err != nil {
			answer(w, 0, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		// A theory that repeats one already tried is dropped (research
		// loop step 6). A note sent again keeps its stored set.
		if records, ok := store.(theoryrecord.Store); ok {
			if _, err := s.TheorySet(ctx, set.ID); errors.Is(err, storage.ErrTheorySetNotFound) {
				if set, err = theoryrecord.DropRepeats(ctx, records, set); err != nil {
					answer(w, 0, nil, err)
					return
				}
			}
		}
		stored, created, err := s.RecordTheorySet(ctx, set)
		status := 200
		if created {
			status = 201
		}
		answer(w, status, stored, err)
	})
	mux.HandleFunc("GET /v1/theories", func(w http.ResponseWriter, r *http.Request) {
		if !noQuery(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		sets, err := s.TheorySets(ctx, TheoryListing)
		answer(w, 200, map[string]any{"sets": sets}, err)
	})
	mux.HandleFunc("GET /v1/theories/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !noQuery(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		set, err := s.TheorySet(ctx, r.PathValue("id"))
		answer(w, 200, set, err)
	})
}
