package kalshi

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// ClaimsSeries is the Kalshi series of weekly initial jobless claims
	// (owner decision 6, #400).
	ClaimsSeries = "KXJOBLESSCLAIMS"
	// ClaimsRule is the publication rule every claims value is dated under;
	// docs/research/kalshi-economic-source.md states it.
	ClaimsRule = "dol-claims-advance-thursday-0830-ny-v1"
	// ClaimsModelVersion is the fixed, unqualified baseline: a log-normal
	// random walk from the prior week's advance figure. Calibration measures
	// it; nothing refits it.
	ClaimsModelVersion = "claims-advance-random-walk-v1"

	// claimsSigmaWeeks is how many weekly changes of DOL's own series set the
	// spread; fewer than claimsMinSigmaWeeks refuses a forecast.
	claimsSigmaWeeks    = 104
	claimsMinSigmaWeeks = 52
	// claimsSigmaFloor is the least spread of the log change, a declared
	// parameter, not a fitted one.
	claimsSigmaFloor = 0.02
	// claimsAdvanceDays is how far back each read of Kalshi's settled claims
	// markets reaches for advance figures.
	claimsAdvanceDays = 35
	// claimsDOLYears is how many calendar years before the current one the DOL
	// report is read for.
	claimsDOLYears = 5
	// claimsSourceWeeks is how many recent weeks of DOL's series the
	// source-history calibration replays.
	claimsSourceWeeks = 156
	// claimsPages bounds the pages of one market listing.
	claimsPages = 10
)

// dolClaimsURL is DOL's national weekly claims report (r539cy). It answers a
// form post; the XML output carries every week's seasonally adjusted figure.
const dolClaimsURL = "https://oui.doleta.gov/unemploy/wkclaims/report.asp"

var (
	// ErrNoPriorAdvance is a market whose prior week's advance figure is not
	// recorded yet, or was released after the forecast would be made.
	ErrNoPriorAdvance    = errors.New("prior week's advance claims figure is not recorded yet")
	errUnsupportedClaims = errors.New("unsupported jobless-claims market or rules")
	errClaimsClosed      = errors.New("claims market is not open")
	claimsCountPattern   = regexp.MustCompile(`^[0-9]{1,3}(,[0-9]{3})*$`)
	claimsWeekPattern    = regexp.MustCompile(`seasonally adjusted initial jobless claims for the week ending ([A-Z][a-z]{2} [0-9]{1,2}, [0-9]{4})`)
	newYork              = mustZone("America/New_York")
)

