package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestPortfolioModelRejectsFutureBar(t *testing.T) {
	asOf := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	in := modelInput(asOf, 90)
	in.Bars[len(in.Bars)-1].AvailableAt = asOf.Add(time.Hour)
	if _, err := TrainPortfolioStockModel(in, DefaultPortfolioModelConfig()); err == nil {
		t.Fatal("accepted future bar")
	}
}

func TestPortfolioModelQuoteBoundedByEntryRange(t *testing.T) {
	asOf := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	c := DefaultPortfolioModelConfig()
	c.MinEvaluationTrades = 4
	c.MinHistorySessions = 20
	m, err := TrainPortfolioStockModel(modelInput(asOf, 90), c)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Evaluation.Eligible || m.Evaluation.Trades < 1 || m.Evaluation.MeanNetBPS <= 0 {
		t.Fatalf("expected qualifying retrospective result: %#v", m.Evaluation)
	}
	q := PortfolioModelQuote{Symbol: m.Symbol, BidMicros: m.MinEntryMicros, AskMicros: m.MinEntryMicros, AskSize: 10, ObservedAt: asOf, AvailableAt: asOf, SHA256: "quote"}
	got := EvaluatePortfolioStockModel(m, q, asOf)
	if !got.Eligible || got.StopMicros >= got.EntryMicros || got.TargetMicros <= got.EntryMicros || !got.ExitBy.After(asOf) {
		t.Fatalf("unexpected opportunity: %#v", got)
	}
	q.AskMicros = m.MaxEntryMicros + 1
	if got := EvaluatePortfolioStockModel(m, q, asOf); got.Eligible || got.Reason != "outside_entry_range" {
		t.Fatalf("unexpected out of range result: %#v", got)
	}
}

func TestPortfolioModelModesHaveDistinctStandingPins(t *testing.T) {
	c := DefaultPortfolioModelConfig()
	if c.StrategyID() != "stock-mean_reversion-swing-v1" {
		t.Fatalf("mean reversion pin %q", c.StrategyID())
	}
	c.Mode, c.MaxHoldingSessions, c.IntradayHolding = "momentum", 0, 45*time.Minute
	if err := ValidatePortfolioModelConfig(c); err != nil || c.StrategyID() != "stock-momentum-intraday-v1" {
		t.Fatalf("momentum intraday config: %v, %q", err, c.StrategyID())
	}
}

func TestPortfolioModelSourceHashChangesButStandingVersionDoesNot(t *testing.T) {
	asOf := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	c := DefaultPortfolioModelConfig()
	c.MinHistorySessions = 20
	a, err := TrainPortfolioStockModel(modelInput(asOf, 90), c)
	if err != nil {
		t.Fatal(err)
	}
	in := modelInput(asOf, 90)
	in.Bars[10].Close = "20.01"
	b, err := TrainPortfolioStockModel(in, c)
	if err != nil {
		t.Fatal(err)
	}
	if a.StrategyVersion != b.StrategyVersion || a.ModelSHA256 == b.ModelSHA256 {
		t.Fatalf("version=%q hashes %q %q", a.StrategyVersion, a.ModelSHA256, b.ModelSHA256)
	}
	if err := VerifyPortfolioStockModel(a); err != nil {
		t.Fatal(err)
	}
	a.Evaluation.Eligible = !a.Evaluation.Eligible
	if err := VerifyPortfolioStockModel(a); err == nil {
		t.Fatal("accepted tampered eligibility")
	}
}

func modelInput(asOf time.Time, n int) PortfolioDailyModelInput {
	bars := make([]storage.DailyBar, 0, n)
	for i := 0; i < n; i++ {
		day := asOf.AddDate(0, 0, -(n - i + 1))
		close := "20.00"
		open := "19.80"
		high := "20.30"
		low := "19.70"
		bars = append(bars, storage.DailyBar{AssetID: "asset", Symbol: "TEST", Date: day.Format(time.DateOnly), Open: open, High: high, Low: low, Close: close, PublishedAt: day.Add(16 * time.Hour), ObservedAt: day.Add(17 * time.Hour), AvailableAt: day.Add(17 * time.Hour)})
	}
	return PortfolioDailyModelInput{AssetID: "asset", Symbol: "TEST", Bars: bars, AsOf: asOf}
}
