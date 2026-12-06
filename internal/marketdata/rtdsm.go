package marketdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// RTDSMBase is the Philadelphia Fed's website. Its workbooks need no key.
const RTDSMBase = "https://www.philadelphiafed.org"

// RTDSMWorkbookPath is where the monthly-vintage workbooks are linked from
// each variable's page, as <code>MvMd.xlsx in lower case.
const RTDSMWorkbookPath = "/-/media/FRBP/Assets/Surveys-And-Data/real-time-data/data-files/xlsx/"

// RTDSMMonthlyVintage is the publication rule accepted by owner decision 23
// (#195, #199). A monthly vintage dated month M counts as known at 09:30
// America/New_York on the first NYSE session of month M+1.
//
// Each monthly vintage holds the release published in its month, but the file
// does not record the release day, which varies by series. Waiting for the
// month to end makes the clock safe whatever the day was. The cost is up to
// about four weeks against the actual release.
const RTDSMMonthlyVintage = "philly-rtdsm-monthly-vintage-next-month-0930-ny-v1"

var ErrRTDSM = errors.New("RTDSM refused")

var (
	rtdsmObservation = regexp.MustCompile(`^([0-9]{4}):(0[1-9]|1[0-2])$`)
	rtdsmNA          = map[string]bool{"": true, "#N/A": true}
)

// RTDSM fetches one series' monthly-vintage workbook, GET only, with no
// credentials and no contact header. Base and Client may be replaced in tests;
// Now stamps the receipt.
type RTDSM struct {
	Base   string
	Client *http.Client
	Now    func() time.Time
}

// RTDSMWorkbookURL returns the workbook a fetch downloads for a series.
func RTDSMWorkbookURL(base, series string) string {
	if base == "" {
		base = RTDSMBase
	}
	return base + RTDSMWorkbookPath + strings.ToLower(series) + "MvMd.xlsx"
}

// Fetch downloads the series' workbook and returns the exact response and the
// values parsed from it. A workbook whose latest vintage month had not ended
// in New York when it was received is refused.
func (f RTDSM) Fetch(ctx context.Context, series string) (storage.RTDSMResponse, []storage.RTDSMValue, error) {
	if _, ok := storage.RTDSMSeries[series]; !ok {
		return storage.RTDSMResponse{}, nil, fmt.Errorf("%w: series %q is not accepted", ErrRTDSM, series)
	}
	client, now := f.Client, f.Now
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	if now == nil {
		now = time.Now
	}
	target := RTDSMWorkbookURL(f.Base, series)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return storage.RTDSMResponse{}, nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return storage.RTDSMResponse{}, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, storage.MaxRTDSMResponseBytes+1))
	if err != nil {
		return storage.RTDSMResponse{}, nil, err
	}
	received := now().UTC()
	if res.StatusCode != http.StatusOK {
		return storage.RTDSMResponse{}, nil, fmt.Errorf("%w: HTTP %d", ErrRTDSM, res.StatusCode)
	}
	if len(body) > storage.MaxRTDSMResponseBytes {
		return storage.RTDSMResponse{}, nil, fmt.Errorf("%w: response exceeds %d bytes", ErrRTDSM, storage.MaxRTDSMResponseBytes)
	}
	values, err := ParseRTDSMWorkbook(series, body)
	if err != nil {
		return storage.RTDSMResponse{}, nil, err
	}
	latest := values[len(values)-1].Vintage
	if err := rtdsmReceipt(series, latest, received); err != nil {
		return storage.RTDSMResponse{}, nil, err
	}
	return storage.RTDSMResponse{Series: series, RequestURL: target, ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}, values, nil
}

// rtdsmReceipt refuses a receipt before the vintage month ended in New York:
// such a file cannot hold that month's whole vintage.
func rtdsmReceipt(series, vintage string, received time.Time) error {
	month, err := time.ParseInLocation("2006-01", vintage, newYork)
	if err != nil {
		return fmt.Errorf("%w: vintage %q", ErrRTDSM, vintage)
	}
	if received.Before(month.AddDate(0, 1, 0)) {
		return fmt.Errorf("%w: %s %s received before its month ended", ErrRTDSM, series, vintage)
	}
	return nil
}

// rtdsmVintageName parses a vintage column header, <CODE>yyMm or <CODE>yyMmm,
// into YYYY-MM. Two-digit years from 60 are 19yy; earlier ones are 20yy.
func rtdsmVintageName(series, header string) (string, bool) {
	rest, ok := strings.CutPrefix(header, series)
	if !ok || len(rest) < 4 || len(rest) > 5 || rest[2] != 'M' {
		return "", false
	}
	yy, e1 := strconv.Atoi(rest[:2])
	mm, e2 := strconv.Atoi(rest[3:])
	if e1 != nil || e2 != nil || rest[0] < '0' || rest[0] > '9' || rest[3] < '0' || rest[3] > '9' || mm < 1 || mm > 12 {
		return "", false
	}
	year := 2000 + yy
	if yy >= 60 {
		year = 1900 + yy
	}
	return fmt.Sprintf("%04d-%02d", year, mm), true
}

