package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// TiingoCrossCheck is the declared agreement rule between Tiingo rows and a
// second source (#160): raw closes agree when they differ by at most
// CloseTolerance dollars, and cash dividends when they share an ex-date and
// their amounts differ by at most DividendTolerance dollars. Every other
// comparison is a disagreement and is retained with both values.
const (
	TiingoCrossCheck  = "tiingo-cross-check-v1"
	CloseTolerance    = "0.01"
	DividendTolerance = "0.0005"
)

// Disagreement is one retained difference between Tiingo and a second
// source. It carries source values, so it is private: never print, commit or
// share it.
type Disagreement struct {
	Kind   string `json:"kind"`
	Date   string `json:"date"`
	Tiingo string `json:"tiingo,omitempty"`
	Second string `json:"second,omitempty"`
}

// CrossCheck counts one asset's comparison with a second source over the
// calendar sessions from From to To. Disagreements holds every disagreement.
type CrossCheck struct {
	Source              string         `json:"source"`
	Rule                string         `json:"rule"`
	From                string         `json:"from"`
	To                  string         `json:"to"`
	Sessions            int            `json:"sessions"`
	Compared            int            `json:"compared"`
	Equal               int            `json:"equal"`
	WithinTolerance     int            `json:"within_tolerance"`
	OverTolerance       int            `json:"over_tolerance"`
	MissingSecond       int            `json:"missing_second"`
	MissingTiingo       int            `json:"missing_tiingo"`
	SecondOffCalendar   int            `json:"second_off_calendar"`
	TiingoDividends     int            `json:"tiingo_dividends"`
	SecondDividends     int            `json:"second_dividends"`
	DividendsMatched    int            `json:"dividends_matched"`
	DividendAmountOver  int            `json:"dividend_amount_over"`
	TiingoOnlyDividends int            `json:"tiingo_only_dividends"`
	SecondOnlyDividends int            `json:"second_only_dividends"`
	Disagreements       []Disagreement `json:"disagreements"`
}

// DisagreementCount is the number of retained disagreements.
func (c CrossCheck) DisagreementCount() int { return len(c.Disagreements) }

// CompareTiingo compares Tiingo rows with a second source's raw closes and
// cash dividends (date to decimal text) over the calendar sessions in [from,
// to] under TiingoCrossCheck. A second-source close dated inside the range
// but off the calendar is a disagreement too.
func CompareTiingo(source string, calendar []string, from, to string, rows []storage.TiingoDaily, closes, dividends map[string]string) (CrossCheck, error) {
	out := CrossCheck{Source: source, Rule: TiingoCrossCheck, From: from, To: to, Disagreements: []Disagreement{}}
	closeTol, _ := new(big.Rat).SetString(CloseTolerance)
	divTol, _ := new(big.Rat).SetString(DividendTolerance)
	sessions := map[string]bool{}
	for i, d := range calendar {
		if _, err := time.Parse(time.DateOnly, d); err != nil || i > 0 && d <= calendar[i-1] {
			return out, errors.New("cross-check calendar must contain ordered unique sessions")
		}
		if d >= from && d <= to {
			sessions[d] = true
			out.Sessions++
		}
	}
	tiingo, tiingoDiv := map[string]storage.TiingoDaily{}, map[string]string{}
	for _, r := range rows {
		if r.Date < from || r.Date > to {
			continue
		}
		tiingo[r.Date] = r
		if r.DivCash != "0" {
			tiingoDiv[r.Date] = r.DivCash
		}
	}
	decimal := func(s string) (*big.Rat, error) {
		if !plainDecimal.MatchString(s) {
			return nil, fmt.Errorf("cross-check: %s value is not a decimal", source)
		}
		r, _ := new(big.Rat).SetString(s)
		return r, nil
	}
	for _, d := range calendar {
		if !sessions[d] {
			continue
		}
		t, haveT := tiingo[d]
		c, haveC := closes[d]
		switch {
		case !haveT && !haveC:
			out.MissingTiingo++
			out.MissingSecond++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "missing_both", Date: d})
		case !haveT:
			out.MissingTiingo++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "missing_tiingo", Date: d, Second: c})
		case !haveC:
			out.MissingSecond++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "missing_second", Date: d, Tiingo: t.Close})
		default:
			a, err := decimal(t.Close)
			if err != nil {
				return out, err
			}
			b, err := decimal(c)
			if err != nil {
				return out, err
			}
			out.Compared++
			diff := new(big.Rat).Sub(a, b)
			switch diff.Abs(diff); {
			case diff.Sign() == 0:
				out.Equal++
			case diff.Cmp(closeTol) <= 0:
				out.WithinTolerance++
			default:
				out.OverTolerance++
				out.Disagreements = append(out.Disagreements, Disagreement{Kind: "close", Date: d, Tiingo: t.Close, Second: c})
			}
		}
	}
	for d, c := range closes {
		if d >= from && d <= to && !sessions[d] {
			out.SecondOffCalendar++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "second_off_calendar", Date: d, Second: c})
		}
	}
	out.TiingoDividends = len(tiingoDiv)
	for d, amount := range dividends {
		if d < from || d > to || plainDecimal.MatchString(amount) && mustRat(amount).Sign() == 0 {
			// A zero-amount record is not a dividend.
			continue
		}
		out.SecondDividends++
		t, ok := tiingoDiv[d]
		if !ok {
			out.SecondOnlyDividends++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "second_only_dividend", Date: d, Second: amount})
			continue
		}
		a, err := decimal(t)
		if err != nil {
			return out, err
		}
		b, err := decimal(amount)
		if err != nil {
			return out, err
		}
		diff := new(big.Rat).Sub(a, b)
		if diff.Abs(diff).Cmp(divTol) > 0 {
			out.DividendAmountOver++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "dividend_amount", Date: d, Tiingo: t, Second: amount})
			continue
		}
		out.DividendsMatched++
	}
	for d, t := range tiingoDiv {
		if _, ok := dividends[d]; !ok {
			out.TiingoOnlyDividends++
			out.Disagreements = append(out.Disagreements, Disagreement{Kind: "tiingo_only_dividend", Date: d, Tiingo: t})
		}
	}
	sortDisagreements(out.Disagreements)
	return out, nil
}

