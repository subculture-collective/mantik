package service

import (
	"context"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
)

func qualTestBars(decidedAt time.Time, n int) []storage.DailyBar {
	bars := make([]storage.DailyBar, 0, n)
	day := decidedAt.AddDate(0, 0, -n)
	for i := range n {
		d := day.AddDate(0, 0, i)
		at := time.Date(d.Year(), d.Month(), d.Day(), 21, 0, 0, 0, time.UTC)
		bars = append(bars, storage.DailyBar{
			AssetID: "SPY", Symbol: "SPY", Date: d.Format(time.DateOnly),
			Open: "100", High: "101", Low: "99", Close: "100", VWAP: "100", Volume: 1000,
			ObservedAt: at, PublishedAt: at, AvailableAt: at,
		})
	}
	return bars
}

func TestAssembleQualificationCycle(t *testing.T) {
	decidedAt := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	executeAt := decidedAt.Add(2 * time.Second)
	cfg := library.Default(library.Trend)
	tmpl := IncubationStrategyInput{
		SleeveID: "trend", GateID: "gate-1", Risk: "0.02",
		Library: &cfg,
		Assets:  []string{"SPY"},
	}
	cal := &IncubationCalendar{
		From: decidedAt.AddDate(0, 0, -1).Format(time.DateOnly), Through: decidedAt.Format(time.DateOnly),
		SourceSHA256: strings.Repeat("a", 64), ObservedAt: decidedAt.Add(-time.Minute),
		Sessions: []alpaca.Session{{
			Date:   decidedAt.Format(time.DateOnly),
			OpenAt: decidedAt.Add(-time.Hour), CloseAt: decidedAt.Add(5 * time.Hour),
		}},
	}
	cash := marketdata.CashRates{Rates: []marketdata.CashRate{{Date: "2026-12-08", Percent: "3.6", KnownAt: decidedAt.AddDate(0, 0, -2)}}}
	index, err := QualCashIndex(cash, decidedAt.AddDate(0, 0, -1), decidedAt)
	if err != nil {
		t.Fatal(err)
	}
	data := QualCycleData{
		Bars:    map[string][]storage.DailyBar{"SPY": qualTestBars(decidedAt, 300)},
		Actions: map[string][]marketdata.CorporateAction{"SPY": {{SourceID: "split", Kind: "split", ExDate: decidedAt.AddDate(0, 0, -5).Format(time.DateOnly), From: "1", To: "2", KnownAt: decidedAt.Add(-time.Minute)}}},
		Quotes: map[string]account.IncubationQuote{"SPY": {
			Symbol: "SPY", Bid: "99.99", Ask: "100.01", BidQuantity: "100", AskQuantity: "100",
			SourceSHA256: strings.Repeat("b", 64), EvidenceClass: "prospective_market_unqualified",
			OccurredAt: decidedAt.Add(time.Second), ReceivedAt: executeAt,
		}},
		Calendar:       cal,
		BenchmarkIndex: index,
		BenchmarkAt:    executeAt,
		Limits:         map[string]string{"SPY": "101"},
		SellLimits:     map[string]string{"SPY": "99"},
		Fees:           map[string]string{"SPY": "1"},
	}
	if !QualSessionOpen(cal, decidedAt) {
		t.Fatal("session should be open")
	}
	input, err := AssembleQualificationCycle("plan-1", "bench-strat", tmpl, data, decidedAt, executeAt)
	if err != nil {
		t.Fatal(err)
	}
	if input.Qualification == nil || input.Qualification.PlanID != "plan-1" {
		t.Fatalf("qualification missing: %+v", input.Qualification)
	}
	if err := input.Qualification.Benchmark.Validate(executeAt); err != nil {
		t.Fatalf("benchmark invalid: %v", err)
	}
	req, err := IncubationRequestFromInput(input)
	if err != nil {
		t.Fatalf("assembled input does not compile: %v", err)
	}
	if req.Qualification == nil || len(req.Strategies) != 1 || req.SellLimits["SPY"] != "99" {
		t.Fatalf("compiled request incomplete: %+v", req)
	}

	series, err := req.Strategies[0].Source.AdjustedBars(context.Background(), "SPY", decidedAt)
	if err != nil || len(series.Applied) != 1 || !strings.HasPrefix(series.Bars[0].Close, "50") {
		t.Fatal("the split did not reach the strategy", series.Applied, err)
	}

	// Outside the session the cycle is missed, never assembled/back-filled.
	if _, err := AssembleQualificationCycle("plan-1", "bench-strat", tmpl, data, decidedAt.Add(24*time.Hour), decidedAt.Add(24*time.Hour+2*time.Second)); err == nil {
		t.Fatal("assembly outside session accepted")
	}
}

