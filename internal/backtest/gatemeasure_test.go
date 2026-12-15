package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

func page(start, end, token string, next *string, at time.Time, records ...alpacarecord.CorporateActionRecord) alpacarecord.CorporateActionSnapshot {
	state := "terminal_page_only"
	if next != nil && *next != "" {
		state = "more_pages_unavailable"
	}
	return alpacarecord.CorporateActionSnapshot{CaptureID: "p" + start + token, Contract: alpacarecord.CorporateActionContract, Symbols: []string{"XYZ"}, Start: start, End: end, PageToken: token, NextPageToken: next, PageState: state, AvailableAt: at, Records: records}
}

func split(id, ex string) alpacarecord.CorporateActionRecord {
	return alpacarecord.CorporateActionRecord{Kind: "forward_splits", SourceID: id, OriginalJSON: `{"id":"` + id + `","symbol":"XYZ","new_rate":2,"old_rate":1,"ex_date":"` + ex + `"}`}
}

func TestGateActionsCoverageDeduplicationAndReasons(t *testing.T) {
	calendar := []string{"2026-01-05", "2026-01-06", "2026-02-02", "2026-02-03"}
	late := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	early := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	more, none := "cursor", ""
	asOf := late.Add(time.Hour)
	symbols := map[string][]string{"a": {"XYZ"}}
	dividend := alpacarecord.CorporateActionRecord{Kind: "cash_dividends", SourceID: "d", OriginalJSON: `{"id":"d","symbol":"XYZ","rate":1,"ex_date":"2026-01-06"}`}
	corrected := alpacarecord.CorporateActionRecord{Kind: "forward_splits", SourceID: "s", OriginalJSON: `{"id":"s","symbol":"XYZ","new_rate":3,"old_rate":1,"ex_date":"2026-01-06"}`}
	pages := []alpacarecord.CorporateActionSnapshot{
		// January: a first page and its continuation, both retained.
		page("2026-01-01", "2026-01-31", "", &more, early, split("s", "2026-01-06")),
		page("2026-01-01", "2026-01-31", "cursor", &none, early, split("s", "2026-01-06")),
		page("2026-01-01", "2026-01-31", "", &none, late, corrected),
		// February: only a first page with more pages unavailable.
		page("2026-02-01", "2026-02-28", "", &more, early),
	}
	actions, c, err := GateActions(calendar, symbols, pages, asOf)
	if err != nil {
		t.Fatal(err)
	}
	a := c.Assets[0]
	if c.Complete || strings.Join(a.Uncovered, ",") != "2026-02-02,2026-02-03" || a.Pages != 3 || a.Duplicates != 1 {
		t.Fatalf("coverage %+v", c)
	}
	// The later correction applies; the earlier version is recorded as excluded.
	if len(actions["a"]) != 1 || actions["a"][0].To != "3" || !actions["a"][0].KnownAt.Equal(time.Date(2026, 1, 6, 14, 30, 0, 0, time.UTC)) || a.RuleClocks != 1 || a.Splits != 1 {
		t.Fatalf("actions %+v %+v", actions, a)
	}
	if len(a.Excluded) != 1 || a.Excluded[0].Reason != "superseded_by_later_receipt" {
		t.Fatalf("excluded %+v", a.Excluded)
	}
	// An early receipt keeps its own clock.
	_, c, _ = GateActions(calendar[:2], symbols, pages[:2], asOf)
	if !c.Complete || c.Assets[0].RuleClocks != 0 {
		t.Fatalf("early receipt %+v", c)
	}
	// A dividend without a pay date inside the calendar refuses coverage.
	_, c, _ = GateActions(calendar[:2], symbols, []alpacarecord.CorporateActionSnapshot{page("2026-01-01", "2026-01-31", "", &none, early, dividend)}, asOf)
	if c.Complete || len(c.Assets[0].Refused) != 1 || c.Assets[0].Refused[0].Reason != "dividend_without_pay_date" {
		t.Fatalf("refusal %+v", c)
	}
	// Pages received after the read clock do not count.
	_, c, _ = GateActions(calendar[:2], symbols, pages[:2], early.Add(-time.Hour))
	if c.Complete || c.Assets[0].Pages != 0 {
		t.Fatalf("future pages %+v", c)
	}
}

