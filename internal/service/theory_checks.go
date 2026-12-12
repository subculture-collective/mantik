package service

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// TheoryCheckListing is how many checks GET /v1/theory-checks returns, the
// latest first.
const TheoryCheckListing = 100

// theoryCheckRoutes reads recorded history checks (research loop step 3).
// They stay readable when the worker is off.
func theoryCheckRoutes(mux *http.ServeMux, store storage.Store) {
	s, ok := store.(storage.TheoryCheckStore)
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
		case errors.Is(err, storage.ErrTheoryCheckNotFound):
			write(w, 404, map[string]string{"code": "theory_check_not_found", "error": err.Error()})
		case errors.Is(err, theory.ErrInvalid):
			write(w, 400, map[string]string{"error": err.Error()})
		case err != nil:
			failed(w, err)
		default:
			write(w, 200, value)
		}
	}
	mux.HandleFunc("GET /v1/theory-checks", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, func(ctx context.Context) (any, error) {
			checks, err := s.TheoryChecks(ctx, TheoryCheckListing)
			return map[string]any{"checks": checks}, err
		})
	})
	mux.HandleFunc("GET /v1/theory-checks/{set}/{number}", func(w http.ResponseWriter, r *http.Request) {
		read(w, r, func(ctx context.Context) (any, error) {
			number, err := strconv.Atoi(r.PathValue("number"))
			if err != nil || strconv.Itoa(number) != r.PathValue("number") {
				return nil, errors.Join(theory.ErrInvalid, errors.New("a theory number is 1–6"))
			}
			return s.TheoryCheck(ctx, r.PathValue("set"), number)
		})
	})
}
