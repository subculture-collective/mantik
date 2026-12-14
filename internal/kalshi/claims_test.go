package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// claimsTestStore keeps claims records in memory the way the Postgres store
// does: one advance figure per week, DOL values by latest observation.
type claimsTestStore struct {
	fetches     []storage.KalshiClaimsFetch
	values      []storage.KalshiClaimsValue
	predictions []storage.KalshiClaimsPrediction
	results     []storage.KalshiResult
}

func (s *claimsTestStore) RecordKalshiClaimsFetch(_ context.Context, f storage.KalshiClaimsFetch, values []storage.KalshiClaimsValue) (int, error) {
	s.fetches = append(s.fetches, f)
	added := 0
	for _, v := range values {
		i := slices.IndexFunc(s.values, func(old storage.KalshiClaimsValue) bool {
			return old.Kind == v.Kind && old.WeekEnding.Equal(v.WeekEnding)
		})
		if i >= 0 && s.values[i].Value == v.Value {
			continue
		}
		if i >= 0 && v.Kind == storage.KalshiClaimsAdvance {
			return added, storage.ErrInvalidKalshiRecord
		}
		if i >= 0 {
			s.values[i] = v
		} else {
			s.values = append(s.values, v)
		}
		added++
	}
	return added, nil
}

func (s *claimsTestStore) KalshiClaimsValues(_ context.Context, kind string, at time.Time) ([]storage.KalshiClaimsValue, error) {
	out := []storage.KalshiClaimsValue{}
	for _, v := range s.values {
		if v.Kind == kind && !v.ObservedAt.After(at) {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b storage.KalshiClaimsValue) int { return a.WeekEnding.Compare(b.WeekEnding) })
	return out, nil
}

func (s *claimsTestStore) RecordKalshiClaimsPrediction(_ context.Context, p storage.KalshiClaimsPrediction) (storage.KalshiClaimsPrediction, error) {
	p.RecordedAt = time.Now().UTC()
	s.predictions = append(s.predictions, p)
	return p, nil
}

func (s *claimsTestStore) KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error) {
	return s.predictions, nil
}

func (s *claimsTestStore) KalshiClaimsResults(context.Context, time.Time) ([]storage.KalshiResult, error) {
	return s.results, nil
}

