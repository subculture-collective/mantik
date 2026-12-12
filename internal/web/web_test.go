package web

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

const testToken = "service-token-that-must-stay-on-the-server"

type fakeService struct {
	*httptest.Server
	calls atomic.Int32
	mu    sync.Mutex
	last  *http.Request
}

func newFakeService(t *testing.T) *fakeService {
	t.Helper()
	f := &fakeService{}
	f.Server = httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.mu.Lock()
		f.last = r.Clone(r.Context())
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"authentication required"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "service=1")
		_, _ = io.WriteString(w, `{"path":"`+r.URL.Path+`","query":"`+r.URL.RawQuery+`"}`)
	})))
	t.Cleanup(f.Close)
	return f
}

type harness struct {
	t       *testing.T
	server  *Server
	service *fakeService
	secret  []byte
	now     time.Time
	log     bytes.Buffer
	cookie  string // a signed-in session, set by tests that need one
}

// newHarness serves no built app, so the tests do not depend on whether this
// checkout ran the frontend build.
func newHarness(t *testing.T) *harness { return newHarnessWithApp(t, fstest.MapFS{}) }

// newHarnessWithApp serves app. A nil app is the build embedded in the binary.
func newHarnessWithApp(t *testing.T, app fs.FS) *harness {
	t.Helper()
	h := &harness{t: t, service: newFakeService(t), now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	secret, err := LoadSecret(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.secret = secret
	u, _ := url.Parse(h.service.URL)
	h.server, err = New(Config{Service: u, Token: testToken, Secret: secret, Host: fakeHost{}, Log: slog.New(slog.NewTextHandler(&h.log, nil)), Now: func() time.Time { return h.now }, App: app})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) do(method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("User-Agent", "Go-http-client/1.1")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.server.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), testToken) || strings.Contains(h.log.String(), testToken) {
		h.t.Fatalf("%s %s: the service token reached the browser or the log", method, target)
	}
	for name, values := range w.Header() {
		for _, v := range values {
			if strings.Contains(v, testToken) {
				h.t.Fatalf("%s %s: header %s carries the service token", method, target, name)
			}
		}
	}
	return w
}

func (h *harness) link(life time.Duration) string {
	h.t.Helper()
	link, err := SignInLink(&url.URL{Scheme: "https", Host: "mantik.example.ts.net"}, h.secret, h.now, life)
	if err != nil {
		h.t.Fatal(err)
	}
	return link
}

func (h *harness) signIn(link string, headers map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	if headers == nil {
		headers = map[string]string{}
	}
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	return h.do("POST", "/sign-in", strings.NewReader(url.Values{"code": {link}}.Encode()), headers)
}

func (h *harness) session() string {
	h.t.Helper()
	w := h.signIn(h.link(DefaultLinkLife), nil)
	if w.Code != http.StatusSeeOther {
		h.t.Fatalf("sign-in answered %d: %s", w.Code, w.Body)
	}
	return w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value
}

func TestWebRefusesRequestsWithoutSession(t *testing.T) {
	h := newHarness(t)
	page := h.do("GET", "/", nil, map[string]string{"Accept": "text/html,application/xhtml+xml"})
	if page.Code != http.StatusUnauthorized || !strings.Contains(page.Body.String(), "mantik web link") || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("browser page: %d %s", page.Code, page.Body)
	}
	for _, target := range []string{"/v1/operations", "/anything"} {
		w := h.do("GET", target, nil, map[string]string{"Accept": "application/json"})
		var body map[string]string
		if w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "sign_in_required" {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	// A browser navigating to /v1 still gets JSON, not the sign-in page.
	if w := h.do("GET", "/v1/operations", nil, map[string]string{"Accept": "text/html"}); w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("/v1 with an HTML accept: %d %s", w.Code, w.Header())
	}
	for _, cookie := range []string{CookieName + "=garbage", CookieName + "=1.2.3"} {
		if w := h.do("GET", "/v1/operations", nil, map[string]string{"Cookie": cookie}); w.Code != http.StatusUnauthorized {
			t.Fatalf("cookie %q: %d", cookie, w.Code)
		}
	}
	if n := h.service.calls.Load(); n != 0 {
		t.Fatalf("the service saw %d requests from signed-out browsers", n)
	}
}

