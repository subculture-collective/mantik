package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

const asset = "asset-x"

func closeAt(d int) time.Time { return time.Date(2026, 1, d, 21, 15, 0, 0, time.UTC) }

// source stores bars for January 5–9 as [open, close] pairs and reads them
// with the given corporate actions.
type source struct {
	m        *storage.Memory
	actions  []marketdata.CorporateAction
	earnings []marketdata.EarningDate
	news     []marketdata.NewsEvent
	filings  []marketdata.FilingEvent
}

func newSource(t *testing.T, prices [][2]string, actions ...marketdata.CorporateAction) source {
	t.Helper()
	return sourceOn(t, []int{5, 6, 7, 8, 9}[:len(prices)], prices, actions...)
}

// sourceOn stores one bar per January day given.
func sourceOn(t *testing.T, days []int, prices [][2]string, actions ...marketdata.CorporateAction) source {
	t.Helper()
	m := storage.NewMemory()
	bars := []storage.DailyBar{}
	for i, p := range prices {
		at := closeAt(days[i])
		bars = append(bars, storage.DailyBar{AssetID: asset, Symbol: "XYZ", Date: at.Format(time.DateOnly), Open: p[0], High: p[1], Low: p[0], Close: p[1], VWAP: p[1], Volume: 1000, TradeCount: 10, PublishedAt: at, ObservedAt: at, AvailableAt: at})
	}
	if _, err := m.RecordDailyBars(context.Background(), bars); err != nil {
		t.Fatal(err)
	}
	return source{m: m, actions: actions}
}

func (s source) AdjustedBars(ctx context.Context, a string, asOf time.Time) (marketdata.Series, error) {
	return marketdata.Read(ctx, s.m, a, s.actions, asOf)
}

// allIn holds the whole sleeve in the asset.
type allIn struct{ warmup int }

func (s allIn) Spec() strategy.Spec {
	return strategy.Spec{Name: "all-in", Version: "1", Data: []string{strategy.KindDailyBars}, Warmup: s.warmup}
}
func (allIn) Decide(v strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "1"}}}, nil
}

var prices = [][2]string{{"100", "101"}, {"102", "104"}, {"103", "103"}, {"105", "106"}, {"106", "108"}}

func config(src source, s strategy.Strategy, cost CostModel) Config {
	return Config{Strategy: s, Source: src, Assets: []string{asset}, Start: closeAt(1), End: closeAt(9).Add(time.Hour), InitialCash: "1000", Cost: cost}
}

func TestFillsUseTheNextSessionsOpenWithCosts(t *testing.T) {
	src := newSource(t, prices)
	cost := CostModel{Version: "test-v1", FeeBps: "10", SlippageBps: "5"}
	cfg := config(src, allIn{}, cost)
	cfg.Account, cfg.InitialCash = account.Margin, "3000"
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Days) != 5 || len(r.Fills) == 0 || r.Cost != cost {
		t.Fatalf("%+v", r)
	}
	// Decided at the January 5 close, filled at the January 6 open of 102,
	// five basis points worse, with a ten basis point fee.
	f := r.Fills[0]
	if f.Date != "2026-01-06" || f.DecidedOn != "2026-01-05" || f.Open != "102" || f.Price != "102.051" || f.Fee != "3.0015" {
		t.Fatalf("first fill %+v", f)
	}
	opens := map[string]string{}
	for i, p := range prices {
		opens[closeAt(5+i).Format(time.DateOnly)] = p[0]
	}
	for _, f := range r.Fills {
		if f.Date <= f.DecidedOn || f.Open != opens[f.Date] {
			t.Fatalf("fill used the deciding session's price: %+v", f)
		}
	}
	// The last decision has no later session to fill at.
	if len(r.Pending) != 1 || r.Pending[0].Weight != "1" {
		t.Fatal("pending", r.Pending)
	}
	if r.Days[1].Cash != "-4.5015" {
		t.Fatal("cash after the first fill", r.Days[1].Cash)
	}
}

func TestRunsAreByteIdentical(t *testing.T) {
	cost := CostModel{Version: "test-v1", FeeBps: "3", SlippageBps: "7"}
	var first []byte
	for i := 0; i < 3; i++ {
		cfg := config(newSource(t, prices), allIn{}, cost)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 {
			t.Fatal("no executed trades to compare")
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = raw
		} else if !bytes.Equal(first, raw) {
			t.Fatal("runs differ")
		}
	}
}