// ParseRTDSMWorkbook reads a monthly-vintage workbook. Its one worksheet has a
// header row: a label over the observation column, then one column per
// vintage named <CODE>yyMm, in increasing vintage order. Each following row
// is one observation month, labelled yyyy:mm, in consecutive months. A value
// is a number; a blank cell or #N/A is a month the vintage does not hold and
// is left missing. Every vintage must hold at least one value, and every value
// must be for a month before its vintage. Any other shape is refused whole.
func ParseRTDSMWorkbook(series string, body []byte) ([]storage.RTDSMValue, error) {
	first, ok := storage.RTDSMSeries[series]
	if !ok {
		return nil, fmt.Errorf("%w: series %q is not accepted", ErrRTDSM, series)
	}
	rows, err := readXLSX(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRTDSM, err)
	}
	if len(rows) < 2 || len(rows[0]) < 2 || rows[0][0].Kind != xlsxString || rows[0][0].Text == "" {
		return nil, fmt.Errorf("%w: no header row", ErrRTDSM)
	}
	header := rows[0]
	vintages := make([]string, len(header))
	for c := 1; c < len(header); c++ {
		v, ok := rtdsmVintageName(series, header[c].Text)
		if header[c].Kind != xlsxString || !ok || v < first || v <= vintages[c-1] {
			return nil, fmt.Errorf("%w: column %d header %q is not a vintage of %s in order from %s", ErrRTDSM, c+1, header[c].Text, series, first)
		}
		vintages[c] = v
	}
	// Label the observation rows, then read the values vintage by vintage.
	data, months := [][]xlsxCell{}, []string{}
	for r, row := range rows[1:] {
		label := ""
		if len(row) > 0 {
			label = row[0].Text
		}
		if label == "" && rtdsmBlank(row) {
			continue // an empty formatted row
		}
		m := rtdsmObservation.FindStringSubmatch(label)
		if m == nil || row[0].Kind != xlsxString {
			return nil, fmt.Errorf("%w: row %d label %q is not yyyy:mm", ErrRTDSM, r+2, label)
		}
		month := m[1] + "-" + m[2]
		if len(months) > 0 && month != nextMonth(months[len(months)-1]) {
			return nil, fmt.Errorf("%w: row %d month %s does not follow %s", ErrRTDSM, r+2, month, months[len(months)-1])
		}
		if len(row) > len(header) && !rtdsmBlank(row[len(header):]) {
			return nil, fmt.Errorf("%w: row %d has a value outside the vintage columns", ErrRTDSM, r+2)
		}
		data, months = append(data, row), append(months, month)
	}
	out := []storage.RTDSMValue{}
	for c := 1; c < len(header); c++ {
		held := 0
		for r, row := range data {
			if c >= len(row) {
				continue
			}
			cell := row[c]
			switch {
			case cell.Kind == xlsxMissing, (cell.Kind == xlsxString || cell.Kind == xlsxError) && rtdsmNA[cell.Text]:
				continue
			case cell.Kind != xlsxNumber:
				return nil, fmt.Errorf("%w: %s %s cell %q is not a number", ErrRTDSM, header[c].Text, months[r], cell.Text)
			}
			value, ok := storage.CanonicalRTDSMValue(cell.Text)
			if !ok {
				return nil, fmt.Errorf("%w: %s %s value %q is not a positive decimal", ErrRTDSM, header[c].Text, months[r], cell.Text)
			}
			if months[r] >= vintages[c] {
				return nil, fmt.Errorf("%w: %s holds %s, which is not before its vintage month", ErrRTDSM, header[c].Text, months[r])
			}
			if len(out) >= storage.MaxRTDSMWrite {
				return nil, fmt.Errorf("%w: more than %d values", ErrRTDSM, storage.MaxRTDSMWrite)
			}
			held++
			out = append(out, storage.RTDSMValue{Series: series, Vintage: vintages[c], Observation: months[r], Value: value})
		}
		if held == 0 {
			return nil, fmt.Errorf("%w: vintage %s holds no values", ErrRTDSM, header[c].Text)
		}
	}
	return out, nil
}

func rtdsmBlank(cells []xlsxCell) bool {
	for _, c := range cells {
		if c.Kind != xlsxMissing {
			return false
		}
	}
	return true
}

func nextMonth(month string) string {
	t, _ := time.Parse("2006-01", month)
	return t.AddDate(0, 1, 0).Format("2006-01")
}