func TestWebSignInLinkWorksOnce(t *testing.T) {
	h := newHarness(t)
	link := h.link(DefaultLinkLife)
	u, _ := url.Parse(link)
	if u.Path != "/sign-in" || u.Query().Get("code") == "" {
		t.Fatalf("link %s", link)
	}
	form := h.do("GET", u.RequestURI(), nil, nil)
	if form.Code != http.StatusOK || !strings.Contains(form.Body.String(), `value="`+u.Query().Get("code")+`"`) {
		t.Fatalf("opening the link: %d %s", form.Code, form.Body)
	}
	if h.service.calls.Load() != 0 || h.do("GET", "/v1/operations", nil, nil).Code != http.StatusUnauthorized {
		t.Fatal("opening the link signed in without the confirming POST")
	}
	w := h.signIn(link, nil)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || len(cookies) != 1 {
		t.Fatalf("sign-in: %d %v", w.Code, w.Header())
	}
	c := cookies[0]
	if c.Name != CookieName || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure || c.Path != "/" || c.MaxAge != int(SessionLife/time.Second) {
		t.Fatalf("cookie %+v", c)
	}
	if again := h.signIn(link, nil); again.Code != http.StatusUnauthorized || len(again.Result().Cookies()) != 0 {
		t.Fatalf("the link worked twice: %d", again.Code)
	}
	// The bare code works as well as the whole link.
	if w := h.signIn(h.codeOf(h.link(time.Minute)), nil); w.Code != http.StatusSeeOther {
		t.Fatalf("bare code: %d", w.Code)
	}
	home := h.do("GET", "/", nil, map[string]string{"Cookie": c.Name + "=" + c.Value})
	if home.Code != http.StatusOK || !strings.Contains(home.Body.String(), "signed in") {
		t.Fatalf("home after sign-in: %d", home.Code)
	}
	h.now = h.now.Add(SessionLife)
	if w := h.do("GET", "/", nil, map[string]string{"Cookie": c.Name + "=" + c.Value}); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", w.Code)
	}
}

func (h *harness) codeOf(link string) string {
	u, _ := url.Parse(link)
	return u.Query().Get("code")
}

