package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// TestWebKalshiFixture writes the answers the Kalshi tab reads to
// web/src/sections/testdata/kalshi.json and what the terminal app makes of
// them to kalshi-rows.json: each table's columns, rows, head and empty text,
// each row's opened detail, and the calibration page. The web app's tests
// expect the same text from Kalshi › Markets, Forecasts, Calibration, Book and
// Opportunities. Run with UPDATE_WEB_FIXTURES=1 to rewrite them. Times are
// written in UTC, and the web test reads them in UTC too.
func TestWebKalshiFixture(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })

	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	at := now.Add(-26 * time.Hour)
	yes, no := true, false
	brier, brierNo := 0.04, 0.5625
	settled := at.Add(time.Hour)
	markets := service.KalshiMarkets{Total: 3, Markets: []service.KalshiMarketView{
		{Ticker: "KXHIGHNY-26DEC14-T40", SeriesTicker: "KXHIGHNY", EventTicker: "KXHIGHNY-26DEC14", Title: "  NYC high\tabove 40 ", Status: "open", CloseTime: "2026-12-14T05:00:00Z", ExpirationTime: "2026-12-15T05:00:00Z", ResolutionSource: "NWS Central Park", ObservedAt: at, SHA256: strings.Repeat("b", 64)},
		{Ticker: "KXHIGHCHI-26DEC14-T30", SeriesTicker: "KXHIGHCHI", EventTicker: "KXHIGHCHI-26DEC14", Title: "Chicago high above 30", Status: "closed", CloseTime: "soon", ExpirationTime: "later", ResolutionSource: "NWS O'Hare", ObservedAt: at.Add(-time.Hour), SHA256: strings.Repeat("c", 64)},
	}}
	forecasts := service.KalshiForecasts{Total: 4, Forecasts: []service.KalshiForecastView{
		{ID: "p3", MarketTicker: "KXHIGHNY-26DEC14-T40", ModelVersion: kalshi.WeatherModelVersion, AsOf: at, CloseTime: at.Add(time.Hour), RecordedAt: at, Probability: 0.3},
		{ID: "p2", MarketTicker: "KXOLD-1", ModelVersion: kalshi.WeatherModelVersionV2, AsOf: at, CloseTime: at, RecordedAt: at.Add(-time.Hour), Probability: 0.8, Settled: true, Yes: &yes, SettledAt: &settled, Brier: &brier},
		{ID: "p1", MarketTicker: "KXOLD-2", ModelVersion: kalshi.WeatherModelVersion, AsOf: at, CloseTime: at, RecordedAt: at.Add(-2 * time.Hour), Probability: 0.75, Settled: true, Yes: &no, SettledAt: &settled, Brier: &brierNo},
	}}
	mean, observed := 0.05, 0.0
	calibration := []*kalshi.WeatherCalibration{
		{ModelVersion: kalshi.WeatherModelVersion, AsOf: at, Predictions: 12, Settled: 9, Pending: 3, BrierScore: &brier, Buckets: []kalshi.CalibrationBucket{
			{Lower: 0, Upper: 0.1, Count: 4, MeanProbability: &mean, ObservedFrequency: &observed},
			{Lower: 0.1, Upper: 0.2, Count: 0},
			{Lower: 0.9, Upper: 1, Count: 1}}},
		nil,
	}
	book := service.KalshiBookView{Kind: kalshi.PaperBookKind, BookID: "weather", Version: 9, Paused: true, InitialMicros: 1000000000, UnallocatedMicros: 899999999, Sleeves: []service.KalshiSleeveView{
		{ID: "rehearsal-weather", Label: "rehearsal", Recipe: strings.Repeat("a", 64), CapitalMicros: 100000000, Credit: "none: a rehearsal sleeve earns no credit", CashMicros: 99400000, FeesMicros: 20000, PayoutMicros: 1000000, ReservedMicros: 800000,
			Positions:   map[string]int64{"KXHIGHNY-26DEC14-T40": 3, "KXA": 1},
			Intents:     []service.KalshiIntentView{{ID: "q1", MarketTicker: "KXHIGHNY-26DEC14-T41", Side: "yes", Action: "buy", Limit: "0.40", Contracts: 2, PostOnly: true, Active: true, At: at, ExpiresAt: at.Add(time.Hour)}, {ID: "q2", MarketTicker: "KXA", Side: "no", Action: "sell", Limit: "0.10", Contracts: 1, At: at, ExpiresAt: at.Add(2 * time.Hour)}},
			Fills:       []service.KalshiFillView{{OrderID: "o1", MarketTicker: "KXHIGHNY-26DEC14-T40", Side: "yes", Action: "buy", Contracts: 3, PriceMicros: 600000, FeeMicros: 20000, At: at}},
			Settlements: []service.KalshiSettlementView{{MarketTicker: "KXOLD-1", Yes: true, SettledAt: settled, At: settled}, {MarketTicker: "KXOLD-2", SettledAt: settled, At: settled}}},
		{ID: "credited", Label: "credited", EarnsCredit: true, Credit: "earns credit", CapitalMicros: 250000000, CashMicros: 250000000},
	}}
	opportunities := service.KalshiOpportunities{Opportunities: []storage.KalshiOpportunity{
		{ID: "op1", RecipeLabel: "kalshi-bucket-arb-v1", EventTicker: "KXEV-1", Side: "yes", Markets: 2, AsOf: at, Sets: 2, TakenSets: 2, CostMicros: 1900000, FeeMicros: 30000, PayoutMicros: 2000000, EdgeMicros: 70000, MarginMicros: 20000, Reason: "taken", Legs: `[{"market_ticker":"KXEV-1-A"}]`},
		{ID: "op2", RecipeLabel: "kalshi-bucket-arb-v1", EventTicker: "KXEV-2", Side: "no", Markets: 3, AsOf: at.Add(-time.Hour), Sets: 1, CostMicros: 2900000, FeeMicros: 40000, PayoutMicros: 3000000, EdgeMicros: 60000, MarginMicros: 100000, Reason: "below margin", Legs: `[]`},
	}}

	toneName := map[tone]string{toneNone: "none", toneDim: "dim", toneGood: "good", toneBad: "bad", toneWarn: "warn"}
	space := regexp.MustCompile(`\s+`)
	normal := func(lines []string) []string {
		out := []string{}
		for _, l := range lines {
			if l = strings.TrimSpace(space.ReplaceAllString(ansi.Strip(l), " ")); l != "" {
				out = append(out, l)
			}
		}
		return out
	}
	type cell struct {
		Text string   `json:"text"`
		Tone string   `json:"tone"`
		Num  *float64 `json:"num,omitempty"`
	}
	type row struct {
		Key    string   `json:"key"`
		Cells  []cell   `json:"cells"`
		Detail []string `json:"detail"`
	}
	type table struct {
		Columns []string `json:"columns"`
		Head    []string `json:"head"`
		Empty   string   `json:"empty"`
		Rows    []row    `json:"rows"`
	}
	paneOf := func(p tuiPane, timeColumn int) table {
		out := table{Empty: p.empty, Rows: []row{}, Columns: []string{}}
		for _, c := range p.columns {
			out.Columns = append(out.Columns, c.title)
		}
		if p.head != nil {
			out.Head = normal(p.head(1000))
		}
		for _, r := range p.rows {
			got := row{Key: r.key}
			for i, c := range r.cells {
				if i == timeColumn { // the browser writes a time in its own style
					c.text = ""
				}
				one := cell{Text: c.text, Tone: toneName[c.tone]}
				if c.numeric {
					one.Num = &c.num
				}
				got.Cells = append(got.Cells, one)
			}
			got.Detail = normal(r.detail(1000))
			out.Rows = append(out.Rows, got)
		}
		return out
	}
	calibrationLines := normal(kalshiCalibrationLines(kalshi.WeatherModelVersion, calibration, 1000))
	expected := map[string]any{
		"markets":       paneOf(kalshiMarketsPane(markets), 2),
		"forecasts":     paneOf(kalshiForecastsPane(forecasts), 0),
		"book":          paneOf(kalshiBookPane(book), -1),
		"opportunities": paneOf(kalshiOpportunitiesPane(opportunities.Opportunities), 0),
		"calibration":   calibrationLines,
		"now":           now,
	}
	input := map[string]any{"markets": markets, "forecasts": forecasts, "calibration": calibration, "book": book, "opportunities": opportunities}

	for name, value := range map[string]any{"kalshi.json": input, "kalshi-rows.json": expected} {
		want, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join("..", "..", "web", "src", "sections", "testdata", name)
		if os.Getenv("UPDATE_WEB_FIXTURES") != "" {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebKalshiFixture ./internal/cli", name)
		}
	}
}
