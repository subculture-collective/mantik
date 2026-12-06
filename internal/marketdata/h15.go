package marketdata

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// BoardBase is the Federal Reserve Board's website. Its release files need no
// key.
const BoardBase = "https://www.federalreserve.gov"

// H15XMLPath is the H.15 release's XML file, linked from the release page: a
// ZIP holding every H.15 series with its whole history, overwritten with each
// release. It is the Board's lasting machine-readable route. The Data Download
// Program retired single-series packages on 2026-11-12, and its URLs stop
// working on 2027-03-31.
const H15XMLPath = "/releases/h15/data/FRB_h15_xml.zip"

// H15DataMember is the ZIP member holding the observations. The other members
// are schemas and code lists.
const H15DataMember = "H15_data.xml"

// H15TB3 is the Board's identifier for the H.15 3-month Treasury bill
// secondary-market rate, discount basis, business-day frequency. The Board's
// DDP-FRED crosswalk maps it to FRED's DTB3.
const H15TB3 = "RIFSGFSM03_N.B"

// BoardUserAgent names Mantik's requests without naming a person. It keeps
// Go's prefix, as the Kalshi client does.
const BoardUserAgent = "Go-http-client/1.1 mantik-research/0.1"

// maxH15XML bounds the uncompressed data member. It was 70,949,593 bytes on
// 2026-12-04.
const maxH15XML = 512 << 20

// h15Key is the series key the H.15 structure file defines: frequency 9 is
// business day, instrument TB is Treasury bills (secondary market), maturity
// M3 is 3-month.
type h15Key struct{ Freq, Instrument, Maturity string }

// BoardSeries lists the Board series a backfill may fetch, each with the key
// its file must carry. Each also needs a rule in CashSeriesRules.
var BoardSeries = map[string]h15Key{H15TB3: {Freq: "9", Instrument: "TB", Maturity: "M3"}}

var ErrBoard = errors.New("H.15 fetch refused")

// Board fetches one H.15 series from the release's XML file, GET only, with no
// credentials. Base and Client may be replaced in tests; Now stamps the
// receipt.
type Board struct {
	Base   string
	Client *http.Client
	Now    func() time.Time
}

// Fetch downloads the H.15 release file once and returns the exact response
// and every rate of the series in it.
func (b Board) Fetch(ctx context.Context, series string) (storage.CashRateResponse, []storage.CashRate, error) {
	if _, ok := BoardSeries[series]; !ok {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: series %q is not a reviewed Board series", ErrBoard, series)
	}
	base, client, now := b.Base, b.Client, b.Now
	if base == "" {
		base = BoardBase
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	if now == nil {
		now = time.Now
	}
	target := base + H15XMLPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
	req.Header.Set("User-Agent", BoardUserAgent)
	res, err := client.Do(req)
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, storage.MaxCashRateResponseBytes+1))
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
	received := now().UTC()
	if res.StatusCode != http.StatusOK {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: HTTP %d", ErrBoard, res.StatusCode)
	}
	if len(body) > storage.MaxCashRateResponseBytes {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: response exceeds %d bytes", ErrBoard, storage.MaxCashRateResponseBytes)
	}
	rates, err := ParseH15XML(series, body)
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
	return storage.CashRateResponse{Series: series, RequestURL: target, ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}, rates, nil
}

// ParseH15XML reads one series from an H.15 release ZIP. The ZIP must hold
// one H15_data.xml: an SDMX compact message whose Series elements carry
// SERIES_NAME and whose Obs elements carry TIME_PERIOD, OBS_VALUE and
// OBS_STATUS. The series must appear once, with its expected key and a unit
// multiplier of 1, and its dates must increase. Status A is a rate. ND (no
// data) and NA (not available) mark a date with no observation, such as a
// holiday, and are skipped. Any other status, or a rate that is not a plain
// percent, refuses the whole file, as does a series with no rate.
func ParseH15XML(series string, body []byte) ([]storage.CashRate, error) {
	key, ok := BoardSeries[series]
	if !ok {
		return nil, fmt.Errorf("%w: series %q is not a reviewed Board series", ErrBoard, series)
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoard, err)
	}
	var data *zip.File
	for _, f := range z.File {
		if f.Name == H15DataMember {
			if data != nil {
				return nil, fmt.Errorf("%w: %s appears twice", ErrBoard, H15DataMember)
			}
			data = f
		}
	}
	if data == nil {
		return nil, fmt.Errorf("%w: no %s", ErrBoard, H15DataMember)
	}
	if data.UncompressedSize64 > maxH15XML {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrBoard, H15DataMember, maxH15XML)
	}
	r, err := data.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoard, err)
	}
	defer r.Close()
	return parseH15Series(series, key, r)
}

// parseH15Series reads the whole message, so the ZIP checks the member's
// length and checksum, and returns the named series' rates.
func parseH15Series(series string, key h15Key, r io.Reader) ([]storage.CashRate, error) {
	d := xml.NewDecoder(r)
	out := []storage.CashRate{}
	depth, seriesDepth, found, previous := 0, 0, false, ""
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBoard, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case depth == 1:
				if t.Name.Local != "MessageGroup" {
					return nil, fmt.Errorf("%w: root element %q", ErrBoard, t.Name.Local)
				}
			case t.Name.Local == "Series" && h15Attr(t, "SERIES_NAME") == series:
				if found {
					return nil, fmt.Errorf("%w: %s appears twice", ErrBoard, series)
				}
				got := h15Key{Freq: h15Attr(t, "FREQ"), Instrument: h15Attr(t, "INSTRUMENT"), Maturity: h15Attr(t, "MATURITY")}
				if got != key || h15Attr(t, "UNIT_MULT") != "1" {
					return nil, fmt.Errorf("%w: %s key %+v unit multiplier %q", ErrBoard, series, got, h15Attr(t, "UNIT_MULT"))
				}
				found, seriesDepth = true, depth
			case seriesDepth > 0 && t.Name.Local == "Obs":
				if depth != seriesDepth+1 {
					return nil, fmt.Errorf("%w: %s observation is not a child of its series", ErrBoard, series)
				}
				date, value, status := h15Attr(t, "TIME_PERIOD"), h15Attr(t, "OBS_VALUE"), h15Attr(t, "OBS_STATUS")
				if _, err := time.Parse(time.DateOnly, date); err != nil || date <= previous {
					return nil, fmt.Errorf("%w: %s observation %q is not an ordered date", ErrBoard, series, date)
				}
				previous = date
				switch status {
				case "ND", "NA":
					continue
				case "A":
				default:
					return nil, fmt.Errorf("%w: %s %s status %q", ErrBoard, series, date, status)
				}
				percent, ok := storage.CanonicalCashRate(value)
				if !ok {
					return nil, fmt.Errorf("%w: %s %s value %q", ErrBoard, series, date, value)
				}
				out = append(out, storage.CashRate{Series: series, Date: date, Percent: percent})
			}
		case xml.EndElement:
			if depth == seriesDepth {
				seriesDepth = 0
			}
			depth--
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: no series %s", ErrBoard, series)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s has no rates", ErrBoard, series)
	}
	return out, nil
}

func h15Attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// RetainBoard fetches the H.15 release once and retains the response with
// every rate of the series in it. Retaining the whole series keeps a repeated
// body a true duplicate: the store writes nothing for a body it already holds.
func RetainBoard(ctx context.Context, store storage.CashRateStore, b Board, series string) (storage.CashRateReceipt, error) {
	res, rates, err := b.Fetch(ctx, series)
	if err != nil {
		return storage.CashRateReceipt{}, err
	}
	return store.RetainCashRates(ctx, res, rates)
}
