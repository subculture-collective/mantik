// Package bluesky reads public AT Protocol / Bluesky AppView profiles and
// author feeds without login, retaining raw provider responses and verifying
// permanent DID identity before mapping assertions into Mantik social recordings.
package bluesky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const DefaultOrigin = "https://public.api.bsky.app"
const MaxResponseBytes = 2 << 20
const MaxFeedLimit = 50
const MaxGetPostsBatch = 25
const maxTextBytes = 8192

var ErrInvalidInput = errors.New("invalid bluesky request")
var ErrIdentityMismatch = errors.New("bluesky account identity mismatch")
var ErrAccountUnavailable = errors.New("bluesky account unavailable")
var ErrConnectorUnavailable = errors.New("bluesky connector unavailable")

var didPLCPattern = regexp.MustCompile(`^did:plc:[a-z0-9]{8,64}$`)
var didWebPattern = regexp.MustCompile(`^did:web:[a-zA-Z0-9.-]+(:[0-9]+)?(:[a-zA-Z0-9._-]+)*$`)
var handlePattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)
var postURIPattern = regexp.MustCompile(`^at://did:(plc:[a-z0-9]{8,64}|web:[a-zA-Z0-9.-]+)/app\.bsky\.feed\.(post|repost)/[A-Za-z0-9._~:-]{1,64}$`)

// ValidDID reports whether s is a supported permanent AT Protocol DID.
func ValidDID(s string) bool {
	return len(s) <= 256 && (didPLCPattern.MatchString(s) || didWebPattern.MatchString(s))
}

// ValidHandle reports whether s looks like a Bluesky domain handle.
func ValidHandle(s string) bool {
	return len(s) <= 253 && handlePattern.MatchString(s)
}

// ValidPostURI reports whether s is a valid AT-URI for a post or repost record.
func ValidPostURI(s string) bool {
	return len(s) <= 256 && postURIPattern.MatchString(s)
}

type RawCapture struct {
	Endpoint    string    `json:"endpoint"`
	URL         string    `json:"url"`
	RequestedAt time.Time `json:"requested_at"`
	CompletedAt time.Time `json:"completed_at"`
	HTTPStatus  int       `json:"http_status"`
	BodySHA256  string    `json:"body_sha256"`
	Body        []byte    `json:"body"`
}

type Profile struct {
	DID            string `json:"did"`
	Handle         string `json:"handle"`
	DisplayName    string `json:"displayName,omitempty"`
	VerifiedStatus string `json:"verifiedStatus,omitempty"`
}

type ProfileResult struct {
	Profile Profile
	Capture RawCapture
}

type FacetTag struct {
	Type string `json:"$type"`
	Tag  string `json:"tag"`
}

type Facet struct {
	Features []FacetTag `json:"features"`
}

type RepostReason struct {
	URI       string    `json:"uri"`
	CID       string    `json:"cid"`
	ByDID     string    `json:"by_did"`
	IndexedAt time.Time `json:"indexed_at"`
}

type FeedItem struct {
	URI          string
	CID          string
	AuthorDID    string
	AuthorHandle string
	Text         string
	CreatedAt    time.Time
	Facets       []Facet
	Repost       *RepostReason
}

type FeedResult struct {
	Items   []FeedItem
	Capture RawCapture
}

type PostsResult struct {
	Present  map[string]bool
	Captures []RawCapture
}

type Client struct {
	origin string
	http   *http.Client
	now    func() time.Time
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func NewClient() *Client {
	return &Client{origin: DefaultOrigin, http: defaultHTTPClient(), now: time.Now}
}

func NewClientWithOrigin(origin string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(origin)
	trusted := u != nil && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))
	if err != nil || !trusted || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return nil, ErrInvalidInput
	}
	if hc == nil {
		hc = defaultHTTPClient()
	}
	return &Client{origin: strings.TrimRight(origin, "/"), http: hc, now: time.Now}, nil
}