func mustRat(s string) *big.Rat {
	r, _ := new(big.Rat).SetString(s)
	return r
}

func sortDisagreements(d []Disagreement) {
	for i := 1; i < len(d); i++ {
		for j := i; j > 0 && (d[j].Date < d[j-1].Date || d[j].Date == d[j-1].Date && d[j].Kind < d[j-1].Kind); j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
}

// DoltHubBase is the public SQL API of DoltHub's post-no-preference/stocks
// database, the second close source from 2011 (#159). It needs no key.
const DoltHubBase = "https://www.dolthub.com/api/v1alpha1/post-no-preference/stocks/master"

var doltHubSymbol = regexp.MustCompile(`^[A-Z][A-Z0-9.]{0,15}$`)

// DoltHub runs read-only SQL queries against the public API, GET only.
type DoltHub struct {
	Base   string
	Client *http.Client
}

// DoltHubCloseQuery selects the symbols' raw closes on the listed dates. The
// public API stops a query after about 50 seconds, and a date range scans
// every symbol, so even one month can run out of time; a list of dates is a
// set of point lookups and answers in seconds. Dates must be YYYY-MM-DD.
func DoltHubCloseQuery(symbols, dates []string) string {
	return fmt.Sprintf("SELECT date, act_symbol, close FROM ohlcv WHERE date IN ('%s') AND act_symbol IN ('%s')", strings.Join(dates, "','"), strings.Join(symbols, "','"))
}

// DoltHubDividendQuery selects one symbol's cash dividends for an inclusive range.
func DoltHubDividendQuery(symbol, from, to string) string {
	return fmt.Sprintf("SELECT ex_date, amount FROM dividend WHERE act_symbol='%s' AND ex_date BETWEEN '%s' AND '%s' ORDER BY ex_date", symbol, from, to)
}

// Query sends one SQL query and returns the exact response body. The caller
// builds the query from DoltHubCloseQuery or DoltHubDividendQuery.
func (d DoltHub) Query(ctx context.Context, sql string) ([]byte, error) {
	base, client := d.Base, d.Client
	if base == "" {
		base = DoltHubBase
	}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+url.Values{"q": {sql}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DoltHub query: HTTP %d", res.StatusCode)
	}
	if _, err := ParseDoltHub(body, "", ""); err != nil {
		return nil, err
	}
	return body, nil
}

// ParseDoltHub reads a successful response and returns its rows as dateKey to
// valueKey text. With empty keys it only checks the response. A response cut
// at the row limit, or a repeated date, is refused.
func ParseDoltHub(body []byte, dateKey, valueKey string) (map[string]string, error) {
	var r struct {
		Status string           `json:"query_execution_status"`
		Rows   []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Status != "Success" {
		return nil, fmt.Errorf("DoltHub query did not succeed (status %q)", r.Status)
	}
	out := map[string]string{}
	if dateKey == "" {
		return out, nil
	}
	for _, row := range r.Rows {
		d, _ := row[dateKey].(string)
		v, _ := row[valueKey].(string)
		if len(d) < 10 {
			return nil, errors.New("DoltHub row has no date")
		}
		d = d[:10]
		if _, err := time.Parse(time.DateOnly, d); err != nil || !plainDecimal.MatchString(v) {
			return nil, fmt.Errorf("DoltHub row %s is invalid", d)
		}
		if _, dup := out[d]; dup {
			return nil, fmt.Errorf("DoltHub repeats %s", d)
		}
		out[d] = v
	}
	return out, nil
}

// ParseDoltHubCloses reads a DoltHubCloseQuery response as symbol to date to
// close.
func ParseDoltHubCloses(body []byte) (map[string]map[string]string, error) {
	if _, err := ParseDoltHub(body, "", ""); err != nil {
		return nil, err
	}
	var r struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, row := range r.Rows {
		s, _ := row["act_symbol"].(string)
		d, _ := row["date"].(string)
		v, _ := row["close"].(string)
		if !doltHubSymbol.MatchString(s) || len(d) < 10 || !plainDecimal.MatchString(v) {
			return nil, errors.New("DoltHub close row is invalid")
		}
		d = d[:10]
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return nil, fmt.Errorf("DoltHub close row %s is invalid", d)
		}
		if out[s] == nil {
			out[s] = map[string]string{}
		}
		if _, dup := out[s][d]; dup {
			return nil, fmt.Errorf("DoltHub repeats %s %s", s, d)
		}
		out[s][d] = v
	}
	return out, nil
}

// ValidDoltHubSymbol reports whether a symbol may be put in a query.
func ValidDoltHubSymbol(s string) bool { return doltHubSymbol.MatchString(s) }