func saturday(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func claimsRules(floor int64, week time.Time) string {
	return fmt.Sprintf("If there are at least %s seasonally adjusted initial jobless claims for the week ending %s, then the market resolves to Yes.", commas(floor), week.Format("Jan 2, 2006"))
}

func eventTicker(release time.Time) string {
	return ClaimsSeries + "-" + strings.ToUpper(release.In(newYork).Format("06Jan02"))
}

func claimsMarketJSON(week, closeTime time.Time, floor int64, status, result, value string) map[string]any {
	event := eventTicker(closeTime)
	m := map[string]any{"ticker": fmt.Sprintf("%s-%d", event, floor), "event_ticker": event, "status": status, "close_time": closeTime.Format(time.RFC3339), "rules_primary": claimsRules(floor, week), "strike_type": "greater_or_equal", "floor_strike": floor, "result": result, "expiration_value": value}
	if status == "finalized" {
		m["settlement_ts"] = closeTime.Add(30 * time.Minute).Format(time.RFC3339)
	}
	return m
}

// claimsFixture serves Kalshi and DOL from one loopback server and returns a
// client whose journal is a fresh private directory.
func claimsFixture(t *testing.T, handler http.HandlerFunc) (*Client, string) {
	t.Helper()
	server := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	t.Cleanup(server.Close)
	root := filepath.Join(t.TempDir(), "journal")
	c, err := OpenClient(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = rewriteWeatherTransport{target, http.DefaultTransport}
	c.origin = server.URL + "/trade-api/v2"
	return c, root
}

func journalCount(t *testing.T, root string) int {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestClaimsTermsAndRelease(t *testing.T) {
	week := saturday(2026, 12, 5)
	closeTime := time.Date(2026, 12, 10, 13, 29, 0, 0, time.UTC)
	m := claimsMarket{Ticker: "KXJOBLESSCLAIMS-26DEC10-205000", EventTicker: "KXJOBLESSCLAIMS-26DEC10", StrikeType: "greater_or_equal", Floor: new(205000.0), Rules: claimsRules(205000, week), CloseTime: closeTime}
	got, floor, err := claimsTerms(m)
	if err != nil || !got.Equal(week) || floor != 205000 {
		t.Fatal(got, floor, err)
	}
	for name, change := range map[string]func(*claimsMarket){
		"other series":     func(m *claimsMarket) { m.EventTicker = "KXCPI-26DEC10" },
		"floor not text":   func(m *claimsMarket) { m.Floor = new(210000.0) },
		"between":          func(m *claimsMarket) { m.StrikeType = "between"; m.Cap = new(210000.0) },
		"fractional floor": func(m *claimsMarket) { m.Floor = new(205000.5) },
		"not a saturday":   func(m *claimsMarket) { m.Rules = strings.Replace(m.Rules, "Dec 5", "Dec 6", 1) },
		"week after close": func(m *claimsMarket) { m.CloseTime = week.Add(-time.Hour) },
	} {
		bad := m
		change(&bad)
		if _, _, err := claimsTerms(bad); !errors.Is(err, errUnsupportedClaims) {
			t.Error(name, err)
		}
	}
	if at, err := claimsRelease(closeTime); err != nil || !at.Equal(closeTime.Add(time.Minute)) {
		t.Fatal(at, err)
	}
	// Summer time: 08:29 New York is 12:29 UTC.
	if _, err := claimsRelease(time.Date(2026, 7, 9, 12, 29, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := claimsRelease(time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("a close that is not one minute before 08:30 New York was accepted")
	}
	if commas(1234567) != "1,234,567" || commas(205000) != "205,000" || commas(999) != "999" {
		t.Fatal("commas")
	}
	for _, bad := range []string{"", "193000", "19,3000", "-1", "1,000.5", " "} {
		if _, err := parseClaimsCount(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestClaimsProbabilityAndSigma(t *testing.T) {
	mean := math.Log(200000)
	// At least 200,000 means an unrounded figure of at least 199,500.
	want := 0.5 * math.Erfc((math.Log(199500)-mean)/0.05/math.Sqrt2)
	if got := claimsProbability(mean, 0.05, 200000); math.Abs(got-want) > 1e-12 || got <= 0.5 {
		t.Fatal(got, want)
	}
	if claimsProbability(mean, 0.05, 300000) > 1e-6 || claimsProbability(mean, 0.05, 100000) < 1-1e-6 {
		t.Fatal("tails")
	}
	// Alternating values give a known sample spread.
	window := []storage.KalshiClaimsValue{}
	for i := range 60 {
		v := int64(200000)
		if i%2 == 1 {
			v = 220000
		}
		window = append(window, storage.KalshiClaimsValue{WeekEnding: saturday(2025, 1, 4).AddDate(0, 0, 7*i), Value: v})
	}
	d := math.Log(220000.0 / 200000)
	// Changes alternate +d and -d: 59 changes, mean d/59.
	m := d / 59
	ss := 30*(d-m)*(d-m) + 29*(-d-m)*(-d-m)
	if got := claimsSigma(window); math.Abs(got-math.Sqrt(ss/58)) > 1e-12 {
		t.Fatal(got)
	}
	flat := slices.Clone(window)
	for i := range flat {
		flat[i].Value = 200000
	}
	if claimsSigma(flat) != claimsSigmaFloor {
		t.Fatal("floor")
	}
	// The window is the latest run of consecutive weeks before the target.
	gap := append(slices.Clone(window[:5]), window[7:]...)
	target := window[59].WeekEnding.AddDate(0, 0, 7)
	got, err := claimsSigmaWindow(gap, target, time.Now())
	if err != nil || len(got) != 53 || !got[0].WeekEnding.Equal(window[7].WeekEnding) {
		t.Fatal(len(got), err)
	}
	if _, err := claimsSigmaWindow(gap[:20], target, time.Now()); err == nil {
		t.Fatal("short history accepted")
	}
}

func TestCollectClaimsAdvanceKeepsResponsesAndChecksAgreement(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	week := saturday(2026, 12, 5)
	closeTime := time.Date(2026, 12, 10, 13, 29, 0, 0, time.UTC)
	markets := []map[string]any{
		claimsMarketJSON(week, closeTime, 190000, "finalized", "yes", "193,000"),
		claimsMarketJSON(week, closeTime, 205000, "finalized", "no", "193,000"),
		claimsMarketJSON(saturday(2026, 12, 12), closeTime.AddDate(0, 0, 7), 200000, "active", "", ""),
	}
	c, root := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/trade-api/v2/markets" || q.Get("series_ticker") != ClaimsSeries || q.Get("status") != "settled" || q.Get("min_close_ts") == "" {
			t.Error("unexpected request", r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"markets": markets, "cursor": ""})
	})
	s := &claimsTestStore{}
	n, err := c.CollectClaimsAdvance(context.Background(), s, now)
	if err != nil || n != 1 || len(s.values) != 1 {
		t.Fatal(n, err, s.values)
	}
	v := s.values[0]
	if v.Kind != storage.KalshiClaimsAdvance || !v.WeekEnding.Equal(week) || v.Value != 193000 || !v.ReleasedAt.Equal(closeTime.Add(time.Minute)) || v.SourceSHA256 != s.fetches[0].SHA256 {
		t.Fatal(v)
	}
	if journalCount(t, root) != 1 {
		t.Fatal("response not kept")
	}
	// Markets of one week that disagree are refused; so is a result that
	// contradicts the figure.
	markets[1]["expiration_value"] = "194,000"
	if _, err := c.CollectClaimsAdvance(context.Background(), &claimsTestStore{}, now); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatal(err)
	}
	markets[1]["expiration_value"] = "193,000"
	markets[1]["result"] = "yes"
	if _, err := c.CollectClaimsAdvance(context.Background(), &claimsTestStore{}, now); err == nil || !strings.Contains(err.Error(), "disagrees") {
		t.Fatal(err)
	}
	if journalCount(t, root) != 3 {
		t.Fatal("refused responses not kept")
	}
}

func dolXML(weeks []time.Time, values []string) string {
	var b strings.Builder
	b.WriteString(`<r539cyNational rundate="12/13/2026">`)
	for i, w := range weeks {
		fmt.Fprintf(&b, "<week><weekEnded>%s</weekEnded><InitialClaims><NSA>1</NSA><SF>100.0</SF><SA>%s</SA><SA4WK>1</SA4WK></InitialClaims><ContinuedClaims><SA>1</SA></ContinuedClaims></week>", w.Format("01/02/2006"), values[i])
	}
	b.WriteString(`</r539cyNational>`)
	return b.String()
}

func TestCollectClaimsHistoryPostsTheFormAndSkipsUnpublishedWeeks(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var weeks []time.Time
	var values []string
	for i := range 60 {
		weeks = append(weeks, saturday(2025, 11, 1).AddDate(0, 0, 7*i))
		values = append(values, commas(int64(200000+1000*i)))
	}
	values[59] = "&#160;" // published later
	c, root := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, err := url.ParseQuery(string(body))
		if r.Method != http.MethodPost || r.URL.Path != "/unemploy/wkclaims/report.asp" || err != nil || form.Get("level") != "us" || form.Get("filetype") != "xml" || form.Get("strtdate") != "2021" || form.Get("enddate") != "2026" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Error("unexpected DOL request", r.Method, r.URL, string(body))
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, dolXML(weeks, values))
	})
	s := &claimsTestStore{}
	n, err := c.CollectClaimsHistory(context.Background(), s, now)
	if err != nil || n != 59 || s.fetches[0].Source != storage.KalshiClaimsSourceDOL {
		t.Fatal(n, err)
	}
	if v := s.values[58]; v.Kind != storage.KalshiClaimsDOLRevised || v.Value != 258000 || !v.WeekEnding.Equal(weeks[58]) || !v.ReleasedAt.Equal(v.ObservedAt) {
		t.Fatal(v)
	}
	raw, err := os.ReadDir(root)
	if err != nil || len(raw) != 1 {
		t.Fatal(raw, err)
	}
	capture, err := os.ReadFile(filepath.Join(root, raw[0].Name()))
	if err != nil || !strings.Contains(string(capture), `"Form":"enddate=2026`) {
		t.Fatal("form not kept with the response", err)
	}
	// A report too short to set a spread is refused.
	values = values[:10]
	weeks = weeks[:10]
	if _, err := c.CollectClaimsHistory(context.Background(), &claimsTestStore{}, now); err == nil {
		t.Fatal("short report accepted")
	}
}

func TestPredictClaimsUsesOnlyReleasedValues(t *testing.T) {
	now := time.Now().UTC()
	week := saturday(now.Year(), now.Month(), now.Day())
	for week.Weekday() != time.Saturday || !week.Before(now) {
		week = week.AddDate(0, 0, -1)
	}
	closeTime := now.Add(48 * time.Hour).Truncate(time.Second)
	market := claimsMarketJSON(week, closeTime, 205000, "active", "", "")
	ticker := market["ticker"].(string)
	c, root := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/trade-api/v2/markets/"+ticker {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"market": market})
	})
	s := &claimsTestStore{}
	sha := strings.Repeat("a", 64)
	for i := range 120 {
		s.values = append(s.values, storage.KalshiClaimsValue{Kind: storage.KalshiClaimsDOLRevised, WeekEnding: week.AddDate(0, 0, -7*(i+2)), Value: int64(200000 + 2000*(i%3)), ReleasedAt: now.Add(-time.Hour), ObservedAt: now.Add(-time.Hour), SourceSHA256: sha})
	}
	if _, err := c.PredictClaims(context.Background(), s, ticker); !errors.Is(err, ErrNoPriorAdvance) {
		t.Fatal("forecast without the prior advance figure", err)
	}
	prior := storage.KalshiClaimsValue{Kind: storage.KalshiClaimsAdvance, WeekEnding: week.AddDate(0, 0, -7), Value: 200000, ReleasedAt: now.Add(-2 * time.Hour), ObservedAt: now.Add(-time.Hour), SourceSHA256: sha}
	s.values = append(s.values, prior)
	got, err := c.PredictClaims(context.Background(), s, ticker)
	if err != nil {
		t.Fatal(err)
	}
	if got.Benchmark == nil || got.Benchmark.Status != "missing" || got.ID != digest(got.Payload) {
		t.Fatal(got)
	}
	var p ClaimsPrediction
	if err := json.Unmarshal(got.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.ModelVersion != ClaimsModelVersion || p.Rule != ClaimsRule || p.PriorAdvance != 200000 || p.Floor != 205000 || p.SigmaWeeks != claimsSigmaWeeks || p.WeekEnding != week.Format(time.DateOnly) || len(p.Evidence) != 3 || p.Evidence[0].Source != "kalshi_market" {
		t.Fatal(p)
	}
	if want := claimsProbability(math.Log(200000), p.SigmaLog, 205000); got.Probability != want || want <= 0 || want >= 0.5 {
		t.Fatal(got.Probability, want)
	}
	if journalCount(t, root) != 3 {
		t.Fatal("market responses not kept")
	}
	// A closed market is refused before any model input is read.
	market["status"] = "closed"
	if _, err := c.PredictClaims(context.Background(), s, ticker); !errors.Is(err, errClaimsClosed) {
		t.Fatal(err)
	}
}

