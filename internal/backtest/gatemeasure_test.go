package backtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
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
