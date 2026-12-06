package backtest

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// All rates below are synthetic.

// cashHistory retains a synthetic DTB3 rate on every weekday from from to
// to, cycling from 3% to 3.59%, received with the pooled fixture's bars.
func cashHistory(from, to string) []storage.CashRate {
	receipt := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	out := []storage.CashRate{}
	start, _ := time.Parse(time.DateOnly, from)
	for d := start; d.Format(time.DateOnly) <= to; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		text, _ := storage.CanonicalCashRate(strconv.FormatFloat(3+float64(len(out)%60)/100, 'f', 2, 64))
		out = append(out, storage.CashRate{Series: "DTB3", Date: d.Format(time.DateOnly), Percent: text, Revision: 1, ReceivedAt: receipt})
	}
	return out
}

// cashGate turns the pooled fixture's candidates into hypothesis 8's shape:
// hold B unless the rate is above its mean over the last 252, 126 or 189
// observations.
func cashGate(t *testing.T, sessions int) (WalkForwardGate, map[string][]storage.DailyBar, []alpacarecord.CorporateActionSnapshot) {
	t.Helper()
	g, retained, pages, _ := pooledFixture(t, sessions, 0)
	for i, n := range []int{252, 126, 189} {
		def := *g.Candidates[i].Expression
		r := func() *strategyspec.Expr { return &strategyspec.Expr{Op: "cash_rate"} }
		above := &strategyspec.Expr{Op: "gt", Args: []*strategyspec.Expr{r(), {Op: "mean", Window: n, Args: []*strategyspec.Expr{r()}}}}
		def.Score = &strategyspec.Expr{Op: "where", Args: []*strategyspec.Expr{above, {Op: "const", Value: 0}, {Op: "const", Value: 1}}}
		g.Candidates[i].Expression = &def
	}
	return g, retained, pages
}

// withPercent returns a copy of rates with the rate dated date changed.
func withPercent(rates []storage.CashRate, date, percent string) []storage.CashRate {
	out := append([]storage.CashRate(nil), rates...)
	for i := range out {
		if out[i].Date == date {
			out[i].Percent = percent
		}
	}
	return out
}

