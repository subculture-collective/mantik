// Package web serves Mantik's browser app. It keeps the service token on the
// server: a signed-in browser reads the service through a forward that adds
// the token and passes only GET and HEAD.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/hostjob"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
)

// CookieName is the session cookie's name.
const CookieName = "mantik_session"

//go:embed placeholder.html
var placeholder []byte

//go:embed sign-in.html
var signInSource string

var signInPage = template.Must(template.New("sign-in").Parse(signInSource))

// HostReader is what the routes under /api/ read on this machine: what the
// overview reads, and a service's log.
type HostReader interface {
	overview.HostReader
	// Log reads the newest 200 log lines of one service, newest first.
	Log(ctx context.Context, u hostinfo.Unit) ([]string, error)
}

// Config is what the server needs. Token is the service's bearer token; it is
// sent only to Service and never to the browser.
type Config struct {
	Service *url.URL
	Token   string
	Secret  []byte
	// Host reads this machine for the routes under /api/.
	Host HostReader
	// StateDir is Mantik's private state directory, which holds the saved
	// investigations and daily briefs that /api/investigations and
	// /api/briefs read. Without it those routes answer 503.
	StateDir string
	// Jobs runs what /api/jobs starts. mantik web makes it with the context
	// of the command, so its runs end when mantik web stops. Without it the
	// job routes answer 503.
	Jobs *hostjob.Runner
	// Binary is the mantik program those runs and GET /api/commands/{name}/help
	// start: the running executable. Empty means "mantik" on the PATH.
	Binary    string
	Log       *slog.Logger
	Now       func() time.Time
	Transport http.RoundTripper
	// App is the built React app. Nil means the one embedded in the binary.
	// Without an index.html in it, the server shows a placeholder page.
	App fs.FS
}

// Server is the web app's HTTP handler.
type Server struct {
	cfg     Config
	handler http.Handler

	mu   sync.Mutex
	used map[string]time.Time // sign-in link ids already used, until they expire
}

// New checks cfg and builds the server.
func New(cfg Config) (*Server, error) {
	if cfg.Service == nil || cfg.Service.Scheme != "http" && cfg.Service.Scheme != "https" || cfg.Service.Host == "" || cfg.Service.User != nil || cfg.Service.RawQuery != "" || cfg.Service.Path != "" && cfg.Service.Path != "/" {
		return nil, errors.New("the service URL must be an HTTP origin without credentials or a path")
	}
	if len(cfg.Secret) != secretBytes {
		return nil, errors.New("invalid sign-in key")
	}
	if cfg.Host == nil {
		return nil, errors.New("the web app needs a reader for this machine")
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Binary == "" {
		cfg.Binary = "mantik"
	}
	if cfg.Transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 2 * time.Minute
		cfg.Transport = t
	}
	s := &Server{cfg: cfg, used: map[string]time.Time{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sign-in", s.signInForm)
	mux.HandleFunc("POST /sign-in", s.signIn)
	mux.HandleFunc("POST /sign-out", s.signOut)
	mux.Handle("/v1/", s.signedIn(s.forward()))
	// Local routes are JSON under /api/.
	mux.Handle("/api/home", s.signedIn(s.home()))
	mux.Handle("/api/services", s.signedIn(s.services()))
	mux.Handle("/api/services/log", s.signedIn(s.serviceLog()))
	mux.Handle("/api/collector", s.signedIn(s.collector()))
	s.files(mux)
	mux.Handle("/api/ideas", s.signedIn(s.ideas()))
	mux.Handle("/api/watchlist", s.signedIn(s.watchlist()))
	mux.Handle("/api/record-lists", s.signedIn(s.recordLists()))
	mux.Handle("/api/jobs", s.signedIn(s.jobs()))
	mux.Handle("/api/jobs/{id}", s.signedIn(s.job()))
	mux.Handle("/api/jobs/{id}/events", s.signedIn(s.jobEvents()))
	mux.Handle("/api/jobs/{id}/stop", s.signedIn(s.stopJob()))
	mux.Handle("/api/commands", s.signedIn(s.commandList()))
	mux.Handle("/api/commands/{name}/help", s.signedIn(s.commandHelp()))
	mux.Handle("/api/book-actions", s.signedIn(s.bookActions()))
	mux.Handle("/api/kalshi-book/{action}", s.signedIn(s.kalshiBook()))
	mux.Handle("/api/", s.signedIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, "there is no such route", "not_found")
	})))
	app := cfg.App
	if app == nil {
		app = builtApp()
	}
	mux.Handle("/", s.signedIn(appHandler(app)))
	s.handler = http.NewCrossOriginProtection().Handler(mux)
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	s.handler.ServeHTTP(w, r)
}