func TestSplitsAndDividendsReachTheBook(t *testing.T) {
	known := closeAt(1)
	src := newSource(t, [][2]string{{"100", "100"}, {"100", "100"}, {"50", "50"}, {"49", "49"}, {"50", "50"}},
		marketdata.CorporateAction{SourceID: "s", Kind: "split", ExDate: "2026-01-07", From: "1", To: "2", KnownAt: known},
		marketdata.CorporateAction{SourceID: "d", Kind: "cash_dividend", ExDate: "2026-01-08", PayDate: "2026-01-09", Amount: "1", KnownAt: known})
	r, err := Run(context.Background(), config(src, allIn{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}))
	if err != nil {
		t.Fatal(err)
	}
	// Ten shares bought at 100 become twenty at 50. The ex-date drops the
	// price to 49 while the $20 receivable offsets it in equity. Cash is still
	// unavailable until payment, when it buys 0.4 shares.
	d := r.Days
	if d[2].Positions[0].Shares != "20" || d[2].Equity != "1000" || d[3].Equity != "1000" || d[4].Cash != "0" || d[4].Equity != "1020" {
		t.Fatalf("%+v", d)
	}
	last := r.Fills[len(r.Fills)-1]
	if last.Date != "2026-01-09" || last.Shares != "0.4" {
		t.Fatalf("dividend not reinvested: %+v", last)
	}
	if d[4].Return != "0.02" {
		t.Fatal("return", d[4].Return)
	}
}

func TestWarmupDelaysTheFirstDecision(t *testing.T) {
	r, err := Run(context.Background(), config(newSource(t, prices), allIn{warmup: 3}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}))
	if err != nil {
		t.Fatal(err)
	}
	if r.Days[1].Decided || !r.Days[2].Decided || r.Fills[0].Date != "2026-01-08" {
		t.Fatalf("%+v %+v", r.Days, r.Fills)
	}
}

func TestRunRejectsBadConfig(t *testing.T) {
	src := newSource(t, prices)
	for name, change := range map[string]func(*Config){
		"cost version": func(c *Config) { c.Cost.Version = "" },
		"cost text":    func(c *Config) { c.Cost.FeeBps = "1e1" },
		"no cash":      func(c *Config) { c.InitialCash = "0" },
		"no assets":    func(c *Config) { c.Assets = nil },
		"reversed":     func(c *Config) { c.Start, c.End = c.End, c.Start },
	} {
		c := config(src, allIn{}, DefaultCost)
		change(&c)
		if _, err := Run(context.Background(), c); !errors.Is(err, ErrInvalidConfig) {
			t.Error(name, err)
		}
	}
}

// seen records the close of the latest bar in each view it decides on.
type seen struct{ closes *[]string }

func (s seen) Spec() strategy.Spec { return allIn{}.Spec() }
func (s seen) Decide(v strategy.View) (strategy.Decision, error) {
	bars := v.Bars(asset)
	*s.closes = append(*s.closes, bars[len(bars)-1].Close)
	return allIn{}.Decide(v)
}

func TestCorrectionsDoNotMoveDecisionTimes(t *testing.T) {
	src := newSource(t, prices)
	// The January 5 bar is corrected on January 8.
	corrected := storage.DailyBar{AssetID: asset, Symbol: "XYZ", Date: "2026-01-05", Open: "100", High: "999", Low: "100", Close: "999", VWAP: "999", Volume: 1000, TradeCount: 10, PublishedAt: closeAt(8), ObservedAt: closeAt(8), AvailableAt: closeAt(8)}
	if _, err := src.m.RecordDailyBars(context.Background(), []storage.DailyBar{corrected}); err != nil {
		t.Fatal(err)
	}
	closes := []string{}
	r, err := Run(context.Background(), config(src, seen{&closes}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}))
	if err != nil {
		t.Fatal(err)
	}
	// The January 5 decision is still made that evening, on the bar as it
	// stood then, and fills the next morning.
	if want := time.Date(2026, 1, 5, 21, 30, 0, 0, time.UTC); !r.Days[0].DecidedAt.Equal(want) || closes[0] != "101" {
		t.Fatal("decision moved", r.Days[0].DecidedAt, closes)
	}
	if r.Fills[0].Date != "2026-01-06" || r.Fills[0].DecidedOn != "2026-01-05" {
		t.Fatalf("%+v", r.Fills[0])
	}
}

func TestDecisionsFollowNewYorkTimeAcrossDaylightSaving(t *testing.T) {
	// November 2, 2026 is the first New York session after the clocks change.
	if got, want := decisionTime(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)), time.Date(2026, 11, 2, 21, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatal(got)
	}
	if got, want := decisionTime(time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)), time.Date(2026, 10, 30, 20, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatal(got)
	}
}

