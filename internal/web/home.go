package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/overview"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// home serves GET /api/home[?book=<id>]: the overview the terminal app's Home
// shows, gathered by internal/overview, with the paper book named, or the
// first one, as the terminal app shows the book it was given. It reads the
// service itself with the token and the host through Config.Host, so the
// browser needs neither.
func (s *Server) home() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeJSON(w, http.StatusMethodNotAllowed, "this route only reads", "method_not_allowed")
			return
		}
		book := r.URL.Query().Get("book")
		if book != "" && !bookID.MatchString(book) {
			writeJSON(w, http.StatusBadRequest, "name a paper book", "bad_book")
			return
		}
		o := overview.Gather(r.Context(), serviceReader{s, s.cfg.Host}, overview.Options{Book: book, Now: s.cfg.Now})
		raw, err := json.Marshal(o)
		if err != nil {
			s.cfg.Log.Warn("overview cannot be encoded", "error", err)
			writeJSON(w, http.StatusInternalServerError, "the overview cannot be written", "internal")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(append(raw, '\n'))
	})
}

// serviceReader gives the overview the service's /v1 answers, read with the
// service token, and the host's readers.
type serviceReader struct {
	s *Server
	overview.HostReader
}

func (r serviceReader) Get(ctx context.Context, path string, out any, _ time.Duration) error {
	cfg := r.s.cfg
	u := *cfg.Service
	u.Path, u.RawQuery, _ = strings.Cut(path, "?")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	client := &http.Client{Transport: cfg.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			cfg.Log.Warn("service request failed", "path", u.Path, "error", err)
		}
		return &serviceError{text: "The Mantik service cannot be reached.", err: err}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var failure struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&failure)
		return &serviceError{status: res.StatusCode, text: failureText(res.StatusCode, failure.Error)}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out) != nil {
		return &serviceError{text: "The service's answer could not be read; is it an older version?"}
	}
	return nil
}

// failureText says in words what a failed answer from the service means.
func failureText(status int, message string) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "The Mantik service refused the web app. Start mantik web with the service's token."
	case status == http.StatusNotFound && message == "":
		return "The running Mantik service does not offer this. It may be an older version."
	case message != "":
		return "The Mantik service said: " + words.Plain(message)
	}
	return fmt.Sprintf("The Mantik service failed with HTTP status %d.", status)
}

// serviceError is a failed read of the service in the reader's words. Its
// text never holds the service's address or the token.
type serviceError struct {
	status int // 0 when the service sent no answer
	text   string
	err    error
}

func (e *serviceError) Error() string   { return e.text }
func (e *serviceError) Unwrap() error   { return e.err }
func (e *serviceError) HTTPStatus() int { return e.status }