func mustZone(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

// ClaimsEvidence names a retained response a forecast read. The original
// bytes are in the journal under the same SHA-256.
type ClaimsEvidence struct {
	Source, URL, SHA256 string
	ObservedAt          time.Time
}

// ClaimsPrediction is advisory research, with no order or allocation
// authority. MeanLog and SigmaLog describe the log of next week's advance
// figure.
type ClaimsPrediction struct {
	ModelVersion, Rule, MarketTicker, EventTicker, WeekEnding string
	AsOf, CloseTime                                           time.Time
	Floor                                                     int64
	PriorWeekEnding                                           string
	PriorAdvance                                              int64
	PriorReleasedAt                                           time.Time
	MeanLog, SigmaLog                                         float64
	SigmaWeeks                                                int
	SigmaFrom, SigmaTo                                        string
	Probability                                               float64
	Evidence                                                  []ClaimsEvidence
}

// ClaimsStore keeps claims values and pre-close forecasts.
type ClaimsStore interface {
	RecordKalshiClaimsFetch(context.Context, storage.KalshiClaimsFetch, []storage.KalshiClaimsValue) (int, error)
	KalshiClaimsValues(context.Context, string, time.Time) ([]storage.KalshiClaimsValue, error)
	RecordKalshiClaimsPrediction(context.Context, storage.KalshiClaimsPrediction) (storage.KalshiClaimsPrediction, error)
}

type claimsMarket struct {
	Ticker          string    `json:"ticker"`
	EventTicker     string    `json:"event_ticker"`
	Status          string    `json:"status"`
	CloseTime       time.Time `json:"close_time"`
	Rules           string    `json:"rules_primary"`
	StrikeType      string    `json:"strike_type"`
	Floor           *float64  `json:"floor_strike"`
	Cap             *float64  `json:"cap_strike"`
	Result          string    `json:"result"`
	ExpirationValue string    `json:"expiration_value"`
	SettlementTime  time.Time `json:"settlement_ts"`
}

// claimsTerms checks that a market is a supported threshold market of the
// claims series and returns its week and threshold. Only "at least N" markets
// are supported; the threshold comes from the numeric strike and must match
// the rules text.
func claimsTerms(m claimsMarket) (time.Time, int64, error) {
	series, _, ok := strings.Cut(m.EventTicker, "-")
	if !ok || series != ClaimsSeries || !strings.HasPrefix(m.Ticker, m.EventTicker+"-") || m.StrikeType != "greater_or_equal" || m.Floor == nil || m.Cap != nil {
		return time.Time{}, 0, errUnsupportedClaims
	}
	floor := *m.Floor
	if !finite(floor) || floor != math.Trunc(floor) || floor < 1000 || floor > 10_000_000 || math.Mod(floor, 1000) != 0 {
		return time.Time{}, 0, errUnsupportedClaims
	}
	week, err := claimsWeek(m.Rules)
	if err != nil || !strings.Contains(m.Rules, "at least "+commas(int64(floor))+" seasonally adjusted initial jobless claims") {
		return time.Time{}, 0, errUnsupportedClaims
	}
	if !m.CloseTime.IsZero() && !week.Before(m.CloseTime) {
		return time.Time{}, 0, errUnsupportedClaims
	}
	return week, int64(floor), nil
}

// claimsWeek reads the week-ending Saturday from the rules text.
func claimsWeek(rules string) (time.Time, error) {
	match := claimsWeekPattern.FindStringSubmatch(rules)
	if match == nil {
		return time.Time{}, errUnsupportedClaims
	}
	week, err := time.Parse("Jan 2, 2006", match[1])
	if err != nil || week.Weekday() != time.Saturday {
		return time.Time{}, errUnsupportedClaims
	}
	return week, nil
}

func commas(v int64) string {
	s := strconv.FormatInt(v, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// parseClaimsCount reads a figure such as "193,000".
func parseClaimsCount(text string) (int64, error) {
	text = strings.TrimSpace(text)
	if !claimsCountPattern.MatchString(text) {
		return 0, errors.New("invalid claims figure")
	}
	v, err := strconv.ParseInt(strings.ReplaceAll(text, ",", ""), 10, 64)
	if err != nil || v <= 0 {
		return 0, errors.New("invalid claims figure")
	}
	return v, nil
}

// claimsRelease is when a settled market's figure became knowable: one
// minute after the market closed, which is DOL's 08:30 New York release.
// A close that does not lead to 08:30 New York is refused, so a moved
// release is never dated by a guess.
func claimsRelease(closeTime time.Time) (time.Time, error) {
	at := closeTime.Add(time.Minute)
	local := at.In(newYork)
	if local.Hour() != 8 || local.Minute() != 30 || local.Second() != 0 {
		return time.Time{}, fmt.Errorf("claims market closed at %s, not one minute before an 08:30 New York release", closeTime.Format(time.RFC3339))
	}
	return at.UTC(), nil
}

// CollectClaimsAdvance reads Kalshi's claims markets settled in the last 35
// days and stores each week's advance figure, Kalshi's expiration value. Every
// market of a week must carry the same figure. Each page goes to the journal
// before it is read. It returns how many weeks were new.
func (c *Client) CollectClaimsAdvance(ctx context.Context, store ClaimsStore, now time.Time) (int, error) {
	if c.journal == nil {
		return 0, errors.New("claims collection requires a raw capture journal")
	}
	q := url.Values{"series_ticker": {ClaimsSeries}, "status": {"settled"}, "limit": {"200"}, "min_close_ts": {strconv.FormatInt(now.AddDate(0, 0, -claimsAdvanceDays).Unix(), 10)}}
	added, cursor := 0, ""
	for page := 0; ; page++ {
		if page == claimsPages {
			return added, fmt.Errorf("%s has more than %d pages of settled markets", ClaimsSeries, claimsPages)
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		target := strings.TrimRight(c.origin, "/") + "/markets?" + q.Encode()
		raw, at, err := c.fetchURL(ctx, target)
		if err != nil {
			return added, err
		}
		var wire struct {
			Markets []claimsMarket `json:"markets"`
			Cursor  string         `json:"cursor"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return added, errors.New("invalid Kalshi settled claims markets")
		}
		values, err := claimsAdvanceValues(wire.Markets, digest(raw), at)
		if err != nil {
			return added, err
		}
		n, err := store.RecordKalshiClaimsFetch(ctx, storage.KalshiClaimsFetch{Source: storage.KalshiClaimsSourceKalshi, URL: target, SHA256: digest(raw), ObservedAt: at}, values)
		added += n
		if err != nil {
			return added, err
		}
		if wire.Cursor == "" || wire.Cursor == cursor || len(wire.Markets) == 0 {
			return added, nil
		}
		cursor = wire.Cursor
	}
}

func claimsAdvanceValues(markets []claimsMarket, sha string, at time.Time) ([]storage.KalshiClaimsValue, error) {
	byWeek := map[time.Time]storage.KalshiClaimsValue{}
	skipped := map[string]string{}
	defer func() {
		for _, event := range slices.Sorted(maps.Keys(skipped)) {
			slog.Warn("Kalshi claims event skipped: its rules or close are outside the publication rule", "event", event, "reason", skipped[event])
		}
	}()
	for _, m := range markets {
		if m.Status != "finalized" || m.ExpirationValue == "" {
			continue
		}
		// A market whose terms or close the publication rule does not cover
		// (Kalshi's markets before 2026-12-03 did not say "seasonally
		// adjusted", and some closed five minutes before the release) is
		// skipped, not guessed at, and does not stop the other weeks.
		week, _, err := claimsTerms(m)
		if err != nil {
			skipped[m.EventTicker] = err.Error()
			continue
		}
		released, err := claimsRelease(m.CloseTime)
		if err != nil {
			skipped[m.EventTicker] = err.Error()
			continue
		}
		value, err := parseClaimsCount(m.ExpirationValue)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Ticker, err)
		}
		if m.SettlementTime.Before(released) || m.SettlementTime.After(at) || released.After(at) {
			return nil, fmt.Errorf("%s: settlement time outside its release and observation", m.Ticker)
		}
		if (m.Result == "yes") != (value >= int64(*m.Floor)) || (m.Result != "yes" && m.Result != "no") {
			return nil, fmt.Errorf("%s: result %q disagrees with expiration value %s", m.Ticker, m.Result, m.ExpirationValue)
		}
		v := storage.KalshiClaimsValue{Kind: storage.KalshiClaimsAdvance, WeekEnding: week, Value: value, ReleasedAt: released, ObservedAt: at, SourceSHA256: sha}
		if old, ok := byWeek[week]; ok && (old.Value != v.Value || !old.ReleasedAt.Equal(v.ReleasedAt)) {
			return nil, fmt.Errorf("markets for week ending %s disagree on the advance figure", week.Format(time.DateOnly))
		}
		byWeek[week] = v
	}
	out := make([]storage.KalshiClaimsValue, 0, len(byWeek))
	for _, v := range byWeek {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b storage.KalshiClaimsValue) int { return a.WeekEnding.Compare(b.WeekEnding) })
	return out, nil
}

// CollectClaimsHistory reads DOL's national weekly claims report from five
// calendar years before now's year and stores each week's seasonally adjusted
// initial claims. These values are revised, not first prints: each is dated
// when Mantik read it. It returns how many values were new or revised.
func (c *Client) CollectClaimsHistory(ctx context.Context, store ClaimsStore, now time.Time) (int, error) {
	if c.journal == nil {
		return 0, errors.New("claims collection requires a raw capture journal")
	}
	year := now.In(newYork).Year()
	form := url.Values{"level": {"us"}, "final_yr": {strconv.Itoa(year + 1)}, "strtdate": {strconv.Itoa(year - claimsDOLYears)}, "enddate": {strconv.Itoa(year)}, "filetype": {"xml"}}
	raw, at, err := c.fetchForm(ctx, dolClaimsURL, form)
	if err != nil {
		return 0, err
	}
	values, err := dolClaimsValues(raw, digest(raw), at)
	if err != nil {
		return 0, err
	}
	return store.RecordKalshiClaimsFetch(ctx, storage.KalshiClaimsFetch{Source: storage.KalshiClaimsSourceDOL, URL: dolClaimsURL + "?" + form.Encode(), SHA256: digest(raw), ObservedAt: at}, values)
}

func dolClaimsValues(raw []byte, sha string, at time.Time) ([]storage.KalshiClaimsValue, error) {
	var report struct {
		XMLName xml.Name `xml:"r539cyNational"`
		Weeks   []struct {
			WeekEnded string `xml:"weekEnded"`
			SA        string `xml:"InitialClaims>SA"`
		} `xml:"week"`
	}
	if err := xml.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("invalid DOL weekly claims report: %w", err)
	}
	out := []storage.KalshiClaimsValue{}
	seen := map[time.Time]bool{}
	for _, w := range report.Weeks {
		week, err := time.Parse("01/02/2006", strings.TrimSpace(w.WeekEnded))
		if err != nil || week.Weekday() != time.Saturday || seen[week] {
			return nil, errors.New("invalid or repeated week in DOL weekly claims report")
		}
		seen[week] = true
		if strings.TrimSpace(w.SA) == "" {
			continue // a week not published yet
		}
		value, err := parseClaimsCount(w.SA)
		if err != nil || !week.Before(at) {
			return nil, fmt.Errorf("invalid DOL claims figure for week ending %s", week.Format(time.DateOnly))
		}
		out = append(out, storage.KalshiClaimsValue{Kind: storage.KalshiClaimsDOLRevised, WeekEnding: week, Value: value, ReleasedAt: at, ObservedAt: at, SourceSHA256: sha})
	}
	if len(out) < claimsMinSigmaWeeks {
		return nil, fmt.Errorf("DOL weekly claims report has %d published weeks, need %d", len(out), claimsMinSigmaWeeks)
	}
	return out, nil
}

// ClaimsCandidate is one open market of the claims series. Skip is the
// refusal that keeps it from being forecast, or empty.
type ClaimsCandidate struct {
	Ticker string `json:"ticker"`
	Skip   string `json:"skip,omitempty"`
}

// OpenClaimsMarkets lists every open market of the claims series and marks
// each one a forecast would refuse. Each page goes to the journal first.
func (c *Client) OpenClaimsMarkets(ctx context.Context, now time.Time) ([]ClaimsCandidate, error) {
	if c.journal == nil {
		return nil, errors.New("claims market listing requires a raw capture journal")
	}
	out := []ClaimsCandidate{}
	cursor := ""
	for page := 0; ; page++ {
		if page == claimsPages {
			return out, fmt.Errorf("%s has more than %d pages of open markets", ClaimsSeries, claimsPages)
		}
		q := url.Values{"series_ticker": {ClaimsSeries}, "status": {"open"}, "limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		raw, _, err := c.fetchURL(ctx, strings.TrimRight(c.origin, "/")+"/markets?"+q.Encode())
		if err != nil {
			return out, err
		}
		var wire struct {
			Markets []claimsMarket `json:"markets"`
			Cursor  string         `json:"cursor"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return out, errors.New("invalid Kalshi open claims markets")
		}
		for _, m := range wire.Markets {
			skip := ""
			if _, _, err := claimsTerms(m); err != nil {
				skip = err.Error()
			} else if err := claimsOpen(m, now); err != nil {
				skip = err.Error()
			}
			out = append(out, ClaimsCandidate{Ticker: m.Ticker, Skip: skip})
		}
		if wire.Cursor == "" || wire.Cursor == cursor || len(wire.Markets) == 0 {
			return out, nil
		}
		cursor = wire.Cursor
	}
}

func claimsOpen(m claimsMarket, now time.Time) error {
	if (m.Status != "active" && m.Status != "open") || m.Result != "" || m.CloseTime.IsZero() || !now.Before(m.CloseTime) {
		return errClaimsClosed
	}
	return nil
}

// PredictClaims forecasts one open claims market from the prior week's advance
// figure and DOL's own history, both as stored before now, and returns the
// forecast only after the store admitted it before close.
func (c *Client) PredictClaims(ctx context.Context, store ClaimsStore, ticker string) (storage.KalshiClaimsPrediction, error) {
	if c.journal == nil {
		return storage.KalshiClaimsPrediction{}, errors.New("claims prediction requires a raw capture journal")
	}
	if !validTicker(ticker) {
		return storage.KalshiClaimsPrediction{}, errors.New("invalid claims ticker")
	}
	var wire struct {
		Market claimsMarket `json:"market"`
	}
	e, err := c.weatherRead(ctx, strings.TrimRight(c.origin, "/")+"/markets/"+url.PathEscape(ticker), &wire)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	m := wire.Market
	if m.Ticker != ticker {
		return storage.KalshiClaimsPrediction{}, errors.New("claims market identity missing")
	}
	now := time.Now().UTC()
	if err := claimsOpen(m, now); err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	week, floor, err := claimsTerms(m)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	advance, err := store.KalshiClaimsValues(ctx, storage.KalshiClaimsAdvance, now)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	history, err := store.KalshiClaimsValues(ctx, storage.KalshiClaimsDOLRevised, now)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	p, err := forecastClaims(m, week, floor, advance, history, now)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	p.Evidence = append([]ClaimsEvidence{{Source: "kalshi_market", URL: e.URL, SHA256: e.SHA256, ObservedAt: e.ObservedAt}}, p.Evidence...)
	var benchmark *storage.KalshiBenchmark
	p.AsOf, benchmark, err = c.forecastBenchmark(ctx, store, ticker)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	if !p.AsOf.Before(p.CloseTime) {
		return storage.KalshiClaimsPrediction{}, errors.New("claims prediction crossed its close")
	}
	for _, input := range p.Evidence {
		if input.ObservedAt.After(p.AsOf) {
			return storage.KalshiClaimsPrediction{}, errors.New("future claims input")
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return storage.KalshiClaimsPrediction{}, err
	}
	return store.RecordKalshiClaimsPrediction(ctx, storage.KalshiClaimsPrediction{
		ID: digest(raw), MarketTicker: ticker, ModelVersion: p.ModelVersion, AsOf: p.AsOf,
		CloseTime: p.CloseTime, Probability: p.Probability, Payload: raw, Benchmark: benchmark,
	})
}

// forecastClaims applies the model. The prior advance figure must be the
// week before the market's week and released before now; the spread comes
// from DOL values of weeks before the market's week, as stored before now.
func forecastClaims(m claimsMarket, week time.Time, floor int64, advance, history []storage.KalshiClaimsValue, now time.Time) (ClaimsPrediction, error) {
	priorWeek := week.AddDate(0, 0, -7)
	i := slices.IndexFunc(advance, func(v storage.KalshiClaimsValue) bool { return v.WeekEnding.Equal(priorWeek) })
	if i < 0 || !advance[i].ReleasedAt.Before(now) || advance[i].ObservedAt.After(now) {
		return ClaimsPrediction{}, ErrNoPriorAdvance
	}
	prior := advance[i]
	window, err := claimsSigmaWindow(history, week, now)
	if err != nil {
		return ClaimsPrediction{}, err
	}
	sigma := claimsSigma(window)
	mean := math.Log(float64(prior.Value))
	p := ClaimsPrediction{
		ModelVersion: ClaimsModelVersion, Rule: ClaimsRule, MarketTicker: m.Ticker, EventTicker: m.EventTicker,
		WeekEnding: week.Format(time.DateOnly), CloseTime: m.CloseTime.UTC(), Floor: floor,
		PriorWeekEnding: priorWeek.Format(time.DateOnly), PriorAdvance: prior.Value, PriorReleasedAt: prior.ReleasedAt,
		MeanLog: mean, SigmaLog: sigma, SigmaWeeks: len(window) - 1,
		SigmaFrom: window[0].WeekEnding.Format(time.DateOnly), SigmaTo: window[len(window)-1].WeekEnding.Format(time.DateOnly),
		Probability: claimsProbability(mean, sigma, floor),
		Evidence:    []ClaimsEvidence{{Source: storage.KalshiClaimsSourceKalshi, URL: "kalshi:" + ClaimsSeries + ":settled", SHA256: prior.SourceSHA256, ObservedAt: prior.ObservedAt}},
	}
	newest := window[0]
	for _, v := range window {
		if v.ObservedAt.After(newest.ObservedAt) {
			newest = v
		}
	}
	p.Evidence = append(p.Evidence, ClaimsEvidence{Source: storage.KalshiClaimsSourceDOL, URL: dolClaimsURL, SHA256: newest.SourceSHA256, ObservedAt: newest.ObservedAt})
	return p, nil
}

// claimsSigmaWindow returns the latest run of consecutive weekly DOL values
// before the target week and observed by now, at most claimsSigmaWeeks+1 of
// them.
func claimsSigmaWindow(history []storage.KalshiClaimsValue, week, now time.Time) ([]storage.KalshiClaimsValue, error) {
	var usable []storage.KalshiClaimsValue
	for _, v := range history {
		if v.WeekEnding.Before(week) && !v.ObservedAt.After(now) {
			usable = append(usable, v)
		}
	}
	slices.SortFunc(usable, func(a, b storage.KalshiClaimsValue) int { return a.WeekEnding.Compare(b.WeekEnding) })
	start := len(usable) - 1
	for start > 0 && len(usable)-start <= claimsSigmaWeeks && usable[start-1].WeekEnding.Equal(usable[start].WeekEnding.AddDate(0, 0, -7)) {
		start--
	}
	if start < 0 || len(usable)-start-1 < claimsMinSigmaWeeks {
		return nil, fmt.Errorf("DOL claims history has too few consecutive weeks before %s", week.Format(time.DateOnly))
	}
	return usable[start:], nil
}

// claimsSigma is the sample standard deviation of the weekly log changes,
// at least claimsSigmaFloor.
func claimsSigma(window []storage.KalshiClaimsValue) float64 {
	changes := make([]float64, 0, len(window)-1)
	sum := 0.0
	for i := 1; i < len(window); i++ {
		d := math.Log(float64(window[i].Value)) - math.Log(float64(window[i-1].Value))
		changes = append(changes, d)
		sum += d
	}
	mean := sum / float64(len(changes))
	ss := 0.0
	for _, d := range changes {
		ss += (d - mean) * (d - mean)
	}
	return math.Max(math.Sqrt(ss/float64(len(changes)-1)), claimsSigmaFloor)
}

// claimsProbability is the chance that the published figure is at least
// floor. DOL rounds the seasonally adjusted figure to the nearest thousand,
// so "at least floor" means an unrounded value of at least floor - 500.
func claimsProbability(meanLog, sigmaLog float64, floor int64) float64 {
	z := (math.Log(float64(floor)-500) - meanLog) / sigmaLog
	return 0.5 * math.Erfc(z/math.Sqrt2)
}