// The self-check catches an engine and a reference that disagree, as gate runs
// before #152 did when the source dropped the actions the book needs.
func TestTrackBenchmarkRefusesAnEngineWithoutActions(t *testing.T) {
	at := func(i int) time.Time { return time.Date(2026, 1, 5, 21, 0, 0, 0, time.UTC).AddDate(0, 0, i) }
	raw, calendar := []storage.DailyBar{}, []string{}
	for i := 0; i < 8; i++ {
		p := []string{"100", "101", "102", "103", "52", "52.5", "53", "54"}[i]
		c := at(i)
		calendar = append(calendar, c.Format(time.DateOnly))
		raw = append(raw, storage.DailyBar{AssetID: "a", Symbol: "XYZ", Date: c.Format(time.DateOnly), Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 10, PublishedAt: c, ObservedAt: c, AvailableAt: c})
	}
	actions := []marketdata.CorporateAction{{SourceID: "s", Kind: "split", ExDate: calendar[4], From: "1", To: "2", KnownAt: at(3)}}
	series, err := marketdata.Adjust("a", raw, actions, at(8))
	if err != nil {
		t.Fatal(err)
	}
	src := GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}}
	src.add("XYZ", series)
	_, spy, err := GateReferences(series.Bars, "XYZ", strings.Repeat("a", 64), nil)
	if err != nil {
		t.Fatal(err)
	}
	cost := engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}
	ok, err := TrackBenchmark(context.Background(), src, "a", calendar, "10000", account.Cash, cost, spy)
	if err != nil || !ok.Passed || ok.From == "" {
		t.Fatal("consistent run refused", ok, err)
	}
	src.Applied = map[string][]marketdata.CorporateAction{}
	bad, err := TrackBenchmark(context.Background(), src, "a", calendar, "10000", account.Cash, cost, spy)
	if err != nil || bad.Passed {
		t.Fatal("engine without actions passed", bad, err)
	}
}

// A large dividend that waits weeks for payment while the price falls is not a
// measurement fault, but the same book without the dividend is.
func TestTrackBenchmarkAllowsForUnpaidDividends(t *testing.T) {
	at := func(i int) time.Time { return time.Date(2026, 1, 5, 21, 0, 0, 0, time.UTC).AddDate(0, 0, i) }
	raw, calendar := []storage.DailyBar{}, []string{}
	for i, p := range []string{"100", "100", "100", "80", "78", "76", "74", "72", "72", "72"} {
		c := at(i)
		calendar = append(calendar, c.Format(time.DateOnly))
		raw = append(raw, storage.DailyBar{AssetID: "a", Symbol: "XYZ", Date: c.Format(time.DateOnly), Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 10, PublishedAt: c, ObservedAt: c, AvailableAt: c})
	}
	actions := []marketdata.CorporateAction{{SourceID: "d", Kind: "cash_dividend", ExDate: calendar[3], PayDate: calendar[8], Amount: "20", KnownAt: at(2)}}
	series, err := marketdata.Adjust("a", raw, actions, at(10))
	if err != nil {
		t.Fatal(err)
	}
	src := GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}}
	src.add("XYZ", series)
	_, reference, err := GateReferences(series.Bars, "XYZ", strings.Repeat("a", 64), nil)
	if err != nil {
		t.Fatal(err)
	}
	cost := engine.CostModel{Version: "base", FeeBps: "1", SlippageBps: "5"}
	ok, err := TrackBenchmark(context.Background(), src, "a", calendar, "10000", account.Cash, cost, reference)
	if err != nil || !ok.Passed || ok.DividendWait == "" || ok.DividendWait[0] == '-' {
		t.Fatalf("waiting dividend refused: %+v %v", ok, err)
	}
	src.Applied = map[string][]marketdata.CorporateAction{}
	bad, err := TrackBenchmark(context.Background(), src, "a", calendar, "10000", account.Cash, cost, reference)
	if err != nil || bad.Passed || bad.DividendWait != "" {
		t.Fatalf("engine without the dividend passed: %+v %v", bad, err)
	}
}

func TestWithinDailyBoundNamesTheFirstDate(t *testing.T) {
	returns := []strategytrial.DailyReturn{{Date: "2026-01-05", Return: "0.01"}, {Date: "2026-01-06", Return: "-0.3"}, {Date: "2026-01-07", Return: "0.4"}}
	if date, ok := WithinDailyBound(returns, "0.25"); ok || date != "2026-01-06" {
		t.Fatal(date, ok)
	}
	if _, ok := WithinDailyBound(returns, "0.5"); !ok {
		t.Fatal("bound")
	}
	_, d, _, _ := gateFixture(t)
	for bound, valid := range map[string]bool{"": true, "0.25": true, "0": false, "-1": false, "x": false, "1e2": false} {
		d.DailyReturnBound = bound
		if (d.Validate() == nil) != valid {
			t.Fatal("bound", bound, valid)
		}
	}
}

func cash(id, ex, pay string) alpacarecord.CorporateActionRecord {
	payable := ""
	if pay != "" {
		payable = `,"payable_date":"` + pay + `"`
	}
	return alpacarecord.CorporateActionRecord{Kind: "cash_dividends", SourceID: id, OriginalJSON: `{"id":"` + id + `","symbol":"XYZ","rate":0.5,"ex_date":"` + ex + `"` + payable + `}`}
}