// The index extends one series: a later cycle never restates an earlier day,
// even after newer rates arrive.
func TestQualCashIndexCompoundsTheRateKnownEachDay(t *testing.T) {
	start := time.Date(2026, 12, 11, 14, 30, 0, 0, time.UTC)
	rate := func(date, percent string, known time.Time) marketdata.CashRate {
		return marketdata.CashRate{Date: date, Percent: percent, KnownAt: known}
	}
	rates := marketdata.CashRates{Rates: []marketdata.CashRate{rate("2026-12-08", "3.6", start.AddDate(0, 0, -1))}}
	at := func(days int) string {
		t.Helper()
		v, err := QualCashIndex(rates, start, start.AddDate(0, 0, days))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if first := at(0); first != "1.000000000000000000" {
		t.Fatal(first)
	}
	one, three := at(1), at(3)
	// 3.6% on a discount basis is a 3.6331% yield, over 360 days.
	if one[:11] != "1.000100918" || three <= one {
		t.Fatal(one, three)
	}
	rates.Rates = append(rates.Rates, rate("2026-12-12", "7.2", start.AddDate(0, 0, 3)))
	if at(1) != one || at(3) != three {
		t.Fatal("a later rate restated earlier days", at(1), at(3))
	}
	if _, err := QualCashIndex(rates, start, start.AddDate(0, 0, 20)); !errors.Is(err, marketdata.ErrCashRate) {
		t.Fatal("stale rates accepted", err)
	}
}

// Each side must be priced to trade: a sell at the buy limit only fills after
// the price rises.
func TestQualOrderLimitsPriceEachSide(t *testing.T) {
	buys, sells, err := QualOrderLimits(map[string]account.IncubationQuote{"MSFT": {Bid: "99.99", Ask: "100.01"}}, big.NewRat(5, 10000))
	if err != nil || buys["MSFT"] != "100.0700" || sells["MSFT"] != "99.9400" {
		t.Fatal(buys, sells, err)
	}
	if _, _, err = QualOrderLimits(map[string]account.IncubationQuote{"MSFT": {Bid: "", Ask: "100"}}, new(big.Rat)); err == nil {
		t.Fatal("unpriced quote accepted")
	}
}

func TestAppendQualCycleRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	rec := QualCycleRecord{At: time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC), Status: "missed", Reason: "outside_session", DeclarationID: "d1", PlanID: "p1"}
	if err := AppendQualCycleRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "qual-cycles.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"outside_session"`) {
		t.Fatalf("record not appended: %s", raw)
	}
	info, err := os.Stat(filepath.Join(dir, "qual-cycles.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestQualBenchmarkIsCashOrOneHeldStock(t *testing.T) {
	for _, c := range []struct {
		spec strategy.Spec
		want string
		ok   bool
	}{
		{strategy.Spec{Name: "cash"}, "", true},
		{strategy.Spec{Name: "hold", Params: map[string]string{"asset": "MSFT"}}, "MSFT", true},
		{strategy.Spec{Name: "hold"}, "", false},
		{strategy.Spec{Name: "cash", Params: map[string]string{"asset": "MSFT"}}, "", false},
		{strategy.Spec{Name: "spy"}, "", false},
	} {
		if got, err := QualBenchmark(c.spec); got != c.want || (err == nil) != c.ok {
			t.Fatal(c.spec, got, err)
		}
	}
}

// A benchmark's index must not move when the stock splits or pays a dividend.
func TestQualStockIndexIsTotalReturn(t *testing.T) {
	start := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	bar := func(date, close string) storage.DailyBar {
		return storage.DailyBar{AssetID: "MSFT", Symbol: "MSFT", Date: date, Open: close, High: close, Low: close, Close: close, VWAP: close, Volume: 1000}
	}
	quote := func(price string) account.IncubationQuote { return account.IncubationQuote{Bid: price, Ask: price} }
	bars, err := QualBaseBars([]storage.DailyBar{bar("2026-12-10", "90"), bar("2026-12-11", "100"), bar("2026-12-14", "110"), bar("2026-12-15", "110")}, start)
	if err != nil || bars[0].Date != "2026-12-11" {
		t.Fatal(bars, err)
	}
	if _, err = QualBaseBars([]storage.DailyBar{bar("2026-12-14", "110")}, start); err == nil {
		t.Fatal("a window without a prior bar has no base")
	}
	at := start.AddDate(0, 0, 2) // December 16
	known := start
	split := marketdata.CorporateAction{SourceID: "split", Kind: "split", ExDate: "2026-12-16", From: "1", To: "2", KnownAt: known}
	dividend := marketdata.CorporateAction{SourceID: "dividend", Kind: "cash_dividend", ExDate: "2026-12-16", PayDate: "2027-01-15", Amount: "11", KnownAt: known}
	for name, c := range map[string]struct {
		actions []marketdata.CorporateAction
		price   string
	}{"plain": {nil, "110"}, "split": {[]marketdata.CorporateAction{split}, "55"}, "dividend": {[]marketdata.CorporateAction{dividend}, "99"}} {
		got, err := QualStockIndex("MSFT", bars, c.actions, quote(c.price), at)
		n, ok := new(big.Rat).SetString(got)
		if err != nil || !ok || n.FloatString(6) != "1.100000" {
			t.Fatal(name, got, err)
		}
	}
	if _, err = QualStockIndex("MSFT", bars, nil, account.IncubationQuote{}, at); err == nil {
		t.Fatal("an unpriced quote made an index")
	}
}

func TestQualActionsCoverOnlyTheBars(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	record := func(kind, id, body string) alpacarecord.CorporateActionRecord {
		return alpacarecord.CorporateActionRecord{Kind: kind, SourceID: id, OriginalJSON: body}
	}
	page := func(records ...alpacarecord.CorporateActionRecord) []alpaca.CorporateActionSnapshot {
		return []alpaca.CorporateActionSnapshot{{AvailableAt: at, Records: records}}
	}
	old := record("stock_dividends", "old", `{"symbol":"MSFT","ex_date":"2026-11-02"}`)
	later := record("stock_dividends", "later", `{"symbol":"MSFT","ex_date":"2026-12-15"}`)
	dividend := record("cash_dividends", "dividend", `{"symbol":"MSFT","ex_date":"2026-12-10","payable_date":"2027-01-08","rate":0.5}`)
	other := record("stock_dividends", "other", `{"symbol":"AAPL","ex_date":"2026-12-10"}`)
	got, err := QualActions(page(old, later, dividend, other), "MSFT", "2026-11-02", at)
	if err != nil || len(got) != 1 || got[0].SourceID != "dividend" || !got[0].KnownAt.Equal(at) {
		t.Fatal(got, err)
	}
	if _, err = QualActions(page(record("stock_dividends", "now", `{"symbol":"MSFT","ex_date":"2026-12-10"}`)), "MSFT", "2026-11-02", at); !errors.Is(err, marketdata.ErrUnsupportedAction) {
		t.Fatal("an unreadable action was ignored", err)
	}
	// A merger has no ex-date, so it cannot be placed outside the bars.
	if _, err = QualActions(page(record("cash_mergers", "merger", `{"acquiree_symbol":"MSFT","effective_date":"2026-12-10"}`)), "MSFT", "2026-11-02", at); !errors.Is(err, marketdata.ErrUnsupportedAction) {
		t.Fatal("a merger was ignored", err)
	}
}
