package web

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

const testIndex = `<!doctype html><html><head><script type="module" src="/assets/index-abc123.js"></script></head><body><div id="root"></div></body></html>`

func builtAppFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte(testIndex)},
		"favicon.svg":             {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"assets/index-abc123.js":  {Data: []byte(`console.log("app")`)},
		"assets/index-def456.css": {Data: []byte(`body{margin:0}`)},
		"assets/font-123.woff2":   {Data: []byte("wOF2")},
		".gitkeep":                {Data: nil},
	}
}

func (h *harness) get(target string) *httpResult {
	h.t.Helper()
	w := h.do("GET", target, nil, map[string]string{"Cookie": h.cookie, "Accept": "text/html"})
	return &httpResult{w.Code, w.Header(), w.Body.String()}
}

type httpResult struct {
	Code   int
	Header http.Header
	Body   string
}

func newAppHarness(t *testing.T, app fstest.MapFS) *harness {
	h := newHarnessWithApp(t, app)
	h.cookie = h.session()
	return h
}

func TestWebServesBuiltFilesWithTheirContentTypes(t *testing.T) {
	h := newAppHarness(t, builtAppFS())
	for target, want := range map[string]string{
		"/":                        "text/html; charset=utf-8",
		"/index.html":              "text/html; charset=utf-8",
		"/assets/index-abc123.js":  "text/javascript; charset=utf-8",
		"/assets/index-def456.css": "text/css; charset=utf-8",
		"/assets/font-123.woff2":   "font/woff2",
		"/favicon.svg":             "image/svg+xml",
	} {
		w := h.get(target)
		if w.Code != http.StatusOK || w.Header.Get("Content-Type") != want {
			t.Errorf("%s: %d %q, want 200 %q", target, w.Code, w.Header.Get("Content-Type"), want)
		}
	}
	if w := h.get("/assets/index-abc123.js"); w.Body != `console.log("app")` {
		t.Errorf("script body %q", w.Body)
	}
}

func TestWebCachesHashedAssetsAndNotTheIndex(t *testing.T) {
	h := newAppHarness(t, builtAppFS())
	for _, target := range []string{"/assets/index-abc123.js", "/assets/index-def456.css", "/assets/font-123.woff2"} {
		if got := h.get(target).Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("%s: Cache-Control %q", target, got)
		}
	}
	for _, target := range []string{"/", "/index.html", "/stocks/ACHR", "/favicon.svg"} {
		if got := h.get(target).Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control %q, want no-cache", target, got)
		}
	}
}

func TestWebRoutesWithoutAFileGetIndex(t *testing.T) {
	h := newAppHarness(t, builtAppFS())
	for _, target := range []string{"/stocks", "/stocks/ACHR", "/research/theories/", "/v10", "/v1x"} {
		w := h.get(target)
		if w.Code != http.StatusOK || w.Body != testIndex || w.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("%s: %d %q", target, w.Code, w.Body)
		}
	}
	if w := h.do("HEAD", "/stocks", nil, map[string]string{"Cookie": h.cookie}); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Errorf("HEAD /stocks: %d with %d body bytes", w.Code, w.Body.Len())
	}
	if n := h.service.calls.Load(); n != 0 {
		t.Errorf("the service saw %d requests for app routes", n)
	}
}

func TestWebDoesNotAnswerMissingFilesOrServiceRoutesWithIndex(t *testing.T) {
	h := newAppHarness(t, builtAppFS())
	for _, target := range []string{"/assets/index-old999.js", "/missing.css", "/.gitkeep", "/assets/.hidden"} {
		if w := h.get(target); w.Code != http.StatusNotFound || strings.Contains(w.Body, "root") {
			t.Errorf("%s: %d %q", target, w.Code, w.Body)
		}
	}
	// /v1/... still goes to the service, with the token added.
	if w := h.get("/v1/operations"); w.Code != http.StatusOK || !strings.Contains(w.Body, `"path":"/v1/operations"`) {
		t.Errorf("/v1/operations: %d %q", w.Code, w.Body)
	}
	if w := h.do("POST", "/stocks", nil, map[string]string{"Cookie": h.cookie, "Origin": "http://example.com"}); w.Code == http.StatusOK {
		t.Errorf("POST to an app route answered %d", w.Code)
	}
}

func TestWebAppFilesNeedASession(t *testing.T) {
	h := newHarnessWithApp(t, builtAppFS())
	for _, target := range []string{"/", "/assets/index-abc123.js", "/stocks"} {
		w := h.do("GET", target, nil, map[string]string{"Accept": "text/html"})
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "console.log") || strings.Contains(w.Body.String(), `id="root"`) {
			t.Errorf("%s signed out: %d %q", target, w.Code, w.Body)
		}
	}
}

func TestWebKeepsItsSecurityHeadersOnAppFiles(t *testing.T) {
	h := newAppHarness(t, builtAppFS())
	w := h.get("/")
	// The Vite build has no inline script, so the existing policy needs no
	// script exception.
	if csp := w.Header.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "default-src 'self';") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP %q", csp)
	}
	if w.Header.Get("X-Content-Type-Options") != "nosniff" || w.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers %v", w.Header)
	}
}

func TestWebShowsThePlaceholderWithoutABuild(t *testing.T) {
	// A fresh checkout holds only dist/.gitkeep.
	h := newAppHarness(t, fstest.MapFS{".gitkeep": {}})
	w := h.get("/")
	if w.Code != http.StatusOK || !strings.Contains(w.Body, "not built yet") || w.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("placeholder: %d %v %q", w.Code, w.Header, w.Body)
	}
	for _, target := range []string{"/stocks", "/assets/index-abc123.js", "/.gitkeep"} {
		if w := h.get(target); w.Code != http.StatusNotFound {
			t.Errorf("%s without a build: %d", target, w.Code)
		}
	}
}

func TestWebEmbeddedBuildMatchesTheCheckout(t *testing.T) {
	// With no App set the binary's own embed is used. A checkout that never ran
	// the frontend build has no index.html there and shows the placeholder; a
	// built one serves its own index.html. Either way the root answers.
	h := newAppHarness(t, nil)
	if w := h.get("/"); w.Code != http.StatusOK || !strings.Contains(w.Header.Get("Content-Type"), "text/html") {
		t.Errorf("/: %d %q", w.Code, w.Header)
	}
}
