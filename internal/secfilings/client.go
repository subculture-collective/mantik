// Package secfilings reads SEC EDGAR submissions and structured filing
// documents (Form 4 ownership reports and Form 144 notices) without any
// account, retaining raw provider responses for provenance. EDGAR requires a
// declared User-Agent with a contact and limits fair access to 10 requests
// per second; the client enforces a minimum interval between requests.
package secfilings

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
	"strconv"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const (
	DefaultSubmissionsOrigin = "https://data.sec.gov"
	DefaultArchivesOrigin    = "https://www.sec.gov"
	MaxSubmissionsBytes      = 16 << 20
	MaxDocumentBytes         = 4 << 20
	MaxTickersBytes          = 4 << 20
	// EDGAR fair-access limit is 10 requests per second for one client.
	minRequestInterval = 120 * time.Millisecond
)

var (
	ErrInvalidInput         = errors.New("invalid sec filings request")
	ErrFilingUnavailable    = errors.New("sec filing or account unavailable")
	ErrConnectorUnavailable = errors.New("sec connector unavailable")
	ErrIdentityMismatch     = errors.New("sec filing identity mismatch")
	// ErrPermanent marks a fetch that asking again cannot fix. Network
	// failures, 5xx, 429 and EDGAR's rate-limit 403 are not permanent.
	ErrPermanent = errors.New("permanent sec fetch failure")
)

