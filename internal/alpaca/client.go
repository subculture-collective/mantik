package alpaca

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var ErrBackpressure = errors.New("alpaca request already in flight")

// Query is restricted to market reads. No account/order path can be requested.
type Query struct {
	MinStrike  string `json:"min_strike,omitempty"`
	MaxStrike  string `json:"max_strike,omitempty"`
	PageToken  string
	Capability string
	Symbols    []string
	Start      string
	End        string
	Status     string `json:"status,omitempty"`
}
type Response struct {
	Original   string
	SHA256     string
	ReceivedAt time.Time
	Attempts   int
}

type Client struct {
	key, secret, feed          string
	oauthToken                 string
	http                       *http.Client
	gate                       chan struct{}
	last                       time.Time
	interval, barInterval      time.Duration
	dataOrigin, calendarOrigin string
}

// NewClient does not perform network access. Calendar reads use the paper
// endpoint; quote reads use the separate Market Data origin with explicit feed.
func NewClient(key, secret, feed string) (*Client, error) {
	valid := func(s string) bool { return s != "" && len(s) <= 512 && !strings.ContainsFunc(s, unicode.IsControl) }
	if !valid(key) || !valid(secret) || !slices.Contains([]string{"iex", "sip", "delayed_sip"}, feed) {
		return nil, errors.New("alpaca reads require credentials and explicit supported feed")
	}
	return &Client{key: key, secret: secret, feed: feed, http: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, gate: make(chan struct{}, 1), interval: time.Second, barInterval: barInterval, dataOrigin: "https://data.alpaca.markets", calendarOrigin: "https://paper-api.alpaca.markets"}, nil
}

func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) target(q Query, now time.Time) (string, error) {
	switch q.Capability {
	case "option_contracts", "option_bars", "option_trades":
		return c.optionsTarget(q, now)
	case "stock_assets":
		if len(q.Symbols) != 0 || q.Start != "" || q.End != "" || q.PageToken != "" || !slices.Contains([]string{"active", "inactive"}, q.Status) {
			return "", errors.New("invalid asset list query")
		}
		return c.calendarOrigin + "/v2/assets?" + url.Values{"asset_class": {"us_equity"}, "status": {q.Status}}.Encode(), nil
	case "daily_bars":
		return c.barsTarget(q, now)
	case "latest_quotes":
		if len(q.Symbols) < 1 || len(q.Symbols) > 10 || q.Start != "" || q.End != "" || q.PageToken != "" {
			return "", errors.New("quote request requires 1–10 symbols")
		}
		symbols := slices.Clone(q.Symbols)
		slices.Sort(symbols)
		for n, s := range symbols {
			if !symbolPattern.MatchString(s) || n > 0 && symbols[n-1] == s {
				return "", errors.New("invalid quote symbols")
			}
		}
		v := url.Values{"symbols": {strings.Join(symbols, ",")}, "feed": {c.feed}, "currency": {"USD"}}
		return c.dataOrigin + "/v2/stocks/quotes/latest?" + v.Encode(), nil
	case "corporate_actions":
		if !validCorporateActionPageToken(q.PageToken) {
			return "", errors.New("invalid corporate-action page token")
		}
		if _, _, err := calendarRange(q.Start, q.End); err != nil {
			return "", err
		}
		symbols := slices.Clone(q.Symbols)
		slices.Sort(symbols)
		if len(symbols) < 1 || len(symbols) > 10 {
			return "", errors.New("corporate actions require 1–10 symbols")
		}
		for n, symbol := range symbols {
			if !symbolPattern.MatchString(symbol) || n > 0 && symbols[n-1] == symbol {
				return "", errors.New("invalid corporate-action symbols")
			}
		}
		v := url.Values{"symbols": {strings.Join(symbols, ",")}, "start": {q.Start}, "end": {q.End}, "region": {"us"}, "data_quality": {"all"}, "sort": {"asc"}, "limit": {"1000"}}
		if q.PageToken != "" {
			v.Set("page_token", q.PageToken)
		}
		return c.dataOrigin + "/v1/corporate-actions?" + v.Encode(), nil
	case "share_actions", "distributions":
		if len(q.Symbols) != 0 || q.Status != "" || !validCorporateActionPageToken(q.PageToken) {
			return "", errors.New("invalid whole-market corporate-action query")
		}
		if _, _, err := calendarRange(q.Start, q.End); err != nil {
			return "", err
		}
		types := ShareActionTypes
		if q.Capability == "distributions" {
			types = DistributionTypes
		}
		v := url.Values{"types": {strings.Join(types, ",")}, "start": {q.Start}, "end": {q.End}, "region": {"us"}, "data_quality": {"all"}, "sort": {"asc"}, "limit": {"1000"}}
		if q.PageToken != "" {
			v.Set("page_token", q.PageToken)
		}
		return c.dataOrigin + "/v1/corporate-actions?" + v.Encode(), nil
	case "market_calendar":
		if len(q.Symbols) != 0 || q.PageToken != "" {
			return "", errors.New("calendar query does not accept symbols")
		}
		if _, _, err := calendarRange(q.Start, q.End); err != nil {
			return "", err
		}
		v := url.Values{"start": {q.Start}, "end": {q.End}, "date_type": {"TRADING"}}
		return c.calendarOrigin + "/v2/calendar?" + v.Encode(), nil
	default:
		return "", errors.New("unsupported Alpaca read capability")
	}
}

// Fetch admits one in-flight operation, at least one second between attempts
// (barInterval for daily bars), at most three attempts, and at most 1 MiB per
// response. A 429 waits for Retry-After or X-RateLimit-Reset. The caller must
// retain response bytes and attribution before normalization or any service
// submission.
func (c *Client) Fetch(ctx context.Context, q Query) (Response, error) {
	return c.fetch(ctx, q, nil, time.Now)
}

