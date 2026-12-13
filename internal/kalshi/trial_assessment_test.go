package kalshi

import (
	"context"
	"math"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestCycleControlsStopAndScaleASleeve(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recordMarket(t, s, "KXLS-E1-B1", cycleStart.Add(6*time.Hour), cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "maker", 25*dollarMicros))

	// A cut to a sliver of the caps refuses the intent the recipe asks for.
	opts.Controls = map[string]SleeveControl{"rehearsal": {Scale: 0.001}}
	r, _ := cycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 0 || len(r.Sleeves[0].Refused) != 1 {
		t.Fatalf("scaled cycle %+v", r.Sleeves[0])
	}
	opts.Controls = nil
	if r, _ = cycle(t, s, opts, cycleStart.Add(time.Minute)); len(r.Sleeves[0].Placed) != 1 {
		t.Fatalf("unscaled cycle %+v", r.Sleeves[0])
	}
	// A stop withdraws what rests and places nothing new.
	opts.Controls = map[string]SleeveControl{"rehearsal": {Stop: "trial_window_ended"}}
	r, p := cycle(t, s, opts, cycleStart.Add(2*time.Minute))
	sleeve := r.Sleeves[0]
	if sleeve.Stopped != "trial_window_ended" || len(sleeve.Placed) != 0 || len(sleeve.Cancelled) != 1 || sleeve.Cancelled[0].Reason != "trial_window_ended" {
		t.Fatalf("stopped cycle %+v", sleeve)
	}
	if state, _ := p.SleeveState("rehearsal"); len(state.Resting) != 0 {
		t.Fatalf("a stopped sleeve kept a resting intent %+v", state)
	}
}

func TestSleeveEventsReadsSettledEvents(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	closeAt := cycleStart.Add(6 * time.Hour)
	recordMarket(t, s, "KXLS-E1-B1", closeAt, cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "taker", 5*dollarMicros))
	cycle(t, s, opts, cycleStart)
	recordBook(t, s, "KXLS-E1-B1", cycleStart.Add(5*time.Minute))
	_, p := cycle(t, s, opts, cycleStart.Add(10*time.Minute))
	markets, err := s.KalshiMarketsAsOf(context.Background(), cycleStart.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eventOf := MarketEvents(markets)

	// Filled but not settled: counted only as unsettled.
	events, unsettled, brier, err := p.SleeveEvents("rehearsal", eventOf, cycleStart, closeAt)
	if err != nil || len(events) != 0 || unsettled != 1 || brier.Markets != 0 {
		t.Fatal(events, unsettled, brier, err)
	}
	// Outside the window, not counted at all.
	if events, unsettled, _, _ = p.SleeveEvents("rehearsal", eventOf, cycleStart.Add(time.Hour), closeAt); len(events) != 0 || unsettled != 0 {
		t.Fatal("an event before the window counted", events, unsettled)
	}

	recordResult(t, s, "KXLS-E1-B1", closeAt, "yes")
	_, p = cycle(t, s, opts, closeAt.Add(2*time.Hour))
	events, unsettled, brier, err = p.SleeveEvents("rehearsal", eventOf, cycleStart, closeAt)
	if err != nil || len(events) != 1 || unsettled != 0 {
		t.Fatal(events, unsettled, err)
	}
	e := events[0]
	fill := p.Report().Sleeves[0].Report.Fills[0]
	cost := fill.Contracts*fill.PriceMicros + fill.FeeMicros
	if e.Event != "KXLS-E1" || e.Markets != 1 || e.Fills != 1 || e.NetMicros != -cost || e.AtRiskMicros != cost || e.Return != -1 || e.FeeMicros != fill.FeeMicros {
		t.Fatalf("event %+v, fill %+v", e, fill)
	}
	// The sleeve bought NO at 97 cents: the market said 3% YES, and YES won.
	if brier.Markets != 1 || brier.Market == nil || math.Abs(*brier.Market-0.97*0.97) > 1e-9 || brier.ForecastMarkets != 0 || brier.Forecast != nil {
		t.Fatalf("brier %+v", brier)
	}
	if _, _, _, err := p.SleeveEvents("no-such-sleeve", eventOf, cycleStart, closeAt); err == nil {
		t.Fatal("a missing sleeve was read")
	}
}