func TestGateActionsAssumesPayDatesFromTheMedianLag(t *testing.T) {
	calendar := []string{"2016-03-23", "2016-03-24", "2016-03-28"}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	symbols := map[string][]string{"a": {"XYZ"}}
	none := ""
	// Lags of 2, 3, 5 and 7 sessions: the even count takes the longer middle, 5.
	dated := []alpacarecord.CorporateActionRecord{
		cash("p1", "2020-03-02", "2020-03-04"), cash("p2", "2020-06-01", "2020-06-04"),
		cash("p3", "2020-09-01", "2020-09-09"), cash("p4", "2020-12-01", "2020-12-10"),
	}
	records := append([]alpacarecord.CorporateActionRecord{cash("m", "2016-03-24", "")}, dated...)
	pages := []alpacarecord.CorporateActionSnapshot{page("2016-01-01", "2020-12-31", "", &none, at, records...)}
	actions, c, err := GateActions(calendar, symbols, pages, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	a := c.Assets[0]
	// 2016-03-24 plus five sessions skips Good Friday: 2016-04-01.
	if !c.Complete || len(a.Refused) != 0 || a.PayLag == nil || *a.PayLag != (strategygate.PayLag{Rule: PayDateRuleMedianLag, Sessions: 5, Records: 4}) {
		t.Fatalf("coverage %+v", a)
	}
	if len(a.Assumed) != 1 || a.Assumed[0] != (strategygate.AssumedPayDate{SourceID: "m", ExDate: "2016-03-24", PayDate: "2016-04-01"}) {
		t.Fatalf("assumed %+v", a.Assumed)
	}
	applied := map[string]string{}
	for _, x := range actions["a"] {
		applied[x.SourceID] = x.PayDate
	}
	if len(applied) != 5 || applied["m"] != "2016-04-01" || applied["p2"] != "2020-06-04" || a.Dividends != 1 {
		t.Fatalf("applied %+v", applied)
	}
	// An asset with no record that lists both dates still refuses.
	_, c, _ = GateActions(calendar, symbols, []alpacarecord.CorporateActionSnapshot{page("2016-01-01", "2020-12-31", "", &none, at, records[0])}, at.Add(time.Hour))
	if c.Complete || len(c.Assets[0].Refused) != 1 || c.Assets[0].Refused[0].Reason != "dividend_without_pay_date" || c.Assets[0].PayLag != nil {
		t.Fatalf("no lag records %+v", c)
	}
	// Records read after the read clock give no lag.
	late := page("2016-01-01", "2020-12-31", "", &none, at.Add(2*time.Hour), dated...)
	_, c, _ = GateActions(calendar, symbols, []alpacarecord.CorporateActionSnapshot{pages[0], late}, at.Add(time.Hour))
	if c.Assets[0].PayLag.Records != 4 {
		t.Fatalf("late records %+v", c.Assets[0].PayLag)
	}
}

// Without a dividend missing its pay date, the review and the applied actions
// keep the bytes they had before the pay-lag rule. The digest was computed by
// the code before #182.
func TestGateActionsWithoutMissingPayDatesKeepTheirBytes(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	none := ""
	pages := []alpacarecord.CorporateActionSnapshot{page("2016-01-01", "2020-12-31", "", &none, at, cash("p1", "2016-03-24", "2016-03-31"), split("s", "2016-03-28"))}
	actions, c, err := GateActions([]string{"2016-03-23", "2016-03-24", "2016-03-28"}, map[string][]string{"a": {"XYZ"}}, pages, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(struct {
		A any
		C any
	}{actions, c})
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != "7cbe418fe3862b0d503ba47b29c6d066159820e41e3db7f393efab9e75323a83" {
		t.Fatalf("digest %s\n%s", got, raw)
	}
}

func TestGateActionsUseEffectiveDateForWindow(t *testing.T) {
	for _, kind := range []string{"cash_mergers", "stock_mergers", "unit_splits"} {
		t.Run(kind, func(t *testing.T) {
			at := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
			for _, tc := range []struct {
				date     string
				complete bool
			}{
				{"2023-02-23", true}, {"2025-02-13", false}, {"2026-12-14", false}, {"", false}, {"bad", false},
			} {
				t.Run(tc.date, func(t *testing.T) {
					r := alpacarecord.CorporateActionRecord{Kind: kind, SourceID: "merger", OriginalJSON: `{"acquirer_symbol":"XYZ","acquiree_symbol":"ABC","effective_date":"` + tc.date + `","rate":18}`}
					p := page("2021-12-14", "2026-12-14", "", nil, at, r)
					actions, c, err := GateActions([]string{"2025-02-13", "2026-12-14"}, map[string][]string{"a": {"XYZ"}}, []alpacarecord.CorporateActionSnapshot{p}, at)
					if err != nil || c.Complete != tc.complete || len(actions["a"]) != 0 || len(c.Assets) != 1 {
						t.Fatalf("coverage %+v, actions %v, error %v", c, actions, err)
					}
					if tc.complete && (len(c.Assets[0].Excluded) != 1 || c.Assets[0].Excluded[0].ExDate != tc.date) {
						t.Fatal(c.Assets[0])
					}
					if !tc.complete && len(c.Assets[0].Refused) != 1 {
						t.Fatal(c.Assets[0])
					}
				})
			}
		})
	}
}
