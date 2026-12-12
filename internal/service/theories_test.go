package service

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestTheoryRoutes(t *testing.T) {
	clock := &brokerAccountClock{now: time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)}
	h := handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(context.Background())
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	sub := theory.Submission{
		Symbol: "LEE", NoteAt: time.Date(2026, 12, 12, 4, 14, 45, 0, time.UTC),
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("c", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: -3.1%"}},
		Proposals: []theory.Proposal{
			{Spec: json.RawMessage(`{"name":"lee_reversal","score":{"op":"sub","args":[{"op":"const","value":0},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}]},"gross":0.5,"long_only":true,"universe":false}`),
				Symbols: []string{"LEE"}, Reason: "A fall may reverse.", Evidence: []string{"P1"}},
			{Spec: json.RawMessage(`{"name":"lee_magic","score":{"op":"forecast"},"gross":0.5}`), Symbols: []string{"LEE"}, Reason: "Magic.", Evidence: []string{"P1"}},
		},
	}
	raw, _ := json.Marshal(sub)
	w := call("POST", "/v1/theories", string(raw))
	var set theory.Set
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &set) != nil || set.ID != "20261212T041445Z-LEE" || set.Theories[0].Status != theory.Kept || set.Theories[1].Status != theory.Dropped || !set.RecordedAt.Equal(clock.now) {
		t.Fatal(w.Code, w.Body)
	}
	if w := call("POST", "/v1/theories", string(raw)); w.Code != 200 {
		t.Fatal("a repeated note was not answered with the stored set", w.Code, w.Body)
	}
	if w := call("POST", "/v1/theories", strings.Replace(string(raw), `"symbol":"LEE"`, `"symbol":"LEE","size":100`, 1)); w.Code != 400 {
		t.Fatal("an unknown field was accepted", w.Code)
	}
	if w := call("POST", "/v1/theories", strings.Replace(string(raw), `"provider":"claude"`, `"provider":"me"`, 1)); w.Code != 400 {
		t.Fatal("a bad proposer was accepted", w.Code)
	}
	if w := call("GET", "/v1/theories", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"sets":[{"id":"20261212T041445Z-LEE"`) || strings.Contains(w.Body.String(), "Alpaca prices") {
		t.Fatal(w.Code, w.Body)
	}
	if w := call("GET", "/v1/theories/20261212T041445Z-LEE", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Alpaca prices") {
		t.Fatal(w.Code, w.Body)
	}
	if w := call("GET", "/v1/theories/20261212T041446Z-LEE", ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call("GET", "/v1/theories/LEE", ""); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
}
