package engine

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

// scheduled decides only on the planned sessions and holds in between, as a
// strategy with a monthly cadence does.
type scheduled map[string][]strategy.Target

func (scheduled) Spec() strategy.Spec { return allIn{}.Spec() }
func (p scheduled) Decide(v strategy.View) (strategy.Decision, error) {
	b := v.Bars(asset)
	targets, ok := p[b[len(b)-1].Date]
	if !ok {
		return strategy.Decision{KeepPositions: true}, nil
	}
	return strategy.Decision{Targets: targets}, nil
}

// An unlevered buy that only unsettled sale proceeds could fund is refused
// with unsettled_funds and stays pending. It fills once the cash settles, even
// though the strategy makes no new decision in between.
func TestUnsettledClippedBuyStaysPendingUntilCashSettles(t *testing.T) {
	const other = "asset-a"
	src := newSource(t, [][2]string{{"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}, {"100", "100"}})
	for day := 5; day <= 9; day++ {
		at := closeAt(day)
		if _, err := src.m.RecordDailyBars(context.Background(), []storage.DailyBar{{AssetID: other, Symbol: "ABC", Date: at.Format(time.DateOnly), Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100", Volume: 100, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at}}); err != nil {
			t.Fatal(err)
		}
	}
	p := scheduled{
		"2026-01-05": {{Asset: asset, Weight: "1"}},
		"2026-01-06": {{Asset: other, Weight: "1"}},
	}
	for _, kind := range []account.Type{account.Cash, account.Margin} {
		c := config(src, p, free)
		c.Assets, c.Account, c.InitialCash, c.Unlevered = []string{other, asset}, kind, "3000", true
		r, err := Run(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		// January 7 sells the first asset; its proceeds settle on January 8.
		want := Refusal{Date: "2026-01-07", DecidedOn: "2026-01-06", Asset: other, Shares: "30", Code: account.UnsettledFunds}
		if len(r.Refusals) != 1 || r.Refusals[0] != want {
			t.Fatalf("%s refusals %+v", kind, r.Refusals)
		}
		last := r.Fills[len(r.Fills)-1]
		if len(r.Fills) != 3 || last.Date != "2026-01-08" || last.DecidedOn != "2026-01-06" || last.Asset != other || last.Shares != "30" || len(r.Pending) != 0 {
			t.Fatalf("%s fills %+v pending %+v", kind, r.Fills, r.Pending)
		}
	}

	// A buy cut short only by its own costs is not retried or refused.
	c := config(src, scheduled{"2026-01-05": {{Asset: asset, Weight: "1"}}}, CostModel{Version: "costed", FeeBps: "10", SlippageBps: "5"})
	c.Unlevered = true
	r, err := Run(context.Background(), c)
	if err != nil || len(r.Fills) != 1 || len(r.Refusals) != 0 || len(r.Pending) != 0 {
		t.Fatal(r.Fills, r.Refusals, r.Pending, err)
	}
}
