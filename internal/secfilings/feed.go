package secfilings

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxFeedBytes bounds one page of EDGAR's current-filings Atom feed. A full
// 100-entry page is about 60 KB.
const MaxFeedBytes = 2 << 20

// MaxFeedPageSize is the largest page EDGAR's latest-filings search offers.
const MaxFeedPageSize = 100

// CurrentFiling is one filing in EDGAR's current-filings feed. The feed lists
// a filing once for each filer (the issuer and each reporting owner of an
// ownership report); CurrentFilings merges those entries by accession.
type CurrentFiling struct {
	Accession string
	Form      string
	// FilerCIK is a filer whose Archives directory holds the filing,
	// preferring the issuer.
	FilerCIK string
	// AcceptedAt is the feed entry's updated time: when EDGAR accepted
	// the filing and made it public.
	AcceptedAt time.Time
}

type feedWire struct {
	XMLName xml.Name `xml:"feed"`
	Entries []struct {
		Title string `xml:"title"`
		Link  struct {
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Updated  string `xml:"updated"`
		Category struct {
			Term string `xml:"term,attr"`
		} `xml:"category"`
		ID string `xml:"id"`
	} `xml:"entry"`
}

// ParseCurrentFilings reads one page of EDGAR's current-filings Atom feed
// (browse-edgar?action=getcurrent&output=atom). EDGAR does not publish the
// entry format, so the accession comes from the entry id
// ("urn:tag:sec.gov,2008:accession-number=…"), the form from the category
// term and the filer from the link path. An entry missing any of them, or a
// page that is not an Atom feed, fails the page instead of being skipped,
// so a changed format shows up as a failed poll rather than as silence.
// Filings come back in feed order (newest first) with one entry each.
func ParseCurrentFilings(body []byte) ([]CurrentFiling, int, error) {
	var wire feedWire
	decoder := xml.NewDecoder(bytes.NewReader(body))
	decoder.CharsetReader = latin1Reader
	if err := decoder.Decode(&wire); err != nil {
		return nil, 0, fmt.Errorf("%w: unreadable current-filings feed", ErrConnectorUnavailable)
	}
	var out []CurrentFiling
	index := map[string]int{}
	for _, e := range wire.Entries {
		accession := ""
		if _, after, ok := strings.Cut(e.ID, "accession-number="); ok {
			accession = strings.TrimSpace(after)
		}
		form := strings.ToUpper(strings.TrimSpace(e.Category.Term))
		cik, cikOK := feedFilerCIK(e.Link.Href)
		accepted, err := time.Parse(time.RFC3339, strings.TrimSpace(e.Updated))
		if !accessionPattern.MatchString(accession) || form == "" || len(form) > 32 || !cikOK || err != nil {
			return nil, 0, fmt.Errorf("%w: current-filings entry lacks accession, form, filer or time", ErrConnectorUnavailable)
		}
		issuer := strings.HasSuffix(strings.TrimSpace(e.Title), "(Issuer)")
		if i, seen := index[accession]; seen {
			if issuer {
				out[i].FilerCIK = cik
			}
			continue
		}
		index[accession] = len(out)
		out = append(out, CurrentFiling{Accession: accession, Form: form, FilerCIK: cik, AcceptedAt: accepted.UTC()})
	}
	return out, len(wire.Entries), nil
}

// latin1Reader decodes the ISO-8859-1 the feed declares. Each Latin-1 byte
// is the Unicode code point of the same value.
func latin1Reader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "iso-8859-1", "latin1", "us-ascii":
	default:
		return nil, fmt.Errorf("unsupported feed charset %q", charset)
	}
	raw, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	for _, b := range raw {
		out.WriteRune(rune(b))
	}
	return strings.NewReader(out.String()), nil
}

// feedFilerCIK reads the CIK from an Archives link such as
// https://www.sec.gov/Archives/edgar/data/320193/000032019326000001/…-index.htm.
func feedFilerCIK(href string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return "", false
	}
	rest, ok := strings.CutPrefix(u.Path, "/Archives/edgar/data/")
	if !ok {
		return "", false
	}
	cik, _, _ := strings.Cut(rest, "/")
	return NormalizeCIK(cik)
}

// CurrentFilingsPath is the feed request for one form type. owner=only keeps
// the feed to ownership reports (Forms 3, 4 and 5), since EDGAR matches the
// type as a prefix and "4" alone would also list 424B prospectuses.
func CurrentFilingsPath(form string, start, count int) (string, error) {
	if form == "" || len(form) > 16 || strings.ContainsAny(form, "&?#= /") || start < 0 || start > 10000 || count < 1 || count > MaxFeedPageSize {
		return "", ErrInvalidInput
	}
	q := url.Values{}
	q.Set("action", "getcurrent")
	q.Set("type", form)
	q.Set("owner", "only")
	q.Set("start", strconv.Itoa(start))
	q.Set("count", strconv.Itoa(count))
	q.Set("output", "atom")
	return "/cgi-bin/browse-edgar?" + q.Encode(), nil
}

// CurrentFilings reads one page of EDGAR's current-filings feed for one
// ownership form type. It also returns the number of raw entries on the
// page, so a caller can tell a full page from the last one.
func (c *Client) CurrentFilings(ctx context.Context, form string, start, count int) ([]CurrentFiling, int, RawCapture, error) {
	path, err := CurrentFilingsPath(form, start, count)
	if err != nil {
		return nil, 0, RawCapture{}, err
	}
	cap, err := c.get(ctx, c.archivesOrigin, path, MaxFeedBytes)
	if err != nil {
		return nil, 0, cap, err
	}
	filings, entries, err := ParseCurrentFilings(cap.Body)
	return filings, entries, cap, err
}

// IssuerTickers maps each CIK in EDGAR's tickers directory to its tickers,
// sorted. A CIK with more than one ticker (share classes) is ambiguous for a
// filing that names only the issuer.
func (c *Client) IssuerTickers(ctx context.Context) (map[string][]string, RawCapture, error) {
	wire, cap, err := c.fetchTickers(ctx)
	if err != nil {
		return nil, cap, err
	}
	out := map[string][]string{}
	for _, entry := range wire {
		ticker := strings.ToUpper(strings.TrimSpace(entry.Ticker))
		cik, ok := NormalizeCIK(strconv.Itoa(entry.CIK))
		if !ok || !tickerPattern.MatchString(ticker) || slices.Contains(out[cik], ticker) {
			continue
		}
		out[cik] = append(out[cik], ticker)
	}
	for cik := range out {
		slices.Sort(out[cik])
	}
	return out, cap, nil
}