func TestOpenClaimsMarketsMarksRefusals(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	closeTime := time.Date(2026, 12, 17, 13, 29, 0, 0, time.UTC)
	ok := claimsMarketJSON(saturday(2026, 12, 12), closeTime, 200000, "active", "", "")
	other := claimsMarketJSON(saturday(2026, 12, 12), closeTime, 210000, "active", "", "")
	other["strike_type"] = "less"
	c, _ := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") != "open" {
			t.Error(r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"markets": []any{ok, other}})
	})
	got, err := c.OpenClaimsMarkets(context.Background(), now)
	if err != nil || len(got) != 2 || got[0].Skip != "" || got[1].Skip != errUnsupportedClaims.Error() {
		t.Fatal(got, err)
	}
	if got, _ := c.OpenClaimsMarkets(context.Background(), closeTime); got[0].Skip != errClaimsClosed.Error() {
		t.Fatal(got)
	}
}

func TestClaimsCalibrationKeepsTheTwoReportsApart(t *testing.T) {
	at := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prediction := func(id, ticker string, p float64, recorded time.Duration) storage.KalshiClaimsPrediction {
		return storage.KalshiClaimsPrediction{ID: id, MarketTicker: ticker, ModelVersion: ClaimsModelVersion, AsOf: at.Add(-72 * time.Hour), RecordedAt: at.Add(-72*time.Hour + recorded), CloseTime: at.Add(-24 * time.Hour), Probability: p}
	}
	result := func(ticker, outcome string) storage.KalshiResult {
		r := storage.KalshiResult{MarketTicker: ticker, Outcome: outcome, SettledAt: at.Add(-23 * time.Hour), ObservedAt: at.Add(-22 * time.Hour)}
		if outcome == storage.KalshiOutcomeUnscored {
			r.Reason = "voided"
		}
		return r
	}
	s := &claimsTestStore{
		predictions: []storage.KalshiClaimsPrediction{prediction("a", "A", 0.8, 0), prediction("a2", "A", 0.1, time.Hour), prediction("b", "B", 0.3, 0), prediction("c", "C", 0.5, 0), prediction("d", "D", 0.5, 0)},
		results:     []storage.KalshiResult{result("A", storage.KalshiOutcomeYes), result("B", storage.KalshiOutcomeNo), result("C", storage.KalshiOutcomeUnscored)},
	}
	for i := range 200 {
		s.values = append(s.values, storage.KalshiClaimsValue{Kind: storage.KalshiClaimsDOLRevised, WeekEnding: saturday(2023, 1, 7).AddDate(0, 0, 7*i), Value: int64(200000 + 3000*(i%4)), ObservedAt: at.Add(-time.Hour), ReleasedAt: at.Add(-time.Hour)})
	}
	r, err := CalibrateClaims(context.Background(), s, at)
	if err != nil {
		t.Fatal(err)
	}
	f := r.Forecasts
	// A scores its earliest prediction (0.8, yes); B is 0.3, no.
	if f.Predictions != 4 || f.Settled != 2 || f.Unscored != 1 || f.Pending != 1 || f.BrierScore == nil || math.Abs(*f.BrierScore-(0.04+0.09)/2) > 1e-12 || f.Buckets[8].Count != 1 || f.Buckets[3].Count != 1 {
		t.Fatal(f)
	}
	h := r.SourceHistory
	// 200 weeks: the first 52 changes only set the spread, so weeks 53 to
	// 199 are replayed, at most claimsSourceWeeks of them, 11 thresholds each.
	if !h.Revised || h.Source != storage.KalshiClaimsSourceDOL || h.Weeks != 147 || h.Markets != 147*11 || h.BrierScore == nil || h.LastWeek != s.values[199].WeekEnding.Format(time.DateOnly) {
		t.Fatal(h.Weeks, h.Markets, h.FirstWeek, h.LastWeek)
	}
	total := 0
	for _, b := range h.Buckets {
		total += b.Count
	}
	if total != h.Markets {
		t.Fatal("buckets do not hold every replayed market")
	}
	empty, err := CalibrateClaims(context.Background(), &claimsTestStore{}, at)
	if err != nil || empty.Forecasts.BrierScore != nil || empty.SourceHistory.BrierScore != nil || empty.SourceHistory.Weeks != 0 || len(empty.SourceHistory.Buckets) != 10 {
		t.Fatal(empty, err)
	}
}

