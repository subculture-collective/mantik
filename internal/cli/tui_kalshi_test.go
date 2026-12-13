package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func kalshiFixtures(paused *bool) map[string]any {
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	yes, brier := true, 0.04
	settled := at.Add(time.Hour)
	book := func() service.KalshiBookView {
		return service.KalshiBookView{Kind: kalshi.PaperBookKind, BookID: "weather", Version: 9, Paused: *paused, InitialMicros: 1000000000, UnallocatedMicros: 900000000, Sleeves: []service.KalshiSleeveView{{
			ID: "rehearsal-weather", Label: "rehearsal", Recipe: strings.Repeat("a", 64), CapitalMicros: 100000000, Credit: "none: a rehearsal sleeve earns no credit", CashMicros: 99400000, FeesMicros: 20000, PayoutMicros: 1000000,
			Positions:   map[string]int64{"KXHIGHNY-26DEC14-T40": 3},
			Intents:     []service.KalshiIntentView{{ID: "q1", MarketTicker: "KXHIGHNY-26DEC14-T41", Side: "yes", Action: "buy", Limit: "0.40", Contracts: 2, PostOnly: true, Active: true, At: at, ExpiresAt: at.Add(time.Hour)}},
			Fills:       []service.KalshiFillView{{OrderID: "o1", MarketTicker: "KXHIGHNY-26DEC14-T40", Side: "yes", Action: "buy", Contracts: 3, PriceMicros: 600000, FeeMicros: 20000, At: at}},
			Settlements: []service.KalshiSettlementView{{MarketTicker: "KXOLD-1", Yes: true, SettledAt: settled, At: settled}}}}}
	}
	return map[string]any{
		"/v1/kalshi/markets": service.KalshiMarkets{Total: 1, Markets: []service.KalshiMarketView{{Ticker: "KXHIGHNY-26DEC14-T40", SeriesTicker: "KXHIGHNY", EventTicker: "KXHIGHNY-26DEC14", Title: "NYC high above 40", Status: "open", CloseTime: "2026-12-14T05:00:00Z", ObservedAt: at, SHA256: strings.Repeat("b", 64)}}},
		"/v1/kalshi/forecasts": service.KalshiForecasts{Total: 2, Forecasts: []service.KalshiForecastView{
			{ID: "p2", MarketTicker: "KXHIGHNY-26DEC14-T40", ModelVersion: kalshi.WeatherModelVersion, AsOf: at, CloseTime: at.Add(time.Hour), RecordedAt: at, Probability: 0.3},
			{ID: "p1", MarketTicker: "KXOLD-1", ModelVersion: kalshi.WeatherModelVersion, AsOf: at, CloseTime: at, RecordedAt: at.Add(-time.Hour), Probability: 0.8, Settled: true, Yes: &yes, SettledAt: &settled, Brier: &brier}}},
		"/v1/kalshi/calibration": kalshi.WeatherCalibration{ModelVersion: kalshi.WeatherModelVersion, AsOf: at, Predictions: 2, Settled: 1, Pending: 1, BrierScore: &brier},
		"/v1/kalshi/opportunities": map[string]any{"opportunities": []storage.KalshiOpportunity{{ID: "op1", RecipeLabel: "kalshi-bucket-arb-v1", EventTicker: "KXEV-1", Side: "yes", Markets: 2, AsOf: at, Sets: 2,
			CostMicros: 1900000, FeeMicros: 30000, PayoutMicros: 2000000, EdgeMicros: 70000, MarginMicros: 20000, Reason: "taken", TakenSets: 2, Legs: `[{"market_ticker":"KXEV-1-A"}]`}}},
		"/v1/kalshi/book": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(book()) }),
		"/v1/kalshi/book/pause": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || *paused {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"the book is already in that state"}`))
				return
			}
			*paused = true
			_ = json.NewEncoder(w).Encode(book())
		}),
	}
}

func TestTUIKalshiViews(t *testing.T) {
	paused := false
	m := testTUI(t, tuiService(t, kalshiFixtures(&paused)))
	m.do(m.goTo("kalshi", "markets"))
	wantOnScreen(t, m, "KXHIGHNY-26DEC14-T40", "open", "1 market collected")
	m.do(m.goTo("kalshi", "forecasts"))
	wantOnScreen(t, m, "KXOLD-1", "yes", "0.040", "pending", "1 settled of the 2 listed")
	m.do(m.goTo("kalshi", "calibration"))
	wantOnScreen(t, m, kalshi.WeatherModelVersion, "Brier score", "0.0400", "not in the portfolio totals or the SPY comparison")
	m.do(m.goTo("kalshi", "opportunities"))
	wantOnScreen(t, m, "KXEV-1", "taken", "$0.07")
	m.do(m.goTo("kalshi", "book"))
	wantOnScreen(t, m, "rehearsal-weather", "rehearsal", "running", "not in the portfolio totals", "$1000.00")
	m.press("enter")
	wantOnScreen(t, m, "none: a rehearsal sleeve earns no credit", "KXHIGHNY-26DEC14-T40", "maker quote", "KXOLD-1 settled yes", "fee $0.02")

	m.press("esc", "p")
	wantOnScreen(t, m, "Pause the Kalshi book?")
	m.press("n")
	if paused {
		t.Fatal("paused without a yes")
	}
	m.press("p", "y")
	if !paused {
		t.Fatal("the service was not asked to pause")
	}
	wantOnScreen(t, m, "paused: no new orders or quotes")
	m.press("p", "y")
	wantOnScreen(t, m, "Nothing to do")
}

func TestTUIKalshiMissingBook(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.do(m.goTo("kalshi", "book"))
	wantOnScreen(t, m, "No Kalshi paper book is set up")
}

func TestKalshiMoney(t *testing.T) {
	for micros, want := range map[int64]string{0: "$0.00", 70000: "$0.07", 600000: "$0.60", 1234567: "$1.234567", -1500000: "-$1.50", 1000000000: "$1000.00"} {
		if got := kalshiMoney(micros); got != want {
			t.Errorf("%d: %q, want %q", micros, got, want)
		}
	}
}