// forward sends GET and HEAD requests to the service with the token added.
func (s *Server) forward() http.Handler {
	service := *s.cfg.Service
	service.Path = ""
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&service)
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			if s.cfg.Token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+s.cfg.Token)
			}
		},
		Transport: s.cfg.Transport,
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Set-Cookie")
			return nil
		},
		ErrorLog: slog.NewLogLogger(s.cfg.Log.Handler(), slog.LevelWarn),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				s.cfg.Log.Warn("service request failed", "path", r.URL.Path, "error", err)
			}
			writeJSON(w, http.StatusBadGateway, "cannot reach the Mantik service", "service_unreachable")
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeJSON(w, http.StatusMethodNotAllowed, "the web app reads the service; it does not change it through /v1", "method_not_allowed")
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

// signedIn passes requests with a valid session. Others get the sign-in page
// or, when they asked for data, a 401 JSON answer.
func (s *Server) signedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.session(r) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/api/") || !strings.Contains(r.Header.Get("Accept"), "text/html") {
			writeJSON(w, http.StatusUnauthorized, "sign in first", "sign_in_required")
			return
		}
		s.page(w, http.StatusUnauthorized, "", "")
	})
}

func (s *Server) session(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return false
	}
	_, _, ok := verify(s.cfg.Secret, sessionKind, c.Value, s.cfg.Now())
	return ok
}

func (s *Server) signInForm(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	if code == "" && s.session(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.page(w, http.StatusOK, code, "")
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.page(w, http.StatusBadRequest, "", "That form could not be read.")
		return
	}
	code := linkCode(r.PostForm.Get("code"))
	now := s.cfg.Now()
	expires, id, ok := verify(s.cfg.Secret, linkKind, code, now)
	if ok && expires.After(now.Add(MaxLinkLife+time.Minute)) {
		ok = false // made with a longer life than any link may have
	}
	if ok {
		s.mu.Lock()
		for used, until := range s.used {
			if !now.Before(until) {
				delete(s.used, used)
			}
		}
		if _, seen := s.used[id]; seen {
			ok = false
		} else {
			s.used[id] = expires
		}
		s.mu.Unlock()
	}
	if !ok {
		s.cfg.Log.Info("sign-in refused")
		s.page(w, http.StatusUnauthorized, "", "That link has expired, was already used or is not a Mantik sign-in link. Run mantik web link for a new one.")
		return
	}
	value, err := sign(s.cfg.Secret, sessionKind, now.Add(SessionLife))
	if err != nil {
		s.page(w, http.StatusInternalServerError, "", "Signing in failed.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: value, Path: "/", MaxAge: int(SessionLife / time.Second), HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteStrictMode})
	s.cfg.Log.Info("signed in")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

// linkCode accepts the code itself or the whole link pasted into the form.
func linkCode(in string) string {
	in = strings.TrimSpace(in)
	if u, err := url.Parse(in); err == nil && u.RawQuery != "" {
		if code := u.Query().Get("code"); code != "" {
			return code
		}
	}
	return in
}

// overHTTPS reports whether the browser's request came over HTTPS: directly,
// or through a proxy on this machine such as tailscale serve.
func overHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback() && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) page(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = signInPage.Execute(w, struct{ Code, Error string }{code, message})
}

func writeJSON(w http.ResponseWriter, status int, message, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message, "code": code})
}

// CheckListenAddress accepts host:port on a loopback address, or any address
// when allowRemote is set.
func CheckListenAddress(addr string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q is not host:port", addr)
	}
	if allowRemote {
		return nil
	}
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s is not a loopback address; pass --allow-remote to listen there", addr)
}

// Serve answers on l until ctx ends, then waits up to 5 seconds for open
// requests.
func Serve(ctx context.Context, l net.Listener, h http.Handler, log *slog.Logger) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := server.Shutdown(shutdown)
	if served := <-done; !errors.Is(served, http.ErrServerClosed) && err == nil {
		err = served
	}
	return err
}