func TestWebRefusesBadSignInLinks(t *testing.T) {
	h := newHarness(t)
	expired := h.link(time.Minute)
	other, _ := LoadSecret(t.TempDir())
	foreign, _ := SignInLink(&url.URL{Scheme: "http", Host: "localhost"}, other, h.now, time.Minute)
	code := h.codeOf(h.link(time.Minute))
	tampered := "9" + code
	session := h.session()
	h.now = h.now.Add(time.Minute)
	for name, link := range map[string]string{"expired": expired, "other key": foreign, "tampered": tampered, "session as link": strings.TrimPrefix(session, CookieName+"="), "empty": ""} {
		if w := h.signIn(link, nil); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// A link code is not a session cookie.
	if w := h.do("GET", "/", nil, map[string]string{"Cookie": CookieName + "=" + h.codeOf(h.link(time.Minute))}); w.Code != http.StatusUnauthorized {
		t.Fatalf("link code as cookie: %d", w.Code)
	}
	if _, err := SignInLink(&url.URL{Scheme: "https", Host: "x"}, h.secret, h.now, MaxLinkLife+time.Second); err == nil {
		t.Fatal("made a link longer than MaxLinkLife")
	}
}

func TestWebSessionCookieIsSecureOverHTTPS(t *testing.T) {
	h := newHarness(t)
	w := h.signIn(h.link(time.Minute), map[string]string{"X-Forwarded-Proto": "https"}) // httptest's peer is 192.0.2.1
	if w.Result().Cookies()[0].Secure {
		t.Fatal("trusted X-Forwarded-Proto from a remote peer")
	}
	r := httptest.NewRequest("POST", "/sign-in", strings.NewReader(url.Values{"code": {h.link(time.Minute)}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	h.server.ServeHTTP(rec, r)
	if c := rec.Result().Cookies(); len(c) != 1 || !c[0].Secure {
		t.Fatalf("loopback proxy over HTTPS: %v", c)
	}
	r = httptest.NewRequest("POST", "/sign-in", strings.NewReader(url.Values{"code": {h.link(time.Minute)}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	h.server.ServeHTTP(rec, r)
	if c := rec.Result().Cookies(); len(c) != 1 || !c[0].Secure {
		t.Fatalf("direct TLS: %v", c)
	}
}

func TestWebForwardsReadsWithTheServiceToken(t *testing.T) {
	h := newHarness(t)
	cookie := h.session()
	w := h.do("GET", "/v1/market/closes?days=14", nil, map[string]string{"Cookie": cookie, "Authorization": "Bearer browser-supplied"})
	if w.Code != http.StatusOK || w.Body.String() != `{"path":"/v1/market/closes","query":"days=14"}` {
		t.Fatalf("forward: %d %s", w.Code, w.Body)
	}
	h.service.mu.Lock()
	last := h.service.last
	h.service.mu.Unlock()
	if last.Header.Get("Authorization") != "Bearer "+testToken || last.Header.Get("Cookie") != "" {
		t.Fatalf("service saw Authorization %q and Cookie %q", last.Header.Get("Authorization"), last.Header.Get("Cookie"))
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Fatal("passed the service's Set-Cookie to the browser")
	}
	if head := h.do("HEAD", "/v1/operations", nil, map[string]string{"Cookie": cookie}); head.Code != http.StatusOK {
		t.Fatalf("HEAD: %d", head.Code)
	}
}

func TestWebForwardRefusesChanges(t *testing.T) {
	h := newHarness(t)
	cookie := h.session()
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		w := h.do(method, "/v1/actions", strings.NewReader("{}"), map[string]string{"Cookie": cookie, "Sec-Fetch-Site": "same-origin"})
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: %d", method, w.Code)
		}
	}
	if n := h.service.calls.Load(); n != 0 {
		t.Fatalf("the service saw %d change requests", n)
	}
}

func TestWebRefusesCrossOriginPosts(t *testing.T) {
	h := newHarness(t)
	for name, headers := range map[string]map[string]string{
		"cross-site fetch": {"Sec-Fetch-Site": "cross-site"},
		"same-site fetch":  {"Sec-Fetch-Site": "same-site"},
		"foreign origin":   {"Origin": "https://evil.example"},
	} {
		if w := h.signIn(h.link(time.Minute), headers); w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := h.signIn(h.link(time.Minute), map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://example.com"}); w.Code != http.StatusSeeOther {
		t.Fatalf("same-origin sign-in: %d", w.Code)
	}
	if w := h.do("POST", "/sign-out", nil, map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site sign-out: %d", w.Code)
	}
}

func TestWebServiceErrorsDoNotLeakTheToken(t *testing.T) {
	h := newHarness(t)
	cookie := h.session()
	h.service.Close()
	w := h.do("GET", "/v1/operations", nil, map[string]string{"Cookie": cookie})
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "service_unreachable") {
		t.Fatalf("service down: %d %s", w.Code, w.Body)
	}
}

func TestWebSecretFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	first, err := LoadSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, SecretFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", info.Mode(), err)
	}
	second, err := LoadSecret(dir)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("second load: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, SecretFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecret(dir); err == nil {
		t.Fatal("accepted a key file others can read")
	}
	if err := os.WriteFile(filepath.Join(dir, SecretFile), []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, SecretFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecret(dir); err == nil || strings.Contains(err.Error(), "short") {
		t.Fatalf("bad key file: %v", err)
	}
}

func TestWebListenAddress(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:40881": true, "[::1]:40881": true, "localhost:40881": true, "0.0.0.0:40881": false, ":40881": false, "100.64.0.1:40881": false, "127.0.0.1": false} {
		if err := CheckListenAddress(addr, false); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if err := CheckListenAddress("0.0.0.0:40881", true); err != nil {
		t.Fatal(err)
	}
}