func TestGateKeepsTheCashRatesCandidatesReadAndHashesThem(t *testing.T) {
	ctx := context.Background()
	g, retained, pages := cashGate(t, 280)
	rates := cashHistory("2022-01-03", g.Calendar[len(g.Calendar)-1])
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The first decision, after the 20-session warm-up, is at 16:30 New
	// York on 2023-06-29. Under the second-weekday rule the newest rate
	// then known is dated 2023-06-26; the base candidate reads it and the
	// 251 before it.
	first := engine.DecisionClock(g.Calendar[20])
	known := []storage.CashRate{}
	for _, r := range rates {
		if clock, _ := marketdata.CashRateClock(marketdata.FREDDTB3SecondWeekday, r.Date); !clock.After(first) {
			known = append(known, r)
		}
	}
	if g.Calendar[20] != "2023-06-29" || known[len(known)-1].Date != "2023-06-26" {
		t.Fatal(g.Calendar[20], known[len(known)-1].Date)
	}
	oldest, before := known[len(known)-252].Date, known[len(known)-253].Date
	if p.Cash.Rates[0].Date != oldest || p.Evidence.CashRates != len(p.Cash.Rates) {
		t.Fatalf("cash rates start on %s, want %s", p.Cash.Rates[0].Date, oldest)
	}
	// The strategies read the series the engine pays, served by its clocks.
	if !reflect.DeepEqual(p.Source.Cash, p.Cash) {
		t.Fatal("the view's series is not the accrual series")
	}
	served, err := p.Source.CashRates(ctx, first)
	if err != nil || len(served.Rates) != 252 || served.Rates[251].Date != "2023-06-26" || served.Series != "DTB3" || served.Rule != marketdata.FREDDTB3SecondWeekday {
		t.Fatalf("served %d rates: %v", len(served.Rates), err)
	}
	// The digest covers the oldest rate a decision reads, and not the one
	// before it, which no decision reads.
	for date, changes := range map[string]bool{oldest: true, before: false} {
		q, err := PrepareWalkForwardGate(ctx, g, retained, pages, withPercent(rates, date, "9.99"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (q.Declaration.DataSHA256 != p.Declaration.DataSHA256) != changes {
			t.Errorf("changing the rate dated %s: digest changed %v, want %v", date, !changes, changes)
		}
	}
	// A gate whose candidates read no rate keeps its 31-day lead, so the
	// same change leaves its digest alone.
	plain, retained2, pages2, _ := pooledFixture(t, 280, 0)
	a, errA := PrepareWalkForwardGate(ctx, plain, retained2, pages2, rates, nil, nil)
	b, errB := PrepareWalkForwardGate(ctx, plain, retained2, pages2, withPercent(rates, oldest, "9.99"), nil, nil)
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}
	if a.Declaration.DataSHA256 != b.Declaration.DataSHA256 || a.Cash.Rates[0].Date != "2023-05-01" {
		t.Errorf("plain gate window starts on %s", a.Cash.Rates[0].Date)
	}
	s := storage.NewMemory()
	if _, err = DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	x, err := RunGateTrials(ctx, s, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified")
	if err != nil || len(x.Runs) != 6 {
		t.Fatal(len(x.Runs), err)
	}
	for _, r := range x.Runs {
		if r.Error != "" {
			t.Fatal(r.TrialID, r.Error)
		}
	}
}

func TestGateRefusesTooFewOrStaleCashRates(t *testing.T) {
	ctx := context.Background()
	g, retained, pages := cashGate(t, 280)
	// The pooled fixture keeps rates from 40 days before the first session.
	_, _, _, short := pooledFixture(t, 280, 0)
	_, err := PrepareWalkForwardGate(ctx, g, retained, pages, short, nil, nil)
	if !errors.Is(err, marketdata.ErrCashRate) || !strings.Contains(err.Error(), "candidates read 252") {
		t.Errorf("short history: %v", err)
	}
	// This calendar ends on Monday 2024-06-24. Rates end ten days before,
	// so every earlier decision knows one within ten days, but the last
	// decision does not.
	g, retained, pages = cashGate(t, 278)
	last := g.Calendar[len(g.Calendar)-1]
	if day, _ := time.Parse(time.DateOnly, last); day.Weekday() != time.Monday {
		t.Fatal(last)
	}
	_, err = PrepareWalkForwardGate(ctx, g, retained, pages, cashHistory("2022-01-03", "2024-06-14"), nil, nil)
	if !errors.Is(err, marketdata.ErrCashRate) || !strings.Contains(err.Error(), "newest rate known") {
		t.Errorf("stale last decision: %v", err)
	}
}

// Training runs filter bars through sessionSource; cash rates pass through
// it unchanged, and a source without them still refuses.
func TestSessionFilterPassesCashRatesThrough(t *testing.T) {
	ctx := context.Background()
	at := engine.DecisionClock("2024-01-05")
	src := GateSource{Cash: marketdata.CashRates{Series: "DTB3", Rule: marketdata.FREDDTB3SecondWeekday, Rates: []marketdata.CashRate{
		{Date: "2024-01-02", Percent: "5.2", KnownAt: at.Add(-time.Hour)},
		{Date: "2024-01-03", Percent: "5.1", KnownAt: at.Add(time.Hour)},
	}}}
	got, err := sessionSource{src, map[string]bool{}}.CashRates(ctx, at)
	if err != nil || len(got.Rates) != 1 || got.Rates[0].Date != "2024-01-02" {
		t.Fatal(got, err)
	}
	if _, err := (sessionSource{failedSource{errors.New("none")}, nil}).CashRates(ctx, at); err == nil {
		t.Error("served cash rates from a source without them")
	}
	if _, err := (GateSource{}).CashRates(ctx, at); err == nil {
		t.Error("served cash rates from a gate source without a series")
	}
}
