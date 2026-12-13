package kalshi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type historyFakeMarket struct {
	ticker, event, result string
	close                 time.Time
	bid, ask              string
}

// historyFake serves KXHIGHCHI and KXHIGHNY: settled markets on /markets and
// /historical/markets, and hourly candles on both candlestick routes, in the
// two price formats Kalshi uses. The first candlestick request answers 429.
func historyFake(t *testing.T, live, archive []historyFakeMarket) (*httptest.Server, map[string]int) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	limited := false
	find := func(ticker string) (historyFakeMarket, bool) {
		for _, m := range append(append([]historyFakeMarket{}, live...), archive...) {
			if m.ticker == ticker {
				return m, true
			}
		}
		return historyFakeMarket{}, false
	}
	page := func(series string, markets []historyFakeMarket) string {
		rows := []string{}
		old := strings.TrimPrefix(series, "KX") + "-"
		for _, m := range markets {
			if strings.HasPrefix(m.ticker, series+"-") || strings.HasPrefix(m.ticker, old) {
				rows = append(rows, fmt.Sprintf(`{"ticker":%q,"event_ticker":%q,"title":"High","status":"finalized","close_time":%q,"result":%q,"settlement_ts":%q,"last_price_dollars":"0.9900"}`, m.ticker, m.event, m.close.Format(time.RFC3339), m.result, m.close.Add(6*time.Hour).Format(time.RFC3339Nano)))
			}
		}
		return `{"markets":[` + strings.Join(rows, ",") + `],"cursor":""}`
	}
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("sent authorization")
		}
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		path, q := r.URL.Path, r.URL.Query()
		switch {
		case strings.HasSuffix(path, "/candlesticks"):
			mu.Lock()
			first := !limited
			limited = true
			mu.Unlock()
			if first {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			parts := strings.Split(path, "/")
			m, ok := find(parts[len(parts)-2])
			archived := strings.HasPrefix(path, "/historical/")
			if !ok || archived == strings.HasPrefix(path, "/series/") || q.Get("period_interval") != "60" || q.Get("end_ts") != strconv.FormatInt(m.close.Unix(), 10) || q.Get("start_ts") != strconv.FormatInt(m.close.Add(-25*time.Hour).Unix(), 10) {
				t.Errorf("unexpected candle request %s", r.URL)
				http.NotFound(w, r)
				return
			}
			rows := []string{}
			for _, before := range []time.Duration{3 * time.Hour, 2 * time.Hour, 0} {
				end := m.close.Add(-before).Unix()
				if archived {
					rows = append(rows, fmt.Sprintf(`{"end_period_ts":%d,"price":{"close":null},"yes_bid":{"close":%q},"yes_ask":{"close":%q}}`, end, m.bid, m.ask))
				} else {
					rows = append(rows, fmt.Sprintf(`{"end_period_ts":%d,"yes_bid":{"close_dollars":%q},"yes_ask":{"close_dollars":%q}}`, end, m.bid, m.ask))
				}
			}
			fmt.Fprintf(w, `{"candlesticks":[%s]}`, strings.Join(rows, ","))
		case strings.HasPrefix(path, "/series/"):
			series := strings.TrimPrefix(path, "/series/")
			fmt.Fprintf(w, `{"series":{"ticker":%q,"category":"Climate and Weather","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://weather.test"}]}}`, series)
		case path == "/markets":
			if q.Get("status") != "settled" {
				t.Error("live markets read without status=settled")
			}
			_, _ = w.Write([]byte(page(q.Get("series_ticker"), live)))
		case path == "/historical/markets":
			_, _ = w.Write([]byte(page(q.Get("series_ticker"), archive)))
		default:
			http.NotFound(w, r)
		}
	})))
	t.Cleanup(s.Close)
	return s, asked
}