// Kalshi's markets before 2026-12-03 named no seasonal adjustment, and some
// closed five minutes before the release. Each is skipped; the week the rule
// covers is still stored.
func TestCollectClaimsAdvanceSkipsMarketsOutsideTheRule(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	week := saturday(2026, 12, 5)
	closeTime := time.Date(2026, 12, 10, 13, 29, 0, 0, time.UTC)
	unadjusted := claimsMarketJSON(saturday(2026, 11, 21), time.Date(2026, 11, 25, 13, 29, 0, 0, time.UTC), 225000, "finalized", "no", "189,000")
	unadjusted["rules_primary"] = "If there are at least 225,000 initial jobless claims for the week ending Nov 21, 2026, then the market resolves to Yes."
	early := claimsMarketJSON(saturday(2026, 10, 31), time.Date(2026, 11, 5, 13, 25, 0, 0, time.UTC), 190000, "finalized", "no", "189000")
	markets := []map[string]any{unadjusted, early, claimsMarketJSON(week, closeTime, 190000, "finalized", "yes", "193,000")}
	c, _ := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"markets": markets, "cursor": ""})
	})
	s := &claimsTestStore{}
	n, err := c.CollectClaimsAdvance(context.Background(), s, now)
	if err != nil || n != 1 || len(s.values) != 1 || !s.values[0].WeekEnding.Equal(week) {
		t.Fatal(n, err, s.values)
	}
}