func (c *Client) get(ctx context.Context, endpoint string, q url.Values) (RawCapture, error) {
	u := c.origin + endpoint
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	reqAt := c.now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RawCapture{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	doneAt := c.now().UTC()
	if err != nil {
		return RawCapture{Endpoint: endpoint, URL: u, RequestedAt: reqAt, CompletedAt: doneAt}, fmt.Errorf("%w: %v", ErrConnectorUnavailable, err)
	}
	defer res.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(res.Body, MaxResponseBytes+1))
	cap := RawCapture{
		Endpoint:    endpoint,
		URL:         u,
		RequestedAt: reqAt,
		CompletedAt: doneAt,
		HTTPStatus:  res.StatusCode,
		BodySHA256:  workerplan.Digest(body),
		Body:        body,
	}
	if readErr != nil || len(body) > MaxResponseBytes {
		return cap, ErrConnectorUnavailable
	}
	if res.StatusCode != http.StatusOK {
		return cap, classifyHTTPError(res.StatusCode, body)
	}
	return cap, nil
}

func classifyHTTPError(status int, body []byte) error {
	var wire struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &wire)
	code := strings.ToLower(wire.Error + " " + wire.Message)
	if status == http.StatusNotFound || strings.Contains(code, "accountdeactivated") || strings.Contains(code, "accounttakedown") || strings.Contains(code, "not found") || strings.Contains(code, "unable to resolve handle") {
		return fmt.Errorf("%w: http %d", ErrAccountUnavailable, status)
	}
	if status == http.StatusBadRequest && (strings.Contains(code, "actor must be") || strings.Contains(code, "invalid")) {
		return fmt.Errorf("%w: http %d", ErrAccountUnavailable, status)
	}
	return fmt.Errorf("%w: http %d", ErrConnectorUnavailable, status)
}

// GetProfile resolves and verifies the profile for a DID or handle. When actor
// is a DID, the returned profile DID must match it exactly.
func (c *Client) GetProfile(ctx context.Context, actor string) (ProfileResult, error) {
	if !ValidDID(actor) && !ValidHandle(actor) {
		return ProfileResult{}, ErrInvalidInput
	}
	q := url.Values{"actor": {actor}}
	cap, err := c.get(ctx, "/xrpc/app.bsky.actor.getProfile", q)
	if err != nil {
		return ProfileResult{Capture: cap}, err
	}
	var wire struct {
		DID          string `json:"did"`
		Handle       string `json:"handle"`
		DisplayName  string `json:"displayName"`
		Verification struct {
			VerifiedStatus string `json:"verifiedStatus"`
		} `json:"verification"`
	}
	if err := json.Unmarshal(cap.Body, &wire); err != nil || !ValidDID(wire.DID) {
		return ProfileResult{Capture: cap}, ErrConnectorUnavailable
	}
	if ValidDID(actor) && wire.DID != actor {
		return ProfileResult{Capture: cap}, fmt.Errorf("%w: expected %s got %s", ErrIdentityMismatch, actor, wire.DID)
	}
	return ProfileResult{
		Profile: Profile{
			DID:            wire.DID,
			Handle:         wire.Handle,
			DisplayName:    wire.DisplayName,
			VerifiedStatus: wire.Verification.VerifiedStatus,
		},
		Capture: cap,
	}, nil
}

