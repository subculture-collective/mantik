package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

// POST /api/kalshi-book/pause and /api/kalshi-book/resume are the terminal
// app's Kalshi › Book keys p and u. The server asks the service to pause or
// resume the Kalshi paper book it runs, with the service token, as the
// terminal app does; the browser sends no book name. The body must say
// {"confirmed":true}: without it the answer is 409 with the question the
// owner is asked, so a request that skipped the dialog changes nothing.

// KalshiBookRequest is the body of POST /api/kalshi-book/{action}.
type KalshiBookRequest struct {
	Confirmed bool `json:"confirmed,omitempty"`
}

// kalshiBookWarnings are the terminal app's confirmation texts.
var kalshiBookWarnings = map[string][2]string{
	"pause":  {"Pause the Kalshi book?", "A paused book refuses new orders and maker quotes. Cancels, expiry and settlement still apply. Paper money only."},
	"resume": {"Resume the Kalshi book?", "The cycle may place intents again at its next run. Paper money only."},
}

func (s *Server) kalshiBook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.PathValue("action")
		words, ok := kalshiBookWarnings[action]
		if !ok {
			writeJSON(w, http.StatusNotFound, "there is no such Kalshi book action", "not_found")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeJSON(w, http.StatusMethodNotAllowed, "the Kalshi book is changed with POST", "method_not_allowed")
			return
		}
		if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
			writeJSON(w, http.StatusUnsupportedMediaType, "send the request as JSON", "unsupported_media_type")
			return
		}
		var req KalshiBookRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil {
			writeJSON(w, http.StatusBadRequest, "the request could not be read", "bad_request")
			return
		}
		if !req.Confirmed {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(Confirmation{Error: words[1], Code: "confirm_required", Title: words[0], Warning: words[1]})
			return
		}
		status, raw, err := s.postService(r.Context(), "/v1/kalshi/book/"+action)
		switch {
		case err != nil:
			writeJSON(w, http.StatusBadGateway, err.Error(), "service_unreachable")
		case status == http.StatusOK:
			s.cfg.Log.Info("kalshi book changed", "action", action)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(append(raw, '\n'))
		default:
			var failure struct{ Error string }
			_ = json.Unmarshal(raw, &failure)
			code := "service_refused"
			if status == http.StatusConflict {
				code = "conflict"
			} else if status == http.StatusNotFound {
				code = "not_found"
			}
			if status != http.StatusConflict && status != http.StatusNotFound {
				status = http.StatusBadGateway
			}
			writeJSON(w, status, failureText(status, failure.Error), code)
		}
	})
}

// postService sends an empty-bodied POST to the service with its token and
// returns the status and the body, at most 8 MiB.
func (s *Server) postService(ctx context.Context, path string) (int, []byte, error) {
	cfg := s.cfg
	u := *cfg.Service
	u.Path, u.RawQuery, _ = strings.Cut(path, "?")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader("{}"))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	client := &http.Client{Transport: cfg.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			cfg.Log.Warn("service request failed", "path", u.Path, "error", err)
		}
		return 0, nil, &serviceError{text: "The Mantik service cannot be reached.", err: err}
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, &serviceError{text: "The Mantik service's answer could not be read.", err: err}
	}
	return res.StatusCode, raw, nil
}
