package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// fakeHost is a machine with one supervisor that is down, and no files.
type fakeHost struct{}

func (fakeHost) Units(context.Context) ([]hostinfo.Unit, error) {
	return []hostinfo.Unit{{Unit: hostinfo.SupervisorUnit, Active: "failed", Sub: "failed"}}, nil
}
func (fakeHost) Log(context.Context, hostinfo.Unit) ([]string, error) { return nil, nil }
func (fakeHost) Safety(context.Context, hostinfo.Unit) overview.Safety {
	return overview.Safety{Text: "the supervisor is not running"}
}
func (fakeHost) Investigations() ([]hostinfo.Investigation, error) { return nil, nil }
func (fakeHost) Watchlist() ([]string, error)                      { return []string{"TEST"}, nil }
func (fakeHost) Cycles() ([]service.QualCycleRecord, error)        { return nil, nil }
func (fakeHost) Disk() (hostinfo.Disk, bool)                       { return hostinfo.Disk{}, false }

// homeService answers the reads Home makes, only to the service token.
type homeService struct {
	*httptest.Server
	mu    sync.Mutex
	paths []string
}

func (s *homeService) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func newHomeServer(t *testing.T, answers map[string]any) *homeService {
	t.Helper()
	s := &homeService{}
	s.Server = httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken || r.Header.Get("Cookie") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"authentication required"}`)
			return
		}
		switch v, ok := answers[r.URL.Path]; {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{}`)
		case v == nil:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"the test refuses"}`)
		default:
			_ = json.NewEncoder(w).Encode(v)
		}
	})))
	t.Cleanup(s.Close)
	return s
}

// newHomeHarness is a web server whose service answers the reads Home makes.
func newHomeHarness(t *testing.T, answers map[string]any) (*harness, *homeService) {
	t.Helper()
	h := newHarness(t)
	svc := newHomeServer(t, answers)
	u, _ := url.Parse(svc.URL)
	var err error
	h.server, err = New(Config{Service: u, Token: testToken, Secret: h.secret, Host: fakeHost{}, App: fstest.MapFS{}, Log: slog.New(slog.NewTextHandler(&h.log, nil)), Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	return h, svc
}

func homeAnswers() map[string]any {
	return map[string]any{
		"/v1/broker-account":                 alpaca.PaperAccountStatus{Status: "ACTIVE", Equity: "1010", LastEquity: "1000", MarketOpen: true},
		"/v1/trading-records":                storage.TradingRecords{Books: []account.CappedConfig{{ID: "book-1"}}},
		"/v1/capped-books/book-1/owner-view": account.OwnerBookView{Config: account.CappedConfig{ID: "book-1"}, Equity: "2000"},
		"/v1/operations":                     map[string]any{},
		"/v1/social-history":                 map[string]any{"watches": []any{}, "history": []any{}},
		"/v1/social-research-dispatches":     map[string]any{"records": []any{}},
		"/v1/sec-market-research":            map[string]any{"capacity": 0, "records": []any{}},
		"/v1/market/daily-universe":          service.DailyUniverse{},
		"/v1/market/quotes":                  service.MarketQuotes{Quotes: []alpaca.StockQuote{{Symbol: "SPY", Price: 101, PreviousClose: 100}}},
	}
}

func TestWebHomeNeedsASession(t *testing.T) {
	h, svc := newHomeHarness(t, homeAnswers())
	for _, accept := range []string{"application/json", "text/html,application/xhtml+xml"} {
		for _, method := range []string{"GET", "HEAD", "POST"} {
			w := h.do(method, "/api/home", nil, map[string]string{"Accept": accept, "Sec-Fetch-Site": "same-origin"})
			var body map[string]string
			if method != "HEAD" && (w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "sign_in_required") || w.Code != http.StatusUnauthorized {
				t.Fatalf("%s with accept %q: %d %s", method, accept, w.Code, w.Body)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Errorf("%s with accept %q answered %q, not JSON", method, accept, w.Header().Get("Content-Type"))
			}
		}
	}
	if n := len(svc.seen()); n != 0 {
		t.Fatalf("the service saw %d reads from signed-out browsers", n)
	}
}

func TestWebHomeServesTheOverview(t *testing.T) {
	h, svc := newHomeHarness(t, homeAnswers())
	cookie := h.session()
	w := h.do("GET", "/api/home", nil, map[string]string{"Cookie": cookie, "Authorization": "Bearer browser-supplied"})
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	var got overview.Overview
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err, w.Body)
	}
	if !got.At.Equal(h.now) {
		t.Errorf("at %v, not the server's clock %v", got.At, h.now)
	}
	if got.Account.Status.Equity != "1010" || got.BookID != "book-1" || got.Book == nil || got.Book.State != "ready" || len(got.Markets.Quotes) != 1 || got.Markets.Quotes[0].Symbol != "SPY" {
		t.Errorf("the service's data is missing: %s", w.Body)
	}
	// The host's own readers: the supervisor is down, so Home says so.
	if len(got.Services) != 1 || got.Safety.Text == "" {
		t.Errorf("the host's data is missing: %s", w.Body)
	}
	for _, want := range []string{"The background service mantik-supervisor.service is failed.", "The supervisor's safety check does not pass"} {
		if !strings.Contains(w.Body.String(), want) && !strings.Contains(w.Body.String(), strings.ReplaceAll(want, "'", `'`)) {
			t.Errorf("no alert %q in %s", want, w.Body)
		}
	}
	// The service answers only reads that carry its token and no cookie, so
	// getting data at all shows the server added the token and sent nothing of
	// the browser's.
	if len(svc.seen()) < 5 {
		t.Errorf("the service saw %v", svc.seen())
	}
	if head := h.do("HEAD", "/api/home", nil, map[string]string{"Cookie": cookie}); head.Code != http.StatusOK {
		t.Errorf("HEAD: %d", head.Code)
	}
}

