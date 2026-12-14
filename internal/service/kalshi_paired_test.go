package service

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type pairedStore struct {
	*claimsWorkerStore
	weatherHistory
}

func TestPairedScoreRoute(t *testing.T) {
	store := &pairedStore{claimsWorkerStore: &claimsWorkerStore{Memory: storage.NewMemory()}}
	clock := &weatherClock{at: time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC), stop: 1}
	h := handlerWithOptions(store, "token", clock, ServiceOptions{})
	for suffix, want := range map[string]int{"": 200, "?x=1": 400} {
		r := httptest.NewRequest("GET", "/v1/kalshi/paired-scores"+suffix, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		if want == 200 {
			var reports []kalshi.PairedScores
			if err := json.Unmarshal(w.Body.Bytes(), &reports); err != nil || len(reports) != 3 || reports[2].Difference != nil {
				t.Fatal(err, reports)
			}
		}
	}
}
