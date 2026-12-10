package engine

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

// scaleSource serves N synthetic assets over the given sessions, all with
// the same availability clock like a nightly backfill.
type scaleSource struct{ series map[string]marketdata.Series }

func (s scaleSource) AdjustedBars(_ context.Context, asset string, asOf time.Time) (marketdata.Series, error) {
	ser := s.series[asset]
	ser.AsOf = asOf
	return ser, nil
}

type scaleAllIn struct{ n int }

func (s scaleAllIn) Spec() strategy.Spec {
	return strategy.Spec{Name: "scale-all-in", Version: "1", Data: []string{strategy.KindDailyBars}, Warmup: 0}
}
func (s scaleAllIn) Decide(v strategy.View) (strategy.Decision, error) {
	assets := v.Assets()
	w := fmt.Sprintf("%d", 1000000/len(assets))
	_ = w
	// equal weight via decimal string of 1/n truncated to 12dp
	weight := fmt.Sprintf("%.12f", 1.0/float64(len(assets)))
	targets := make([]strategy.Target, 0, len(assets))
	for _, a := range assets {
		targets = append(targets, strategy.Target{Asset: a, Weight: weight})
	}
	return strategy.Decision{Targets: targets}, nil
}

// TestScaleRuntimeWallClock is a spike harness (#254): it is skipped unless
// MANTIK_SCALE_BENCH is set, so CI stays fast. It prints wall-clock timings
// for engine runs at universe scales with a memory source.
func TestScaleRuntimeWallClock(t *testing.T) {
	if testing.Short() || os.Getenv("MANTIK_SCALE_BENCH") == "" {
		t.Skip("set MANTIK_SCALE_BENCH=1 to run the scale spike")
	}
	for _, n := range []int{1, 10, 100, 500, 1000} {
		for _, sessions := range []int{520} {
			src := scaleSource{series: map[string]marketdata.Series{}}
			assets := make([]string, n)
			receipt := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			bars := []marketdata.AdjustedBar{}
			start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			dates := weekDays(start, sessions)
			for i := 0; i < n; i++ {
				asset := fmt.Sprintf("asset-%04d", i)
				assets[i] = asset
				series := marketdata.Series{AssetID: asset}
				for _, d := range dates {
					series.Bars = append(series.Bars, marketdata.AdjustedBar{
						Date: d.Format(time.DateOnly), Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: "1000",
						Raw: storage.DailyBar{AssetID: asset, Symbol: asset, Date: d.Format(time.DateOnly), Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 1000, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt},
					})
				}
				src.series[asset] = series
			}
			_ = bars
			cfg := Config{
				Strategy: scaleAllIn{n: n}, Source: src, Assets: assets,
				Start: dates[0].Add(-time.Hour), End: dates[len(dates)-1].Add(2 * time.Hour),
				InitialCash: "100000", Cost: CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"},
				Account: account.Cash,
			}
			begin := time.Now()
			r, err := Run(context.Background(), cfg)
			elapsed := time.Since(begin)
			if err != nil {
				t.Fatalf("n=%d sessions=%d: %v", n, sessions, err)
			}
			t.Logf("engine n=%d sessions=%d wall=%s days=%d fills=%d", n, sessions, elapsed, len(r.Days), len(r.Fills))
		}
	}
}

func weekDays(start time.Time, count int) []time.Time {
	out := []time.Time{}
	for d := start; len(out) < count; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		out = append(out, d)
	}
	return out
}