// GetAuthorFeed fetches recent posts and reposts for a DID and checks that
// every item's primary actor matches the watched DID.
func (c *Client) GetAuthorFeed(ctx context.Context, did string, limit int) (FeedResult, error) {
	if !ValidDID(did) {
		return FeedResult{}, ErrInvalidInput
	}
	if limit <= 0 || limit > MaxFeedLimit {
		limit = 25
	}
	q := url.Values{"actor": {did}, "limit": {fmt.Sprintf("%d", limit)}}
	cap, err := c.get(ctx, "/xrpc/app.bsky.feed.getAuthorFeed", q)
	if err != nil {
		return FeedResult{Capture: cap}, err
	}
	var wire struct {
		Feed []struct {
			Post struct {
				URI    string `json:"uri"`
				CID    string `json:"cid"`
				Author struct {
					DID    string `json:"did"`
					Handle string `json:"handle"`
				} `json:"author"`
				Record struct {
					Type      string  `json:"$type"`
					Text      string  `json:"text"`
					CreatedAt string  `json:"createdAt"`
					Facets    []Facet `json:"facets"`
				} `json:"record"`
			} `json:"post"`
			Reason *struct {
				Type      string `json:"$type"`
				URI       string `json:"uri"`
				CID       string `json:"cid"`
				IndexedAt string `json:"indexedAt"`
				By        struct {
					DID string `json:"did"`
				} `json:"by"`
			} `json:"reason"`
		} `json:"feed"`
	}
	if err := json.Unmarshal(cap.Body, &wire); err != nil || wire.Feed == nil {
		return FeedResult{Capture: cap}, ErrConnectorUnavailable
	}
	items := make([]FeedItem, 0, len(wire.Feed))
	for _, entry := range wire.Feed {
		if !ValidPostURI(entry.Post.URI) || !ValidDID(entry.Post.Author.DID) {
			return FeedResult{Capture: cap}, ErrConnectorUnavailable
		}
		if entry.Post.Record.Type != "" && entry.Post.Record.Type != "app.bsky.feed.post" {
			continue
		}
		createdAt, err := time.Parse(time.RFC3339Nano, entry.Post.Record.CreatedAt)
		if err != nil {
			return FeedResult{Capture: cap}, ErrConnectorUnavailable
		}
		text := entry.Post.Record.Text
		if !utf8.ValidString(text) || len(text) > maxTextBytes {
			continue
		}
		item := FeedItem{
			URI:          entry.Post.URI,
			CID:          entry.Post.CID,
			AuthorDID:    entry.Post.Author.DID,
			AuthorHandle: entry.Post.Author.Handle,
			Text:         text,
			CreatedAt:    createdAt.UTC(),
			Facets:       entry.Post.Record.Facets,
		}
		if entry.Reason != nil && entry.Reason.Type == "app.bsky.feed.defs#reasonRepost" {
			if !ValidPostURI(entry.Reason.URI) || !ValidDID(entry.Reason.By.DID) {
				return FeedResult{Capture: cap}, ErrConnectorUnavailable
			}
			if entry.Reason.By.DID != did {
				return FeedResult{Capture: cap}, fmt.Errorf("%w: repost actor %s != %s", ErrIdentityMismatch, entry.Reason.By.DID, did)
			}
			indexedAt, err := time.Parse(time.RFC3339Nano, entry.Reason.IndexedAt)
			if err != nil {
				return FeedResult{Capture: cap}, ErrConnectorUnavailable
			}
			item.Repost = &RepostReason{
				URI:       entry.Reason.URI,
				CID:       entry.Reason.CID,
				ByDID:     entry.Reason.By.DID,
				IndexedAt: indexedAt.UTC(),
			}
		} else if item.AuthorDID != did {
			return FeedResult{Capture: cap}, fmt.Errorf("%w: post author %s != %s", ErrIdentityMismatch, item.AuthorDID, did)
		}
		items = append(items, item)
	}
	return FeedResult{Items: items, Capture: cap}, nil
}

// GetPosts checks which of the supplied post URIs still exist on the AppView.
// Omitted URIs on a 200 OK response indicate the post was deleted.
func (c *Client) GetPosts(ctx context.Context, uris []string) (PostsResult, error) {
	result := PostsResult{Present: map[string]bool{}}
	if len(uris) == 0 {
		return result, nil
	}
	for _, u := range uris {
		if !ValidPostURI(u) {
			return PostsResult{}, ErrInvalidInput
		}
	}
	for i := 0; i < len(uris); i += MaxGetPostsBatch {
		end := min(i+MaxGetPostsBatch, len(uris))
		q := url.Values{}
		for _, u := range uris[i:end] {
			q.Add("uris", u)
		}
		cap, err := c.get(ctx, "/xrpc/app.bsky.feed.getPosts", q)
		result.Captures = append(result.Captures, cap)
		if err != nil {
			return result, err
		}
		var wire struct {
			Posts []struct {
				URI string `json:"uri"`
			} `json:"posts"`
		}
		if err := json.Unmarshal(cap.Body, &wire); err != nil || wire.Posts == nil {
			return result, ErrConnectorUnavailable
		}
		for _, p := range wire.Posts {
			if p.URI != "" {
				result.Present[p.URI] = true
			}
		}
	}
	return result, nil
}