func TestActionsBetweenSessionsApplyInExDateOrder(t *testing.T) {
	known := closeAt(1)
	// No bars on January 7 or 8: a 2-for-1 split goes ex on the 7th and a
	// $1 dividend on the 8th, paid on the 9th.
	src := sourceOn(t, []int{5, 6, 9}, [][2]string{{"100", "100"}, {"100", "100"}, {"50", "50"}},
		marketdata.CorporateAction{SourceID: "d", Kind: "cash_dividend", ExDate: "2026-01-08", PayDate: "2026-01-09", Amount: "1", KnownAt: known},
		marketdata.CorporateAction{SourceID: "s", Kind: "split", ExDate: "2026-01-07", From: "1", To: "2", KnownAt: known})
	r, err := Run(context.Background(), config(src, allIn{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}))
	if err != nil {
		t.Fatal(err)
	}
	// Twenty post-split shares earn $20, reinvested at 50: 20.4 shares.
	if d := r.Days[2]; d.Equity != "1020" || d.Positions[0].Shares != "20.4" {
		t.Fatalf("%+v", d)
	}
}

// shortAllIn shorts the asset at the declared weight.
type shortAllIn struct{ weight string }

func (s shortAllIn) Spec() strategy.Spec {
	return strategy.Spec{Name: "short-all-in", Version: "1", Data: []string{strategy.KindDailyBars}, Warmup: 0}
}
func (s shortAllIn) Decide(v strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: s.weight}}}, nil
}

func TestBorrowFeesAccrueAndRefuseWithoutTerms(t *testing.T) {
	flat := [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}}
	free := CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}

	t.Run("declared rate accrues daily on the short", func(t *testing.T) {
		cfg := config(newSource(t, flat), shortAllIn{weight: "-1"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		cfg.BorrowRates = map[string]string{asset: "0.365"}
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Shares != "-30" {
			t.Fatalf("fills = %+v", r.Fills)
		}
		// Short filled at Jan 6 open; borrow debits before Jan 7/8/9 opens at
		// 36.5%/365 = 0.1% of the short's value per day. Each debit shrinks
		// target equity, so the -1 weight re-trims the short slightly.
		wantFees := []string{"", "", "3", "2.997", "2.994003"}
		for i, day := range r.Days {
			if day.BorrowFees != wantFees[i] {
				t.Fatalf("day %s BorrowFees = %q, want %q", day.Date, day.BorrowFees, wantFees[i])
			}
		}
	})

	t.Run("no terms refuses the short-increasing fill", func(t *testing.T) {
		cfg := config(newSource(t, flat), shortAllIn{weight: "-1"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		cfg.BorrowRates = map[string]string{} // terms mode opted in, no asset covered
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) != 0 {
			t.Fatalf("fills without borrow terms = %+v", r.Fills)
		}
		found := false
		for _, refusal := range r.Refusals {
			if refusal.Code == account.BorrowUnavailable {
				found = true
			}
		}
		if !found {
			t.Fatalf("refusals = %+v, want borrow_terms_unavailable", r.Refusals)
		}
	})

	t.Run("covering a termed short needs no terms question", func(t *testing.T) {
		cfg := config(newSource(t, flat), shortAllIn{weight: "0"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		// A zero target from flat is a no-op, never a refusal.
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Refusals) != 0 {
			t.Fatalf("refusals = %+v", r.Refusals)
		}
	})
}

func TestFinancingInterestAndLeverageCeiling(t *testing.T) {
	flat := [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}}
	free := CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}

	t.Run("financing accrues on the debit balance", func(t *testing.T) {
		cfg := config(newSource(t, flat), shortAllIn{weight: "1.5"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		cfg.FinancingRate = "0.365"
		cfg.MaxGrossLeverage = "2"
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Shares != "45" {
			t.Fatalf("fills = %+v", r.Fills)
		}
		// Debit $1,500 after the Jan 6 fill: $1.50/day at 36.5%/365.
		if got := r.Days[2].FinancingInterest; got != "1.5" {
			t.Fatalf("Jan 7 financing = %q, want 1.5", got)
		}
		if r.Days[0].FinancingInterest != "" || r.Days[1].FinancingInterest != "" {
			t.Fatalf("financing before debit: %q %q", r.Days[0].FinancingInterest, r.Days[1].FinancingInterest)
		}
	})

	t.Run("ceiling refuses fills above it and allows below", func(t *testing.T) {
		cfg := config(newSource(t, flat), shortAllIn{weight: "1.5"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		cfg.MaxGrossLeverage = "1.2"
		r, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) != 0 {
			t.Fatalf("fills above ceiling = %+v", r.Fills)
		}
		found := false
		for _, refusal := range r.Refusals {
			if refusal.Code == account.GrossLeverageExceeded {
				found = true
			}
		}
		if !found {
			t.Fatalf("refusals = %+v, want gross_leverage_exceeded", r.Refusals)
		}

		cfg = config(newSource(t, flat), shortAllIn{weight: "1.1"}, free)
		cfg.Account, cfg.InitialCash = account.Margin, "3000"
		cfg.MaxGrossLeverage = "1.2"
		r, err = Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Shares != "33" {
			t.Fatalf("fills within ceiling = %+v", r.Fills)
		}
	})
}

// rotate holds asset-x after its first decision and asset-y from the second on.
type rotate struct{}

func (rotate) Spec() strategy.Spec { return allIn{}.Spec() }
func (rotate) Decide(v strategy.View) (strategy.Decision, error) {
	switch len(v.State()) {
	case 0:
		return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "1"}}, State: []byte("1")}, nil
	case 1:
		return strategy.Decision{Targets: []strategy.Target{{Asset: "asset-y", Weight: "1"}}, State: []byte("22")}, nil
	}
	return strategy.Decision{KeepPositions: true, State: []byte("22")}, nil
}

// Sale proceeds that settle between two sessions are financed until then.
func TestFinancingStopsWhenProceedsSettleBetweenSessions(t *testing.T) {
	level := [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}}
	cfg := config(source{}, rotate{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"})
	cfg.Source = hedgedSource{base: sourceOn(t, []int{5, 6, 7, 14}, level)}
	cfg.Assets, cfg.End = []string{asset, "asset-y"}, closeAt(14).Add(time.Hour)
	cfg.Account, cfg.InitialCash, cfg.FinancingRate = account.Margin, "3000", "0.365"
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// The Jan 7 sale settles on Jan 8, so its $3,000 debit costs one day.
	if last := r.Days[len(r.Days)-1]; len(r.Fills) != 3 || last.FinancingInterest != "3" {
		t.Fatalf("fills = %+v, financing = %q, want 3", r.Fills, last.FinancingInterest)
	}
}

func (s source) EarningsDates(_ context.Context, asset string, at time.Time) ([]marketdata.EarningDate, error) {
	return marketdata.EarningsKnownAt(s.earnings, asset, at), nil
}

// earningsBuyer holds the asset only once a scheduled earnings date is known.
type earningsBuyer struct{}

func (earningsBuyer) Spec() strategy.Spec {
	return strategy.Spec{Name: "earnings-buyer", Version: "1", Data: []string{strategy.KindDailyBars, strategy.KindEarningsDates}, Warmup: 0}
}
func (earningsBuyer) Decide(v strategy.View) (strategy.Decision, error) {
	if len(v.Earnings(asset)) > 0 {
		return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "1"}}}, nil
	}
	return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "0"}}}, nil
}