func TestCheckLongshotHistoryReplaysSettledMarkets(t *testing.T) {
	historyBackoff = time.Millisecond
	t.Cleanup(func() { historyBackoff = 2 * time.Second })
	recent := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	old := time.Date(2021, 8, 20, 5, 0, 0, 0, time.UTC)
	live := []historyFakeMarket{
		{ticker: "KXHIGHCHI-26DEC10-T50", event: "KXHIGHCHI-26DEC10", result: "no", close: recent, bid: "0.0300", ask: "0.0500"},
		{ticker: "KXHIGHNY-26DEC10-B40.5", event: "KXHIGHNY-26DEC10", result: "yes", close: recent, bid: "0.4000", ask: "0.4500"},
	}
	archive := []historyFakeMarket{
		{ticker: "HIGHCHI-21AUG19-T81", event: "HIGHCHI-21AUG19", result: "yes", close: old, bid: "0.03", ask: "0.05"},
		{ticker: "HIGHCHI-16AUG19-T81", event: "HIGHCHI-16AUG19", result: "no", close: old.AddDate(-5, 0, 0), bid: "0.03", ask: "0.05"},
	}
	s, asked := historyFake(t, live, archive)
	c, journal := collectClient(t, s.URL)
	recipe, err := HistoryCheckRecipe("kalshi-longshot-v1")
	if err != nil {
		t.Fatal(err)
	}
	if byID, err := HistoryCheckRecipe(recipe.identity); err != nil || byID.identity != recipe.identity {
		t.Fatal(byID, err)
	}
	if _, err := HistoryCheckRecipe("kalshi-weather-maker-v1"); err == nil {
		t.Fatal("history check accepted the maker recipe")
	}
	store := storage.NewMemory()
	clock := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	opts := HistoryCheckOptions{Since: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC), Until: clock, OpeningCashMicros: 1000 * dollarMicros, Now: func() time.Time { return clock }}
	r, err := c.CheckLongshotHistory(context.Background(), store, recipe, opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != "dropped" || r.Reason != "it returned $-9.46 after taker fees over 2 fills" || r.QualificationCredit || r.EvidenceClass != HistoryCheckEvidenceClass || !strings.Contains(r.Statement, "earns no credit") || r.CostAssumption == "" {
		t.Fatalf("%+v", r)
	}
	if len(r.Markets) != 3 || r.Totals.Markets != 3 || r.Totals.Fills != 2 || r.Reasons["no_longshot"] != 1 {
		t.Fatalf("markets %+v reasons %v", r.Markets, r.Reasons)
	}
	oldMarket := r.Markets[0]
	if oldMarket.Ticker != "KXHIGHCHI-21AUG19-T81" || oldMarket.SourceTicker != "HIGHCHI-21AUG19-T81" || oldMarket.EventTicker != "KXHIGHCHI-21AUG19" || oldMarket.Route != "archive" || oldMarket.Candles != 3 {
		t.Fatalf("%+v", oldMarket)
	}
	// The recipe bid 96 cents post-only; the check fills it at the 97-cent
	// ask with Kalshi's cent-rounded taker fee.
	want := HistoryFill{DecidedAt: old.Add(-3 * time.Hour), Reason: "longshot_faded_maker", Side: "no", YesBidMicros: 30000, YesAskMicros: 50000, RecipeLimit: "0.960000", PostOnly: true, PriceMicros: 970000, Contracts: 10, CostMicros: 9700000, FeeMicros: 30000, PayoutMicros: 0, NetMicros: -9730000}
	if oldMarket.Fill == nil || *oldMarket.Fill != want || oldMarket.Reason != "longshot_faded_maker" {
		t.Fatalf("%+v", oldMarket.Fill)
	}
	win := r.Markets[1]
	if win.Ticker != "KXHIGHCHI-26DEC10-T50" || win.Route != "live" || win.Fill == nil || win.Fill.PayoutMicros != 10*dollarMicros || win.Fill.NetMicros != 270000 {
		t.Fatalf("%+v", win)
	}
	if r.ByYear["2021"].NetMicros != -9730000 || r.ByYear["2026"].NetMicros != 270000 || r.ByCategory["Climate and Weather"].Fills != 2 || r.Totals.NetMicros != -9460000 {
		t.Fatalf("%+v %+v", r.ByYear, r.ByCategory)
	}
	if r.ClosingCashMicros != opts.OpeningCashMicros+r.Totals.NetMicros {
		t.Fatal(r.ClosingCashMicros)
	}
	if r.Score.Runs != 1 || r.Score.Moments != nil || r.Score.DeflatedSharpe.Reason != "too_few_fills" {
		t.Fatalf("%+v", r.Score)
	}
	if asked["/historical/markets/HIGHCHI-16AUG19-T81/candlesticks"] != 0 || asked["/series/KXHIGHCHI/markets/KXHIGHCHI-26DEC10-T50/candlesticks"] != 1 {
		t.Fatal("candles outside the window or the wrong route", asked)
	}
	stored, ok, err := store.KalshiHistoryCheck(context.Background(), r.ID)
	if err != nil || !ok || stored.Verdict != "dropped" || stored.Sharpe != nil {
		t.Fatal(stored, ok, err)
	}
	var back HistoryCheckRecord
	if err := json.Unmarshal([]byte(stored.Record), &back); err != nil || back.ID != r.ID || len(back.Markets) != 3 {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(journal)
	if err != nil || len(entries) != r.Requests || r.Requests != 2+4+3+1 {
		t.Fatal("every response, the 429 included, is journalled", len(entries), r.Requests, err)
	}
}

func TestCheckLongshotHistoryRecordsAFailedRun(t *testing.T) {
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.NotFoundHandler()))
	t.Cleanup(s.Close)
	c, _ := collectClient(t, s.URL)
	recipe, err := DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewMemory()
	clock := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	r, err := c.CheckLongshotHistory(context.Background(), store, recipe, HistoryCheckOptions{Since: clock.AddDate(-1, 0, 0), Until: clock, OpeningCashMicros: dollarMicros, Now: func() time.Time { return clock }})
	if err != nil || r.Verdict != "failed" || !strings.Contains(r.Reason, "HTTP 404") {
		t.Fatal(r.Verdict, r.Reason, err)
	}
	search, err := store.KalshiHistoryCheckSearch(context.Background())
	if err != nil || search.Runs != 1 || len(search.Sharpes) != 0 {
		t.Fatal(search, err)
	}
	if _, err := NewClient().CheckLongshotHistory(context.Background(), store, recipe, HistoryCheckOptions{}); err == nil {
		t.Fatal("ran without a journal")
	}
}

