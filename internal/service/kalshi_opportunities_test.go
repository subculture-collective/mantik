package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestKalshiOpportunityRoute(t *testing.T) {
	store := storage.NewMemory()
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	identity := strings.Repeat("c", 64)
	for i, side := range []string{"yes", "no"} {
		asOf := at.Add(time.Duration(i) * time.Minute)
		row := storage.KalshiOpportunity{ID: storage.KalshiOpportunityID(identity, "KXEV-1", side, asOf), RecipeIdentity: identity, RecipeLabel: "kalshi-bucket-arb-v1", EventTicker: "KXEV-1", Side: side, Markets: 2, AsOf: asOf, Sets: 2, CostMicros: 1900000, FeeMicros: 30000, PayoutMicros: 2000000, EdgeMicros: 100000, MarginMicros: 20000, Reason: "below_margin", Legs: `[{"market_ticker":"KXEV-1-A"},{"market_ticker":"KXEV-1-B"}]`}
		if _, err := store.RecordKalshiOpportunities(context.Background(), []storage.KalshiOpportunity{row}); err != nil {
			t.Fatal(err)
		}
	}
	h := handlerWithOptions(store, "token", &weatherClock{at: at}, ServiceOptions{})
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var body struct {
		Opportunities []struct {
			Side string            `json:"side"`
			Legs []json.RawMessage `json:"legs"`
		} `json:"opportunities"`
	}
	w := get("/v1/kalshi/opportunities")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Opportunities) != 2 || body.Opportunities[0].Side != "no" || len(body.Opportunities[0].Legs) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("/v1/kalshi/opportunities?limit=1"); w.Code != 200 || strings.Count(w.Body.String(), `"side"`) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, q := range []string{"limit=0", "limit=1001", "limit=x", "event=KXEV-1"} {
		if w := get("/v1/kalshi/opportunities?" + q); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/kalshi/opportunities", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("unauthenticated read", w.Code)
	}
}