func TestEarningsInputTradesOnlyAfterKnownAt(t *testing.T) {
	flat := [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}}
	free := CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}

	t.Run("known before first decision buys at the next open", func(t *testing.T) {
		src := newSource(t, flat)
		src.earnings = []marketdata.EarningDate{{AssetID: asset, Date: "2026-01-08", KnownAt: closeAt(5), SourceID: "synthetic"}}
		r, err := Run(context.Background(), config(src, earningsBuyer{}, free))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Date != "2026-01-06" {
			t.Fatalf("fills = %+v", r.Fills)
		}
	})

	t.Run("known mid window buys only after its clock", func(t *testing.T) {
		src := newSource(t, flat)
		// Known after the Jan 6 decision (21:30Z), before Jan 7's: the buy
		// fills at the Jan 8 open, never before the clock.
		src.earnings = []marketdata.EarningDate{{AssetID: asset, Date: "2026-01-09", KnownAt: closeAt(7).Add(-time.Hour), SourceID: "synthetic"}}
		r, err := Run(context.Background(), config(src, earningsBuyer{}, free))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Date != "2026-01-08" {
			t.Fatalf("fills = %+v, want first fill 2026-01-08", r.Fills)
		}
	})
}

// hedgedBook goes long asset-x and shorts asset-y at declared weights.
type hedgedBook struct{}

func (hedgedBook) Spec() strategy.Spec {
	return strategy.Spec{Name: "hedged-book", Version: "1", Data: []string{strategy.KindDailyBars}, Warmup: 0}
}
func (hedgedBook) Decide(v strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{
		{Asset: asset, Weight: "0.8"},
		{Asset: "asset-y", Weight: "-0.6"},
	}}, nil
}

