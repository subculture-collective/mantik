package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

// kalshiService answers the Kalshi book's pause and resume as the service
// does: 200 with the view, or 409 when the book is already in that state.
func newKalshiService(t *testing.T, paused bool) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	svc := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		want := r.URL.Path == "/v1/kalshi/book/pause"
		if r.Method != http.MethodPost || !want && r.URL.Path != "/v1/kalshi/book/resume" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no such route"}`))
			return
		}
		if paused == want {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"the book is already in that state"}`))
			return
		}
		paused = want
		_, _ = w.Write([]byte(`{"kind":"kalshi_paper_book","book_id":"kalshi-1","paused":` + map[bool]string{true: "true", false: "false"}[paused] + `}`))
	})))
	t.Cleanup(svc.Close)
	return svc, &calls
}

func TestWebKalshiBookPauseAndResume(t *testing.T) {
	h := newJobsHarness(t)
	svc, calls := newKalshiService(t, false)
	cfg := h.server.cfg
	cfg.Service, _ = url.Parse(svc.URL)
	var err error
	if h.server, err = New(cfg); err != nil {
		t.Fatal(err)
	}

	// Without the owner's yes nothing reaches the service.
	code, out := h.call("POST", "/api/kalshi-book/pause", `{}`)
	if code != http.StatusConflict || out["code"] != "confirm_required" || out["title"] != "Pause the Kalshi book?" || !strings.Contains(out["warning"].(string), "Cancels, expiry and settlement still apply") {
		t.Fatalf("%d %v", code, out)
	}
	if len(*calls) != 0 {
		t.Fatalf("the service was called before a yes: %v", *calls)
	}

	code, out = h.call("POST", "/api/kalshi-book/pause", `{"confirmed":true}`)
	if code != http.StatusOK || out["paused"] != true {
		t.Fatalf("%d %v", code, out)
	}
	// A second pause is the service's 409, in the reader's words.
	code, out = h.call("POST", "/api/kalshi-book/pause", `{"confirmed":true}`)
	if code != http.StatusConflict || out["code"] != "conflict" || !strings.Contains(out["error"].(string), "already in that state") {
		t.Fatalf("%d %v", code, out)
	}
	code, out = h.call("POST", "/api/kalshi-book/resume", `{"confirmed":true}`)
	if code != http.StatusOK || out["paused"] != false {
		t.Fatalf("%d %v", code, out)
	}
	if want := []string{"POST /v1/kalshi/book/pause", "POST /v1/kalshi/book/pause", "POST /v1/kalshi/book/resume"}; strings.Join(*calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls %v", *calls)
	}
}

func TestWebKalshiBookRefusals(t *testing.T) {
	h := newJobsHarness(t)
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/kalshi-book/retire", `{"confirmed":true}`, http.StatusNotFound},
		{"GET", "/api/kalshi-book/pause", "", http.StatusMethodNotAllowed},
		{"POST", "/api/kalshi-book/pause", `{"confirmed":true,"book":"x"}`, http.StatusBadRequest},
	} {
		if code, out := h.call(c.method, c.path, c.body); code != c.status {
			t.Errorf("%s %s: %d %v", c.method, c.path, code, out)
		}
	}
	// Signed out, the route answers 401.
	w := h.do("POST", "/api/kalshi-book/pause", strings.NewReader(`{"confirmed":true}`), map[string]string{"Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"})
	if w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", w.Code)
	}
}
