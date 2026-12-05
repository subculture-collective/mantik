package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// TiingoBase is Tiingo's REST API.
const TiingoBase = "https://api.tiingo.com"

// TiingoFloor is the earliest start the Tiingo backfill accepts. Hypothesis
// 3's widest neighbour looks back to 2006-12-29; the owner chose Tiingo for
// the whole window from 2006 (#160). Alpaca's own floor stays at 2016.
var TiingoFloor = time.Date(2006, 1, 1, 0, 0, 0, 0, time.UTC)

var (
	ErrTiingo   = errors.New("Tiingo fetch refused")
	tiingoToken = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
	// tiingoDay is how Tiingo dates its end-of-day rows: midnight UTC.
	tiingoDay = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})T00:00:00(\.000)?Z$`)
)

// ReadTiingoToken reads an API token from a private regular file (no group or
// other permissions). Errors never include the file's content.
func ReadTiingoToken(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 256 {
		return "", errors.New("Tiingo token file must be a private regular file (mode 0600)")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("Tiingo token file is unreadable")
	}
	token := strings.TrimSpace(string(raw))
	if !tiingoToken.MatchString(token) {
		return "", errors.New("Tiingo token file does not hold one token")
	}
	return token, nil
}

// Tiingo fetches end-of-day prices, GET only. The token is sent in the
// Authorization header and never appears in a URL, error or receipt. Base and
// Client may be replaced in tests; Now stamps the receipt.
type Tiingo struct {
	Token  string
	Base   string
	Client *http.Client
	Now    func() time.Time
}

// Daily downloads one ticker's rows from start to end inclusive and returns
// the exact response.
func (t Tiingo) Daily(ctx context.Context, ticker, start, end string) (storage.TiingoResponse, error) {
	if !tiingoToken.MatchString(t.Token) {
		return storage.TiingoResponse{}, fmt.Errorf("%w: no valid token", ErrTiingo)
	}
	base, client, now := t.Base, t.Client, t.Now
	if base == "" {
		base = TiingoBase
	}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	if now == nil {
		now = time.Now
	}
	target := base + "/tiingo/daily/" + url.PathEscape(strings.ToLower(ticker)) + "/prices?" + url.Values{"startDate": {start}, "endDate": {end}, "format": {"json"}, "resampleFreq": {"daily"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return storage.TiingoResponse{}, err
	}
	req.Header.Set("Authorization", "Token "+t.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		// The URL carries no token, so the transport error is safe to return.
		return storage.TiingoResponse{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, storage.MaxTiingoResponseBytes+1))
	if err != nil {
		return storage.TiingoResponse{}, err
	}
	received := now().UTC()
	if res.StatusCode != http.StatusOK {
		return storage.TiingoResponse{}, fmt.Errorf("%w: HTTP %d", ErrTiingo, res.StatusCode)
	}
	if len(body) > storage.MaxTiingoResponseBytes {
		return storage.TiingoResponse{}, fmt.Errorf("%w: response exceeds %d bytes", ErrTiingo, storage.MaxTiingoResponseBytes)
	}
	return storage.TiingoResponse{Ticker: ticker, RequestURL: target, ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}, nil
}

// ParseTiingoDaily reads a JSON price response: an array of rows, each dated
// at midnight UTC, in increasing order and inside [start, end]. Only the raw
// fields are read; adjusted fields are ignored. Numbers are kept as exact
// decimal text. Errors name dates, never values.
func ParseTiingoDaily(asset BackfillAsset, start, end string, body []byte) ([]storage.TiingoDaily, error) {
	var raw []struct {
		Date        string      `json:"date"`
		Open        json.Number `json:"open"`
		High        json.Number `json:"high"`
		Low         json.Number `json:"low"`
		Close       json.Number `json:"close"`
		Volume      json.Number `json:"volume"`
		DivCash     json.Number `json:"divCash"`
		SplitFactor json.Number `json:"splitFactor"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: response is not a price array", ErrTiingo)
	}
	out := make([]storage.TiingoDaily, 0, len(raw))
	previous := ""
	for i, r := range raw {
		m := tiingoDay.FindStringSubmatch(r.Date)
		if m == nil || m[1] <= previous || m[1] < start || m[1] > end {
			return nil, fmt.Errorf("%w: row %d is not an ordered date in range", ErrTiingo, i)
		}
		previous = m[1]
		row := storage.TiingoDaily{AssetID: asset.AssetID, Symbol: asset.Symbol, Date: m[1]}
		ok := true
		for _, f := range []struct {
			dst *string
			src json.Number
		}{{&row.Open, r.Open}, {&row.High, r.High}, {&row.Low, r.Low}, {&row.Close, r.Close}, {&row.DivCash, r.DivCash}, {&row.SplitFactor, r.SplitFactor}} {
			var valid bool
			*f.dst, valid = exactDecimal(f.src)
			ok = ok && valid
		}
		volume, valid := exactDecimal(r.Volume)
		v, ok2 := new(big.Int).SetString(volume, 10)
		if !ok || !valid || !ok2 || !v.IsInt64() {
			return nil, fmt.Errorf("%w: %s %s has an invalid field", ErrTiingo, asset.Symbol, m[1])
		}
		row.Volume = v.Int64()
		out = append(out, row)
	}
	return out, nil
}

