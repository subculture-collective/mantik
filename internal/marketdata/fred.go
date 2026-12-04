package marketdata

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FREDBase is FRED's public website. Its graph CSV download needs no API key.
const FREDBase = "https://fred.stlouisfed.org"

// FREDSeries lists the series with a reviewed availability rule.
var FREDSeries = map[string]string{"DTB3": FREDDTB3SecondWeekday}

var ErrFRED = errors.New("FRED fetch refused")

// FRED fetches one series as the keyless graph CSV, GET only. Base and Client
// may be replaced in tests; Now stamps the receipt.
type FRED struct {
	Base   string
	Client *http.Client
	Now    func() time.Time
}

// Fetch downloads the series from start to end inclusive and returns the
// exact response and the rates parsed from it. It sends no credentials.
func (f FRED) Fetch(ctx context.Context, series, start, end string) (storage.CashRateResponse, []storage.CashRate, error) {
	if _, ok := FREDSeries[series]; !ok {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: series %q has no reviewed rule", ErrFRED, series)
	}
	from, e1 := time.Parse(time.DateOnly, start)
	to, e2 := time.Parse(time.DateOnly, end)
	if e1 != nil || e2 != nil || to.Before(from) {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: dates must be YYYY-MM-DD with start before end", ErrFRED)
	}
	base, client, now := f.Base, f.Client, f.Now
	if base == "" {
		base = FREDBase
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	if now == nil {
		now = time.Now
	}
	target := base + "/graph/fredgraph.csv?" + url.Values{"id": {series}, "cosd": {start}, "coed": {end}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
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
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: HTTP %d", ErrFRED, res.StatusCode)
	}
	if len(body) > storage.MaxCashRateResponseBytes {
		return storage.CashRateResponse{}, nil, fmt.Errorf("%w: response exceeds %d bytes", ErrFRED, storage.MaxCashRateResponseBytes)
	}
	rates, err := ParseFREDCSV(series, start, end, body)
	if err != nil {
		return storage.CashRateResponse{}, nil, err
	}
	return storage.CashRateResponse{Series: series, RequestURL: target, ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}, rates, nil
}

// ParseFREDCSV reads a graph CSV: the header observation_date,<series>, then
// one row per date in increasing order. An empty or "." value is a date with
// no observation, such as a holiday, and is skipped. Every row must lie in the
// requested range, and at least one must carry a rate.
func ParseFREDCSV(series, start, end string, body []byte) ([]storage.CashRate, error) {
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFRED, err)
	}
	if len(rows) < 2 || len(rows[0]) != 2 || rows[0][0] != "observation_date" || rows[0][1] != series {
		return nil, fmt.Errorf("%w: unexpected CSV header", ErrFRED)
	}
	out := []storage.CashRate{}
	previous := ""
	for _, row := range rows[1:] {
		date, value := row[0], row[1]
		if _, err := time.Parse(time.DateOnly, date); err != nil || date <= previous || date < start || date > end {
			return nil, fmt.Errorf("%w: row %q is not an ordered date in range", ErrFRED, date)
		}
		previous = date
		if value == "" || value == "." {
			continue
		}
		percent, ok := storage.CanonicalCashRate(value)
		if !ok {
			return nil, fmt.Errorf("%w: %s value %q", ErrFRED, date, value)
		}
		out = append(out, storage.CashRate{Series: series, Date: date, Percent: percent})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no rates in range", ErrFRED)
	}
	return out, nil
}

// RetainFRED fetches one range and retains the response with its rates.
func RetainFRED(ctx context.Context, store storage.CashRateStore, f FRED, series, start, end string) (storage.CashRateReceipt, error) {
	res, rates, err := f.Fetch(ctx, series, start, end)
	if err != nil {
		return storage.CashRateReceipt{}, err
	}
	return store.RetainCashRates(ctx, res, rates)
}

// ReadCashRates reads a retained series as of a fixed clock and applies its
// reviewed rule.
func ReadCashRates(ctx context.Context, store interface {
	CashRatesAsOf(context.Context, string, time.Time) ([]storage.CashRate, error)
}, series string, asOf time.Time) (CashRates, int, error) {
	rule, ok := FREDSeries[series]
	if !ok {
		return CashRates{}, 0, fmt.Errorf("%w: series %q has no reviewed rule", ErrCashRate, series)
	}
	retained, err := store.CashRatesAsOf(ctx, series, asOf)
	if err != nil {
		return CashRates{}, 0, err
	}
	return ApplyCashRateRule(rule, series, retained)
}