// The private observer durably records each attempt before a request and its
// bounded response before retrying or returning success. Observer failure stops
// acquisition immediately; it is never treated as a transport retry.
func (c *Client) fetch(ctx context.Context, q Query, observe func(ReadAttempt) error, now func() time.Time) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	target, err := c.target(q, now().UTC())
	if err != nil {
		return Response{}, err
	}
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	default:
		return Response{}, ErrBackpressure
	}
	interval := c.interval
	if q.Capability == "daily_bars" || strings.HasPrefix(q.Capability, "option_") {
		interval = c.barInterval
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if err := wait(ctx, time.Until(c.last.Add(interval))); err != nil {
			return Response{}, err
		}
		if observe != nil {
			if err := observe(ReadAttempt{Number: attempt, State: "started", At: now().UTC()}); err != nil {
				return Response{}, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return Response{}, errors.New("invalid Alpaca read request")
		}
		if c.oauthToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.oauthToken)
		} else {
			req.Header.Set("APCA-API-KEY-ID", c.key)
			req.Header.Set("APCA-API-SECRET-KEY", c.secret)
		}
		c.last = time.Now()
		res, err := c.http.Do(req)
		if err != nil {
			if observe != nil {
				if e := observe(ReadAttempt{Number: attempt, State: "transport_failed", At: now().UTC()}); e != nil {
					return Response{}, e
				}
			}
			if ctx.Err() != nil {
				return Response{}, ctx.Err()
			}
			if attempt == 3 {
				return Response{}, errors.New("alpaca transport failed after bounded retries")
			}
			continue
		}
		limit := MaxBytes
		if q.Capability == "stock_assets" {
			limit = 16 << 20
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
		_ = res.Body.Close()
		receivedAt := now().UTC()
		if observe != nil {
			bounded := raw
			if len(bounded) > limit {
				bounded = bounded[:limit]
			}
			if err := observe(ReadAttempt{Number: attempt, State: "response", At: receivedAt, HTTPStatus: res.StatusCode, Raw: bounded, Partial: readErr != nil || len(raw) > limit}); err != nil {
				return Response{}, err
			}
		}
		if len(raw) > limit {
			return Response{}, errors.New("alpaca response exceeds capability byte bound")
		}
		if res.StatusCode == 200 && readErr == nil {
			return Response{Original: string(raw), SHA256: Digest(string(raw)), ReceivedAt: receivedAt, Attempts: attempt}, nil
		}
		retry := res.StatusCode == 429 || res.StatusCode >= 500 && res.StatusCode <= 599 || res.StatusCode == 200 && readErr != nil
		if !retry || attempt == 3 {
			return Response{}, fmt.Errorf("alpaca read failed (HTTP %d; attempts %d)", res.StatusCode, attempt)
		}
		if res.StatusCode == 429 {
			delay := interval
			if value := res.Header.Get("Retry-After"); value != "" {
				seconds, e := strconv.Atoi(value)
				if e == nil && seconds >= 0 && seconds <= 30 {
					delay = time.Duration(seconds) * time.Second
				} else if at, e := http.ParseTime(value); e == nil {
					delay = time.Until(at)
				} else {
					return Response{}, errors.New("alpaca rate limit has invalid or excessive retry delay")
				}
				if delay > 30*time.Second {
					return Response{}, errors.New("alpaca rate limit exceeds bounded retry window")
				}
			} else if value := res.Header.Get("X-RateLimit-Reset"); value != "" {
				// Market Data reports when the per-minute window resets, in Unix seconds.
				unix, e := strconv.ParseInt(value, 10, 64)
				if e != nil {
					return Response{}, errors.New("alpaca rate limit has an invalid reset time")
				}
				delay = time.Unix(unix, 0).Sub(now())
				if delay > 61*time.Second {
					return Response{}, errors.New("alpaca rate limit exceeds bounded retry window")
				}
			}
			if delay < interval {
				delay = interval
			}
			if err := wait(ctx, delay); err != nil {
				return Response{}, err
			}
		}
	}
	return Response{}, errors.New("alpaca retry limit exhausted")
}

// PaceBars spaces this client's daily-bar requests, retries included, at least
// interval apart. It refuses an interval shorter than the default, which
// already uses most of the free plan's 200 requests a minute.
func (c *Client) PaceBars(interval time.Duration) error {
	if interval < barInterval || interval > time.Minute {
		return fmt.Errorf("bar pacing must be between %v and 1m", barInterval)
	}
	c.barInterval = interval
	return nil
}

// PaceRequests spaces every request of this client, bar requests included,
// at least interval apart. It refuses an interval shorter than the default
// one second.
func (c *Client) PaceRequests(interval time.Duration) error {
	if interval < time.Second || interval > time.Minute {
		return errors.New("request pacing must be between 1s and 1m")
	}
	c.interval, c.barInterval = interval, max(c.barInterval, interval)
	return nil
}

// NewReadClient accepts exactly one credential mode for the GET-only data client.
func NewReadClient(credentials PaperCredentials, feed string) (*Client, error) {
	if credentials.OAuthToken == "" {
		return NewClient(credentials.Key, credentials.Secret, feed)
	}
	if credentials.Key != "" || credentials.Secret != "" || len(credentials.OAuthToken) > 4096 || strings.ContainsFunc(credentials.OAuthToken, unicode.IsSpace) || strings.ContainsFunc(credentials.OAuthToken, unicode.IsControl) {
		return nil, errors.New("read client requires exactly one valid credential mode")
	}
	c, err := NewClient("oauth", "oauth", feed)
	if err != nil {
		return nil, err
	}
	c.key, c.secret, c.oauthToken = "", "", credentials.OAuthToken
	return c, nil
}