var (
	cikPattern       = regexp.MustCompile(`^\d{10}$`)
	accessionPattern = regexp.MustCompile(`^\d{10}-\d{2}-\d{6}$`)
	tickerPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9.-]{0,9}$`)
)

// ValidCIK reports whether s is a zero-padded ten-digit EDGAR CIK.
func ValidCIK(s string) bool { return cikPattern.MatchString(s) }

// NormalizeCIK accepts a CIK with or without leading zeros and returns the
// zero-padded ten-digit form.
func NormalizeCIK(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" || len(t) > 10 {
		return "", false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	padded := strings.Repeat("0", 10-len(t)) + t
	if !ValidCIK(padded) {
		return "", false
	}
	return padded, true
}

func cikPathSegment(cik string) string {
	trimmed := strings.TrimLeft(cik, "0")
	if trimmed == "" {
		return "0"
	}
	return trimmed
}

// ValidUserAgent reports whether ua looks like EDGAR's declared form
// ("Name contact@example.com") without embedding credentials or newlines.
func ValidUserAgent(ua string) bool {
	ua = strings.TrimSpace(ua)
	if len(ua) < 8 || len(ua) > 256 || strings.ContainsAny(ua, "\r\n") || !strings.Contains(ua, " ") || !strings.Contains(ua, "@") {
		return false
	}
	return true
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

type FilingEntry struct {
	Accession          string
	Form               string
	FilingDate         time.Time
	ReportDate         time.Time
	AcceptanceDateTime time.Time
	PrimaryDocument    string
}

type Submissions struct {
	CIK     string
	Name    string
	Tickers []string
	Filings []FilingEntry
}

type SubmissionsResult struct {
	Submissions Submissions
	Capture     RawCapture
}

type DocumentResult struct {
	Body    []byte
	Capture RawCapture
}

type TickerResolution struct {
	Symbol string `json:"symbol"`
	CIK    string `json:"cik"`
	Name   string `json:"name"`
}

type Client struct {
	submissionsOrigin string
	archivesOrigin    string
	userAgent         string
	http              *http.Client
	now               func() time.Time
	mu                sync.Mutex
	lastRequest       time.Time
}

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second}
}

func trustedOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// NewClient builds the production EDGAR client. userAgent must be EDGAR's
// declared "Name contact@example.com" form; there is no default identity.
func NewClient(userAgent string) (*Client, error) {
	return newClient(DefaultSubmissionsOrigin, DefaultArchivesOrigin, userAgent, nil)
}

// NewClientWithOrigins overrides one or both origins (loopback test doubles);
// an empty origin keeps its production default.
func NewClientWithOrigins(submissionsOrigin, archivesOrigin, userAgent string, hc *http.Client) (*Client, error) {
	if submissionsOrigin == "" {
		submissionsOrigin = DefaultSubmissionsOrigin
	}
	if archivesOrigin == "" {
		archivesOrigin = DefaultArchivesOrigin
	}
	return newClient(submissionsOrigin, archivesOrigin, userAgent, hc)
}

func newClient(submissionsOrigin, archivesOrigin, userAgent string, hc *http.Client) (*Client, error) {
	if !trustedOrigin(submissionsOrigin) || !trustedOrigin(archivesOrigin) || !ValidUserAgent(userAgent) {
		return nil, ErrInvalidInput
	}
	if hc == nil {
		hc = defaultHTTPClient()
	}
	return &Client{
		submissionsOrigin: strings.TrimRight(submissionsOrigin, "/"),
		archivesOrigin:    strings.TrimRight(archivesOrigin, "/"),
		userAgent:         strings.TrimSpace(userAgent),
		http:              hc,
		now:               time.Now,
	}, nil
}

func (c *Client) throttle(ctx context.Context) error {
	c.mu.Lock()
	now := c.now()
	wait := minRequestInterval - now.Sub(c.lastRequest)
	c.lastRequest = now.Add(max(wait, 0))
	c.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) get(ctx context.Context, origin, endpoint string, maxBytes int64) (RawCapture, error) {
	if err := c.throttle(ctx); err != nil {
		return RawCapture{Endpoint: endpoint}, fmt.Errorf("%w: %v", ErrConnectorUnavailable, err)
	}
	u := origin + endpoint
	reqAt := c.now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RawCapture{Endpoint: endpoint, URL: u, RequestedAt: reqAt}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	req.Header.Set("Accept", "application/json, application/xml, text/xml")
	req.Header.Set("User-Agent", c.userAgent)
	res, err := c.http.Do(req)
	doneAt := c.now().UTC()
	if err != nil {
		return RawCapture{Endpoint: endpoint, URL: u, RequestedAt: reqAt, CompletedAt: doneAt}, fmt.Errorf("%w: %v", ErrConnectorUnavailable, err)
	}
	defer res.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	cap := RawCapture{
		Endpoint:    endpoint,
		URL:         u,
		RequestedAt: reqAt,
		CompletedAt: doneAt,
		HTTPStatus:  res.StatusCode,
		BodySHA256:  workerplan.Digest(body),
		Body:        body,
	}
	if readErr != nil {
		return cap, ErrConnectorUnavailable
	}
	if int64(len(body)) > maxBytes {
		return cap, fmt.Errorf("%w: %w: response exceeds %d bytes", ErrConnectorUnavailable, ErrPermanent, maxBytes)
	}
	if res.StatusCode != http.StatusOK {
		return cap, classifyHTTPError(res.StatusCode, body)
	}
	return cap, nil
}

func classifyHTTPError(status int, body []byte) error {
	var wire struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &wire)
	code := strings.ToLower(wire.Message)
	kind := ErrConnectorUnavailable
	if status == http.StatusNotFound || strings.Contains(code, "not found") {
		kind = ErrFilingUnavailable
	}
	if status >= 400 && status < 500 && status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return fmt.Errorf("%w: %w: http %d", kind, ErrPermanent, status)
	}
	return fmt.Errorf("%w: http %d", kind, status)
}

func parseDate(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.DateOnly, s)
}

// GetSubmissions reads one CIK's recent filings index from the EDGAR
// submissions API and verifies the returned CIK matches the request.
func (c *Client) GetSubmissions(ctx context.Context, cik string) (SubmissionsResult, error) {
	normalized, ok := NormalizeCIK(cik)
	if !ok {
		return SubmissionsResult{}, ErrInvalidInput
	}
	endpoint := "/submissions/CIK" + normalized + ".json"
	cap, err := c.get(ctx, c.submissionsOrigin, endpoint, MaxSubmissionsBytes)
	if err != nil {
		return SubmissionsResult{Capture: cap}, err
	}
	var wire struct {
		CIK     string   `json:"cik"`
		Name    string   `json:"name"`
		Tickers []string `json:"tickers"`
		Filings struct {
			Recent struct {
				AccessionNumber    []string `json:"accessionNumber"`
				Form               []string `json:"form"`
				FilingDate         []string `json:"filingDate"`
				ReportDate         []string `json:"reportDate"`
				AcceptanceDateTime []string `json:"acceptanceDateTime"`
				PrimaryDocument    []string `json:"primaryDocument"`
			} `json:"recent"`
		} `json:"filings"`
	}
	if err := json.Unmarshal(cap.Body, &wire); err != nil {
		return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
	}
	gotCIK, ok := NormalizeCIK(wire.CIK)
	if !ok {
		return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
	}
	if gotCIK != normalized {
		return SubmissionsResult{Capture: cap}, fmt.Errorf("%w: expected CIK %s got %s", ErrIdentityMismatch, normalized, gotCIK)
	}
	r := wire.Filings.Recent
	n := len(r.AccessionNumber)
	if len(r.Form) != n || len(r.FilingDate) != n || len(r.ReportDate) != n || len(r.AcceptanceDateTime) != n || len(r.PrimaryDocument) != n {
		return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
	}
	filings := make([]FilingEntry, 0, n)
	for i := range n {
		if !accessionPattern.MatchString(r.AccessionNumber[i]) {
			return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
		}
		fd, err := parseDate(r.FilingDate[i])
		if err != nil {
			return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
		}
		rd, err := parseDate(r.ReportDate[i])
		if err != nil {
			return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
		}
		var acc time.Time
		if r.AcceptanceDateTime[i] != "" {
			acc, err = time.Parse(time.RFC3339, r.AcceptanceDateTime[i])
			if err != nil {
				return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
			}
		}
		filings = append(filings, FilingEntry{
			Accession:          r.AccessionNumber[i],
			Form:               r.Form[i],
			FilingDate:         fd,
			ReportDate:         rd,
			AcceptanceDateTime: acc.UTC(),
			PrimaryDocument:    r.PrimaryDocument[i],
		})
	}
	tickers := make([]string, 0, len(wire.Tickers))
	for _, t := range wire.Tickers {
		t = strings.ToUpper(strings.TrimSpace(t))
		if !tickerPattern.MatchString(t) {
			return SubmissionsResult{Capture: cap}, ErrConnectorUnavailable
		}
		tickers = append(tickers, t)
	}
	return SubmissionsResult{
		Submissions: Submissions{CIK: normalized, Name: wire.Name, Tickers: tickers, Filings: filings},
		Capture:     cap,
	}, nil
}

// DocumentPath builds the Archives path for one filing document. EDGAR's
// submissions index sometimes names the XSL-rendered view
// (xslF345X06/form4.xml); the XML source is its sibling, so a leading xsl*
// segment is stripped.
func DocumentPath(cik, accession, primaryDocument string) (string, error) {
	normalized, ok := NormalizeCIK(cik)
	if !ok || !accessionPattern.MatchString(accession) {
		return "", ErrInvalidInput
	}
	doc := strings.TrimSpace(primaryDocument)
	if doc == "" || strings.Contains(doc, "..") || strings.Contains(doc, "\\") || strings.HasPrefix(doc, "/") {
		return "", ErrInvalidInput
	}
	parts := strings.Split(doc, "/")
	if len(parts) == 2 && strings.HasPrefix(parts[0], "xsl") {
		parts = parts[1:]
	}
	if len(parts) != 1 || parts[0] == "" || strings.ContainsAny(parts[0], "?#") {
		return "", ErrInvalidInput
	}
	return "/Archives/edgar/data/" + cikPathSegment(normalized) + "/" + strings.ReplaceAll(accession, "-", "") + "/" + parts[0], nil
}

// GetDocument fetches one filing's primary document from EDGAR Archives.
func (c *Client) GetDocument(ctx context.Context, cik, accession, primaryDocument string) (DocumentResult, error) {
	path, err := DocumentPath(cik, accession, primaryDocument)
	if err != nil {
		return DocumentResult{}, err
	}
	cap, err := c.get(ctx, c.archivesOrigin, path, MaxDocumentBytes)
	if err != nil {
		return DocumentResult{Capture: cap}, err
	}
	return DocumentResult{Body: cap.Body, Capture: cap}, nil
}

// FilingIndexFiles lists the file names in one filing's EDGAR Archives
// directory (13F information tables are sibling files of the primary
// document, so the index is how they are found).
func (c *Client) FilingIndexFiles(ctx context.Context, cik, accession string) ([]string, RawCapture, error) {
	normalized, ok := NormalizeCIK(cik)
	if !ok || !accessionPattern.MatchString(accession) {
		return nil, RawCapture{}, ErrInvalidInput
	}
	endpoint := "/Archives/edgar/data/" + cikPathSegment(normalized) + "/" + strings.ReplaceAll(accession, "-", "") + "/index.json"
	cap, err := c.get(ctx, c.archivesOrigin, endpoint, MaxDocumentBytes)
	if err != nil {
		return nil, cap, err
	}
	var wire struct {
		Directory struct {
			Item []struct {
				Name string `json:"name"`
			} `json:"item"`
		} `json:"directory"`
	}
	if err := json.Unmarshal(cap.Body, &wire); err != nil || wire.Directory.Item == nil {
		return nil, cap, fmt.Errorf("%w: %w: unreadable filing index", ErrConnectorUnavailable, ErrPermanent)
	}
	names := make([]string, 0, len(wire.Directory.Item))
	for _, item := range wire.Directory.Item {
		if item.Name != "" && !strings.Contains(item.Name, "/") {
			names = append(names, item.Name)
		}
	}
	return names, cap, nil
}

type tickerEntry struct {
	CIK    int    `json:"cik_str"`
	Ticker string `json:"ticker"`
	Title  string `json:"title"`
}

func (c *Client) fetchTickers(ctx context.Context) (map[string]tickerEntry, RawCapture, error) {
	cap, err := c.get(ctx, c.archivesOrigin, "/files/company_tickers.json", MaxTickersBytes)
	if err != nil {
		return nil, cap, err
	}
	var wire map[string]tickerEntry
	if err := json.Unmarshal(cap.Body, &wire); err != nil {
		return nil, cap, ErrConnectorUnavailable
	}
	return wire, cap, nil
}

// TickerDirectory maps normalized issuer names to tickers from EDGAR's
// tickers directory, keeping only names that map to exactly one ticker
// (multi-class issuers such as Alphabet GOOG/GOOGL are ambiguous by name
// alone and are excluded).
func (c *Client) TickerDirectory(ctx context.Context) (map[string]string, RawCapture, error) {
	wire, cap, err := c.fetchTickers(ctx)
	if err != nil {
		return nil, cap, err
	}
	out := map[string]string{}
	ambiguous := map[string]bool{}
	for _, entry := range wire {
		ticker := strings.ToUpper(strings.TrimSpace(entry.Ticker))
		if !tickerPattern.MatchString(ticker) {
			continue
		}
		name := NormalizeIssuerName(entry.Title)
		if name == "" || ambiguous[name] {
			continue
		}
		if existing, ok := out[name]; ok && existing != ticker {
			delete(out, name)
			ambiguous[name] = true
			continue
		}
		out[name] = ticker
	}
	return out, cap, nil
}

// LookupTicker resolves one exchange ticker to its CIK and company name via
// EDGAR's public company_tickers.json index.
func (c *Client) LookupTicker(ctx context.Context, symbol string) (TickerResolution, RawCapture, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if !tickerPattern.MatchString(symbol) {
		return TickerResolution{}, RawCapture{}, ErrInvalidInput
	}
	wire, cap, err := c.fetchTickers(ctx)
	if err != nil {
		return TickerResolution{}, cap, err
	}
	for _, entry := range wire {
		if strings.EqualFold(entry.Ticker, symbol) {
			cik, ok := NormalizeCIK(strconv.Itoa(entry.CIK))
			if !ok {
				return TickerResolution{}, cap, ErrConnectorUnavailable
			}
			return TickerResolution{Symbol: symbol, CIK: cik, Name: entry.Title}, cap, nil
		}
	}
	return TickerResolution{}, cap, fmt.Errorf("%w: ticker %s not found", ErrFilingUnavailable, symbol)
}