// exactDecimal renders a JSON number as plain decimal text with at most 12
// fractional digits, refusing anything it cannot represent exactly.
func exactDecimal(n json.Number) (string, bool) {
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || r.Sign() < 0 {
		return "", false
	}
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)))
	if !scaled.IsInt() {
		return "", false
	}
	s := r.FloatString(12)
	s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	return s, true
}

// ValidateTiingoBackfill checks a Tiingo job before any network or database
// access: start from TiingoFloor and an exclusive end no later than the
// current New York date, so every requested session has closed.
func ValidateTiingoBackfill(assets []BackfillAsset, start, end time.Time) error {
	ny := time.Now().In(newYork)
	today := time.Date(ny.Year(), ny.Month(), ny.Day(), 0, 0, 0, 0, time.UTC)
	if len(assets) < 1 || len(assets) > 100 || start.Before(TiingoFloor) || !end.After(start) || end.After(today) {
		return errors.New("Tiingo backfill requires 1–100 assets, start since 2006-01-01, and an exclusive end no later than today in New York")
	}
	return validAssets(assets)
}

// TiingoFetch returns one ticker's response for an inclusive date range.
type TiingoFetch func(context.Context, string, string, string) (storage.TiingoResponse, error)

// BackfillTiingo fetches each asset's whole range in one request (Tiingo's
// free tier allows 50 an hour), retains the response and its rows, and
// reports counts and dates only: Tiingo's terms forbid sharing its values.
// End is exclusive. A repeated run with an identical response writes nothing.
func BackfillTiingo(ctx context.Context, store storage.TiingoStore, fetch TiingoFetch, assets []BackfillAsset, start, end time.Time, progress io.Writer) error {
	if err := ValidateTiingoBackfill(assets, start, end); err != nil {
		return err
	}
	assets = slices.Clone(assets)
	slices.SortFunc(assets, func(a, b BackfillAsset) int { return strings.Compare(a.Symbol, b.Symbol) })
	from, to := start.Format(time.DateOnly), end.AddDate(0, 0, -1).Format(time.DateOnly)
	for _, asset := range assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		resp, err := fetch(ctx, asset.Symbol, from, to)
		if err != nil {
			return fmt.Errorf("%s: %w", asset.Symbol, err)
		}
		rows, err := ParseTiingoDaily(asset, from, to, resp.Body)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return fmt.Errorf("%w: %s has no rows in range", ErrTiingo, asset.Symbol)
		}
		receipt, err := store.RetainTiingoDaily(ctx, resp, rows)
		if err != nil {
			return err
		}
		single, dividends, splits := 0, 0, 0
		for _, r := range rows {
			if r.Date < storage.TiingoSecondSourceFrom {
				single++
			}
			if r.DivCash != "0" {
				dividends++
			}
			if r.SplitFactor != "1" {
				splits++
			}
		}
		if _, err := fmt.Fprintf(progress, "symbol=%s rows=%d first=%s last=%s single_source=%d dividends=%d splits=%d inserted=%d corrected=%d unchanged=%d duplicate=%t response_sha256=%s\n",
			asset.Symbol, len(rows), rows[0].Date, rows[len(rows)-1].Date, single, dividends, splits, receipt.Inserted, receipt.Corrected, receipt.Unchanged, receipt.Duplicate, receipt.ResponseSHA256); err != nil {
			return err
		}
	}
	return nil
}

// TiingoBars returns retained Tiingo rows as raw daily bars for the gate. The
// receipt time is the bar's publication, observation and availability clock;
// TiingoEODDaily2015NY then moves it to 20:15 New York on the session date.
// Tiingo gives no VWAP or trade count, so both are 0.
func TiingoBars(rows []storage.TiingoDaily) []storage.DailyBar {
	out := make([]storage.DailyBar, 0, len(rows))
	for _, r := range rows {
		out = append(out, storage.DailyBar{AssetID: r.AssetID, Symbol: r.Symbol, Date: r.Date, Open: r.Open, High: r.High, Low: r.Low, Close: r.Close, VWAP: "0", Volume: r.Volume,
			PublishedAt: r.ReceivedAt, ObservedAt: r.ReceivedAt, AvailableAt: r.ReceivedAt, Revision: r.Revision})
	}
	return out
}

// TiingoActions returns the cash dividend and split carried on each row, on
// the row's date as ex-date, known from the row's receipt. A split of factor f
// is From 1, To f, exactly as Tiingo states it. Dividends carry no pay date:
// Tiingo's price rows have none, so the gate assigns one by rule.
func TiingoActions(rows []storage.TiingoDaily) []CorporateAction {
	out := []CorporateAction{}
	for _, r := range rows {
		id := "tiingo:" + r.AssetID + ":" + r.Date
		if r.DivCash != "0" {
			out = append(out, CorporateAction{SourceID: id + ":dividend", Kind: "cash_dividend", ExDate: r.Date, Amount: r.DivCash, KnownAt: r.ReceivedAt})
		}
		if r.SplitFactor != "1" {
			out = append(out, CorporateAction{SourceID: id + ":split", Kind: "split", ExDate: r.Date, From: "1", To: r.SplitFactor, KnownAt: r.ReceivedAt})
		}
	}
	return out
}