// Home shows the paper book the browser names, as the terminal app shows the
// book it was given, and the first one without a name.
func TestWebHomeShowsTheNamedBook(t *testing.T) {
	answers := homeAnswers()
	answers["/v1/trading-records"] = storage.TradingRecords{Books: []account.CappedConfig{{ID: "book-1"}, {ID: "book-2"}}}
	answers["/v1/capped-books/book-2/owner-view"] = account.OwnerBookView{Config: account.CappedConfig{ID: "book-2"}, Equity: "3000"}
	h, svc := newHomeHarness(t, answers)
	cookie := h.session()
	for query, want := range map[string]string{"": "book-1", "?book=": "book-1", "?book=book-2": "book-2"} {
		w := h.do("GET", "/api/home"+query, nil, map[string]string{"Cookie": cookie})
		var got overview.Overview
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%q: %d %s", query, w.Code, w.Body)
		}
		if got.BookID != want || got.Book == nil || got.Book.View.Config.ID != want || len(got.Books) != 2 {
			t.Errorf("%q showed %q, not %q: %s", query, got.BookID, want, w.Body)
		}
	}
	// A book the service does not have is named as a part that failed.
	w := h.do("GET", "/api/home?book=gone", nil, map[string]string{"Cookie": cookie})
	var got overview.Overview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.BookID != "gone" || got.Book != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "the paper book gone") {
		t.Errorf("the missing book is not named: %s", w.Body)
	}
	// A name that is not a book's is refused before the service is asked.
	before := len(svc.seen())
	for _, bad := range []string{"..%2Fbroker-account", "a%2Fb", "-x", "a%20b", strings.Repeat("x", 65)} {
		w := h.do("GET", "/api/home?book="+bad, nil, map[string]string{"Cookie": cookie})
		var body map[string]string
		if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "bad_book" {
			t.Errorf("%q: %d %s", bad, w.Code, w.Body)
		}
	}
	if n := len(svc.seen()); n != before {
		t.Errorf("the service saw %d reads for refused names", n-before)
	}
}

func TestWebHomeReadsOnly(t *testing.T) {
	h, svc := newHomeHarness(t, homeAnswers())
	cookie := h.session()
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		w := h.do(method, "/api/home", strings.NewReader("{}"), map[string]string{"Cookie": cookie, "Sec-Fetch-Site": "same-origin"})
		var body map[string]string
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "method_not_allowed" {
			t.Errorf("%s: %d %v %s", method, w.Code, w.Header(), w.Body)
		}
	}
	if n := len(svc.seen()); n != 0 {
		t.Fatalf("the service saw %d reads for refused requests", n)
	}
}

// A part the service cannot answer is named in the overview, and the answer is
// still the overview. The service's address and token stay out of the words.
func TestWebHomeReportsFailedReads(t *testing.T) {
	answers := homeAnswers()
	answers["/v1/operations"] = nil // the service answers 500: "the test refuses"
	delete(answers, "/v1/trading-records")
	h, _ := newHomeHarness(t, answers)
	w := h.do("GET", "/api/home", nil, map[string]string{"Cookie": h.session()})
	var got overview.Overview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	reasons := map[string][]string{}
	for _, f := range got.Failed {
		reasons[f.Reason] = f.Parts
	}
	if p := reasons["The Mantik service said: the test refuses"]; len(p) != 1 || p[0] != "Mantik's own checks" {
		t.Errorf("failed %+v", got.Failed)
	}
	if p := reasons["The running Mantik service does not offer this. It may be an older version."]; len(p) != 1 || p[0] != "the paper books and trading windows" {
		t.Errorf("failed %+v", got.Failed)
	}
	if got.Account.Status.Equity != "1010" {
		t.Errorf("the account did not load: %+v", got.Account)
	}
	if strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Errorf("the service's address is in the answer: %s", w.Body)
	}
}

func TestWebHomeServiceRefusesTheToken(t *testing.T) {
	h := newHarness(t)
	svc := newHomeServer(t, homeAnswers())
	su, _ := url.Parse(svc.URL)
	var err error
	h.server, err = New(Config{Service: su, Token: "wrong", Secret: h.secret, Host: fakeHost{}, App: fstest.MapFS{}, Log: slog.New(slog.NewTextHandler(&h.log, nil)), Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	w := h.do("GET", "/api/home", nil, map[string]string{"Cookie": h.session()})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "The Mantik service refused the web app.") || strings.Contains(w.Body.String(), "wrong") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestWebAPIUnknownRoutesAreJSON(t *testing.T) {
	h := newHarness(t)
	w := h.do("GET", "/api/nothing", nil, map[string]string{"Accept": "text/html"})
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Errorf("signed out: %d %v", w.Code, w.Header())
	}
	w = h.do("GET", "/api/nothing", nil, map[string]string{"Cookie": h.session()})
	var body map[string]string
	if w.Code != http.StatusNotFound || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "not_found" {
		t.Errorf("signed in: %d %s", w.Code, w.Body)
	}
}

func TestWebNeedsAHostReader(t *testing.T) {
	h := newHarness(t)
	u, _ := url.Parse(h.service.URL)
	if _, err := New(Config{Service: u, Secret: h.secret}); err == nil {
		t.Error("a server without a host reader was built")
	}
}