func historyFilled(i int, net int64) HistoryMarket {
	return HistoryMarket{Ticker: fmt.Sprintf("KXHIGHCHI-E%d-T1", i), EventTicker: fmt.Sprintf("KXHIGHCHI-E%d", i), Category: "Climate and Weather", CloseTime: time.Date(2024+i%2, 1, 1, 0, 0, 0, 0, time.UTC), Reason: "longshot_faded_taker", Fill: &HistoryFill{Contracts: 10, CostMicros: 9500000, FeeMicros: 40000, PayoutMicros: 9540000 + net, NetMicros: net}}
}

func TestScoreHistoryDeflatesByEveryRunAndOnlyFilters(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	identity := strings.Repeat("ab", 32)
	at := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	for i, sharpe := range []float64{0.9, -0.4} {
		id := newHistoryCheckID(identity, at)
		if err := store.StartKalshiHistoryCheck(ctx, storage.KalshiHistoryCheckRun{ID: id, RecipeIdentity: identity, StartedAt: at}); err != nil {
			t.Fatal(err)
		}
		raw := fmt.Sprintf(`{"n":%d}`, i)
		sum := sha256.Sum256([]byte(raw))
		if err := store.RecordKalshiHistoryCheck(ctx, storage.KalshiHistoryCheck{ID: id, RecipeIdentity: identity, Verdict: "dropped", Sharpe: &sharpe, Record: raw, SHA256: hex.EncodeToString(sum[:]), FinishedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	// A third run started and never finished still counts.
	if err := store.StartKalshiHistoryCheck(ctx, storage.KalshiHistoryCheckRun{ID: newHistoryCheckID(identity, at), RecipeIdentity: identity, StartedAt: at}); err != nil {
		t.Fatal(err)
	}
	recipe, _ := DefaultLongshotRecipe()
	r := HistoryCheckRecord{Recipe: recipe.Spec()}
	for i := range 60 {
		net := int64(600000)
		if i%20 == 0 {
			net = -9540000
		}
		r.Markets = append(r.Markets, historyFilled(i, net))
	}
	r.Markets = append(r.Markets, HistoryMarket{Ticker: "KXHIGHCHI-X-T1", EventTicker: "KXHIGHCHI-X", Category: "Climate and Weather", CloseTime: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), Reason: "no_longshot"})
	if err := scoreHistory(ctx, store, &r); err != nil {
		t.Fatal(err)
	}
	if r.Verdict != "passed_filter" || !strings.Contains(r.Reason, "earns no credit") || r.FilledEvents != 60 || r.Totals.Markets != 61 || r.Totals.Fills != 60 || r.Totals.Wins != 57 {
		t.Fatalf("%s %s %+v", r.Verdict, r.Reason, r.Totals)
	}
	if r.ByYear["2024"].Fills+r.ByYear["2025"].Fills != 60 || r.Reasons["no_longshot"] != 1 {
		t.Fatal(r.ByYear, r.Reasons)
	}
	if r.Score.Runs != 3 || r.Score.Moments == nil || r.Score.Moments.N != 60 || r.Score.DeflatedSharpe.Value == nil {
		t.Fatalf("%+v", r.Score)
	}
	deflated := *r.Score.DeflatedSharpe.Value
	// The same returns scored as the first run are not deflated.
	first := HistoryCheckRecord{Recipe: r.Recipe, Markets: r.Markets}
	if err := scoreHistory(ctx, storage.NewMemory(), &first); err != nil || first.Score.Runs != 0 || *first.Score.DeflatedSharpe.Value <= deflated {
		t.Fatal("more runs must lower the score", first.Score, deflated, err)
	}
	few := HistoryCheckRecord{Recipe: r.Recipe, Markets: r.Markets[:59]}
	if err := scoreHistory(ctx, store, &few); err != nil || few.Verdict != "dropped" || few.Reason != "it filled in 59 events; its evaluation needs 60" {
		t.Fatal(few.Verdict, few.Reason, err)
	}
	none := HistoryCheckRecord{Recipe: r.Recipe, Markets: r.Markets[60:]}
	if err := scoreHistory(ctx, store, &none); err != nil || none.Verdict != "dropped" || none.Reason != "it never filled in 1 settled markets" {
		t.Fatal(none.Verdict, none.Reason, err)
	}
}

func TestScopedTickerAddsTheKXPrefix(t *testing.T) {
	for _, c := range []struct {
		series, ticker, want string
		ok                   bool
	}{
		{"KXHIGHCHI", "KXHIGHCHI-26DEC10-T50", "KXHIGHCHI-26DEC10-T50", true},
		{"KXHIGHCHI", "HIGHCHI-21AUG19-T81", "KXHIGHCHI-21AUG19-T81", true},
		{"KXHIGHCHI", "HIGHCHIX-21AUG19-T81", "", false},
		{"INXU", "INXU-21", "INXU-21", true},
	} {
		if got, ok := scopedTicker(c.series, c.ticker); got != c.want || ok != c.ok {
			t.Error(c, got, ok)
		}
	}
}

func TestHistoryFeeRoundsUpToTheCent(t *testing.T) {
	one := big.NewRat(1, 1)
	if got := historyFee(970000, 10, one); got != 30000 {
		t.Fatal(got)
	}
	if got := historyFee(500000, 1, one); got != 20000 { // 0.0175 -> 0.02
		t.Fatal(got)
	}
}
