package main

import (
	"context"
	"encoding/json"
	"fmt"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
	"testing"
	"time"
)

func TestBasket(t *testing.T) {
	for _, symbols := range [][]string{nil, {"A", "B", "C", "D", "E", "F", "G", "A"}, {"A", "B", "C", "D", "E", "F", "G", "bad"}} {
		if _, err := submission(symbols, time.Now()); err == nil {
			t.Fatal(symbols)
		}
	}
}

// Synthetic rising prices exercise the gates without any market evidence.
func TestRecipesThroughHistoryAndAdmission(t *testing.T) {
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	symbols := []string{"AAA", "BBB", "CCC", "DDD", "EEE", "FFF", "GGG", "HHH"}
	sub, err := submission(symbols, at)
	if err != nil {
		t.Fatal(err)
	}
	set, err := theorycheck.Build(sub, at)
	if err != nil || len(set.Theories) != 2 {
		t.Fatal(err)
	}
	from, last := "2025-01-02", "2026-12-11"
	none := ""
	page := alpacarecord.CorporateActionSnapshot{CaptureID: "page", Contract: alpacarecord.CorporateActionContract, Symbols: symbols, Start: from, End: last, NextPageToken: &none, PageState: "terminal_page_only", ReceivedAt: at, AvailableAt: at, Records: []alpacarecord.CorporateActionRecord{}}
	in := theoryhistory.Input{Set: set.Summarize(), Attempt: 1, Pages: []alpacarecord.CorporateActionSnapshot{page}, ReadAt: at, Last: last, Cash: "1000", StartedAt: at, Bars: map[string][]storage.DailyBar{}}
	for i, s := range symbols {
		id := "asset-" + s
		in.Assets = append(in.Assets, theoryhistory.Asset{Symbol: s, AssetID: id})
		for d, _ := time.Parse(time.DateOnly, from); d.Format(time.DateOnly) <= last; d = d.AddDate(0, 0, 1) {
			if !exchangecalendar.Session(d) {
				continue
			}
			price := fmt.Sprintf("%.2f", 50+float64(len(in.Bars[id]))*float64(i+1)/100)
			in.Bars[id] = append(in.Bars[id], storage.DailyBar{AssetID: id, Symbol: s, Date: d.Format(time.DateOnly), Open: price, High: price, Low: price, Close: price, VWAP: price, Volume: 1000000, TradeCount: 5000, PublishedAt: at, ObservedAt: at, AvailableAt: at, Revision: 1})
		}
	}
	for i, rule := range set.Theories {
		var def spec.Definition
		if err := json.Unmarshal(rule.Spec, &def); err != nil {
			t.Fatal(err)
		}
		compiled, err := spec.CompileFor(def, len(symbols))
		if err != nil {
			t.Fatal(err)
		}
		view, err := strategy.Build(t.Context(), compiled.Spec(), fixtureBars(in.Bars), at, symbols, strategy.Book{})
		if err != nil {
			t.Fatal(err)
		}
		decision, err := strategy.Decide(compiled, view)
		if err != nil || len(decision.Targets) != 4 {
			t.Fatalf("targets %v: %v", decision.Targets, err)
		}
		for j, target := range decision.Targets {
			if target.Asset != symbols[(1-i)*4+j] || target.Weight != "0.225000000000" {
				t.Fatalf("%s selected %+v", rule.Name, decision.Targets)
			}
		}

		in.Number = i + 1
		c, err := theoryhistory.Check(t.Context(), storage.NewMemory(), in, func() time.Time { return at.Add(time.Minute) })
		if err != nil || c.Status != theory.Lead || len(c.Inputs.Trials) != 4 {
			t.Fatalf("%s: %v %s, runs %d", rule.Name, err, c.Reason, len(c.Inputs.Trials))
		}
		lead := forwardtrial.Lead{Theory: rule, Check: c}
		if _, err := admit.Build(lead, "trial-book", "run", at.Add(48*time.Hour), at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		lead.Check.Status = theory.Dropped
		if _, err := admit.Build(lead, "trial-book", "run", at.Add(48*time.Hour), at.Add(time.Hour)); err == nil {
			t.Fatal("admitted dropped check")
		}
	}
}

type fixtureBars map[string][]storage.DailyBar

func (f fixtureBars) AdjustedBars(_ context.Context, symbol string, at time.Time) (marketdata.Series, error) {
	series := marketdata.Series{AssetID: symbol, AsOf: at}
	for _, bar := range f["asset-"+symbol] {
		bar.AssetID = symbol
		series.Bars = append(series.Bars, marketdata.AdjustedBar{Date: bar.Date, Open: bar.Open, High: bar.High, Low: bar.Low, Close: bar.Close, Volume: "1000000", Raw: bar})
	}
	return series, nil
}