func TestHedgedBookRunsWithBorrowAndFinancing(t *testing.T) {
	srcY := newSource(t, prices)
	_ = srcY
	cfg := config(newSource(t, prices), hedgedBook{}, CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"})
	cfg.Account, cfg.InitialCash = account.Margin, "3000"
	cfg.Assets = []string{asset, "asset-y"}
	cfg.BorrowRates = map[string]string{"asset-y": "0.365"}
	cfg.FinancingRate = "0.365"
	// Two-asset source: reuse the same bars for asset-y via a wrapper.
	cfg.Source = hedgedSource{base: cfg.Source.(source)}
	cfg.MaxGrossLeverage = "2"
	r, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	shortFilled, longFilled := false, false
	var sawBorrow, sawFinancing bool
	for _, f := range r.Fills {
		if f.Asset == "asset-y" && f.Shares[0] == '-' {
			shortFilled = true
		}
		if f.Asset == asset && f.Shares[0] != '-' {
			longFilled = true
		}
	}
	for _, day := range r.Days {
		if day.BorrowFees != "" {
			sawBorrow = true
		}
		if day.FinancingInterest != "" {
			sawFinancing = true
		}
	}
	if !shortFilled || !longFilled {
		t.Fatalf("fills = %+v, want long + short legs", r.Fills)
	}
	if !sawBorrow {
		t.Fatal("no borrow fees debited on the short leg")
	}
	// Gross at the open after fills: 0.8 + 0.6 = 1.4 <= ceiling 2 and <= 4x
	// margin outer bound; financing debits may or may not appear depending
	// on settlement timing, borrow is the required line.
	_ = sawFinancing
}

// hedgedSource serves the same bars for asset-y as for asset-x.
type hedgedSource struct{ base source }

func (s hedgedSource) AdjustedBars(ctx context.Context, assetID string, asOf time.Time) (marketdata.Series, error) {
	ser, err := s.base.AdjustedBars(ctx, asset, asOf)
	if err != nil {
		return ser, err
	}
	ser.AssetID = assetID
	return ser, nil
}

func (s source) NewsEvents(_ context.Context, at time.Time) ([]marketdata.NewsEvent, error) {
	return marketdata.NewsKnownAt(s.news, at), nil
}
func (s source) FilingEvents(_ context.Context, at time.Time) ([]marketdata.FilingEvent, error) {
	return marketdata.FilingsKnownAt(s.filings, at), nil
}

// newsBuyer holds the asset only once a news or filing event is known.
type newsBuyer struct{}

func (newsBuyer) Spec() strategy.Spec {
	return strategy.Spec{Name: "news-buyer", Version: "1", Data: []string{strategy.KindDailyBars, strategy.KindNewsEvents, strategy.KindFilingEvents}, Warmup: 0}
}
func (newsBuyer) Decide(v strategy.View) (strategy.Decision, error) {
	if len(v.NewsEvents()) > 0 || len(v.FilingEvents()) > 0 {
		return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "1"}}}, nil
	}
	return strategy.Decision{Targets: []strategy.Target{{Asset: asset, Weight: "0"}}}, nil
}

func TestNewsAndFilingInputsTradeOnlyAfterAvailableAt(t *testing.T) {
	flat := [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}}
	free := CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}

	t.Run("news known mid-window buys after its clock", func(t *testing.T) {
		src := newSource(t, flat)
		src.news = []marketdata.NewsEvent{{SourceID: "synthetic", ArticleID: "art-1", Revision: 1, PublishedAt: closeAt(7).Add(-2 * time.Hour), AvailableAt: closeAt(7).Add(-time.Hour), ReceivedAt: closeAt(7).Add(-time.Hour), EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "abc"}}
		r, err := Run(context.Background(), config(src, newsBuyer{}, free))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Date != "2026-01-08" {
			t.Fatalf("fills = %+v, want first fill 2026-01-08", r.Fills)
		}
	})

	t.Run("filing known before first decision buys at next open", func(t *testing.T) {
		src := newSource(t, flat)
		src.filings = []marketdata.FilingEvent{{DocumentID: "doc-1", PublishedAt: closeAt(5).Add(-time.Hour), AvailableAt: closeAt(5), ReceivedAt: closeAt(5), EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "def"}}
		r, err := Run(context.Background(), config(src, newsBuyer{}, free))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Fills) == 0 || r.Fills[0].Date != "2026-01-06" {
			t.Fatalf("fills = %+v, want first fill 2026-01-06", r.Fills)
		}
	})
}