// RetainRTDSM fetches one series' workbook and retains it with its values.
func RetainRTDSM(ctx context.Context, store storage.RTDSMStore, f RTDSM, series string) (storage.RTDSMReceipt, error) {
	res, values, err := f.Fetch(ctx, series)
	if err != nil {
		return storage.RTDSMReceipt{}, err
	}
	return store.RetainRTDSM(ctx, res, values)
}

// RTDSMVintageClock returns the rule's clock for a vintage month (YYYY-MM):
// 09:30 New York on the first NYSE session of the next month. The session
// calendar starts in 1993, so earlier clocks are refused.
func RTDSMVintageClock(vintage string) (time.Time, error) {
	month, err := time.Parse("2006-01", vintage)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: vintage %q", ErrRTDSM, vintage)
	}
	day := month.AddDate(0, 1, 0)
	if day.Before(exchangecalendar.From) {
		return time.Time{}, fmt.Errorf("%w: vintage %s is before the session calendar", ErrRTDSM, vintage)
	}
	for !exchangecalendar.Session(day) {
		day = day.AddDate(0, 0, 1)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, newYork).UTC(), nil
}

// RTDSMVintageKnownAt returns the latest vintage month whose rule clock is at
// or before t.
func RTDSMVintageKnownAt(t time.Time) (string, error) {
	local := t.In(newYork)
	previous := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	clock, err := RTDSMVintageClock(previous.Format("2006-01"))
	if err != nil {
		return "", err
	}
	if t.Before(clock) {
		previous = previous.AddDate(0, -1, 0)
	}
	return previous.Format("2006-01"), nil
}

// RTDSMObservation is one observation month's value in a vintage.
type RTDSMObservation struct {
	Month string `json:"month"`
	Value string `json:"value"`
}

// RTDSMVintage is one series' vintage as a reader at KnownAt or later could
// use it, under Rule. Observations are in month order.
type RTDSMVintage struct {
	Series         string             `json:"series"`
	Rule           string             `json:"rule"`
	Vintage        string             `json:"vintage"`
	KnownAt        time.Time          `json:"known_at"`
	ResponseSHA256 string             `json:"response_sha256"`
	Observations   []RTDSMObservation `json:"observations"`
}

// ReadRTDSMVintage returns the latest vintage of a series known at t under
// RTDSMMonthlyVintage, from what was retained at asOf. Its KnownAt is always
// the rule clock: a later receipt counts from the rule clock, and an earlier
// one does not move it forward. It refuses when that vintage was not retained
// by asOf (it never falls back to an older vintage), when it predates the
// series' first vintage, or when its workbook was received before the vintage
// month ended.
func ReadRTDSMVintage(ctx context.Context, store interface {
	RTDSMVintage(context.Context, string, string, time.Time) ([]storage.RTDSMValue, error)
}, series string, t, asOf time.Time) (RTDSMVintage, error) {
	first, ok := storage.RTDSMSeries[series]
	if !ok {
		return RTDSMVintage{}, fmt.Errorf("%w: series %q is not accepted", ErrRTDSM, series)
	}
	vintage, err := RTDSMVintageKnownAt(t)
	if err != nil {
		return RTDSMVintage{}, err
	}
	if vintage < first {
		return RTDSMVintage{}, fmt.Errorf("%w: %s has no vintage known at %s", ErrRTDSM, series, t.UTC().Format(time.RFC3339))
	}
	values, err := store.RTDSMVintage(ctx, series, vintage, asOf)
	if err != nil {
		return RTDSMVintage{}, err
	}
	if len(values) == 0 {
		return RTDSMVintage{}, fmt.Errorf("%w: %s vintage %s was not retained by %s", ErrRTDSM, series, vintage, asOf.UTC().Format(time.RFC3339))
	}
	if err := rtdsmReceipt(series, vintage, values[0].ReceivedAt); err != nil {
		return RTDSMVintage{}, err
	}
	clock, _ := RTDSMVintageClock(vintage)
	out := RTDSMVintage{Series: series, Rule: RTDSMMonthlyVintage, Vintage: vintage, KnownAt: clock, ResponseSHA256: values[0].ResponseSHA256, Observations: make([]RTDSMObservation, len(values))}
	for i, v := range values {
		if v.Series != series || v.Vintage != vintage || v.Observation >= vintage || v.ResponseSHA256 != out.ResponseSHA256 || i > 0 && v.Observation <= values[i-1].Observation {
			return RTDSMVintage{}, fmt.Errorf("%w: %s vintage %s is not one ordered vintage", ErrRTDSM, series, vintage)
		}
		out.Observations[i] = RTDSMObservation{Month: v.Observation, Value: v.Value}
	}
	return out, nil
}
