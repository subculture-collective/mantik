package service

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// fakeStocks describes the stocks it holds; any other symbol is unknown.
type fakeStocks struct {
	stocks map[string]alpaca.StockDescription
	err    error
	asked  []string
}

func (f *fakeStocks) Describe(_ context.Context, symbol string) (alpaca.StockDescription, error) {
	f.asked = append(f.asked, symbol)
	if f.err != nil {
		return alpaca.StockDescription{}, f.err
	}
	a, ok := f.stocks[symbol]
	if !ok {
		return a, alpaca.ErrUnknownStock
	}
	return a, nil
}

func listed(symbol string) alpaca.StockDescription {
	return alpaca.StockDescription{Symbol: symbol, Class: "us_equity", Exchange: "NASDAQ", Status: "active", Tradable: true}
}

func anyStockFixture(t *testing.T, at time.Time, stocks StockChecker) (*SocialBlueskyWorker, *fakeBluesky, *storage.Memory) {
	t.Helper()
	store := storage.NewMemory()
	hist, err := store.SocialHistory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cmd := socialwatch.PolicyCommand{ID: "create-watch", ReceiverID: hist.ReceiverID, Policy: socialwatch.Policy{
		ID: "watch", Provider: "bluesky", AccountID: fakeBlueskyDID, Symbols: []string{}, AnyStock: true,
		Behavior: "research", MaxObservationDelaySeconds: 300, Enabled: true,
	}}
	if _, err := store.ApplySocialCommand(context.Background(), socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Minute) }); err != nil {
		t.Fatal(err)
	}
	j, err := bluesky.OpenJournal(filepath.Join(t.TempDir(), "bsky"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	source := &fakeBluesky{}
	w, err := NewSocialBlueskyWorker(source, j, true, stocks)
	if err != nil {
		t.Fatal(err)
	}
	return w, source, store
}

func blueskyPost(id, text string, at time.Time) bluesky.FeedItem {
	return bluesky.FeedItem{URI: "at://" + fakeBlueskyDID + "/app.bsky.feed.post/" + id, AuthorDID: fakeBlueskyDID, Text: text, CreatedAt: at}
}

func capturedSymbols(t *testing.T, store *storage.Memory) map[string][]string {
	t.Helper()
	history, err := store.SocialHistory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, e := range history.History {
		if e.Capture != nil {
			out[e.Capture.Source.Text] = e.Capture.Source.Symbols
		}
	}
	return out
}

func TestAnyStockWatchKeepsNamedListedStocksAndOpensResearch(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	crypto := listed("BTCUSD")
	crypto.Class = "crypto"
	otc := listed("GRAYF")
	otc.Exchange = "OTC"
	stocks := &fakeStocks{stocks: map[string]alpaca.StockDescription{"NVDA": listed("NVDA"), "CSCO": listed("CSCO"), "NOW": listed("NOW"), "AI": listed("AI"), "BTCUSD": crypto, "GRAYF": otc}}
	w, source, store := anyStockFixture(t, at, stocks)
	source.feed = []bluesky.FeedItem{
		blueskyPost("3n464aaaaaaa1", "$NVDA $CSCO", at.Add(-30*time.Second)),
		blueskyPost("3n464aaaaaaa2", "NOW is the time for AI and NVDA", at.Add(-20*time.Second)),
		blueskyPost("3n464aaaaaaa3", "$FAKE to the moon, $BTCUSD and $GRAYF too", at.Add(-10*time.Second)),
	}
	if err := w.Cycle(ctx, store, at); err != nil {
		t.Fatal(err)
	}
	got := capturedSymbols(t, store)
	if len(got) != 1 || !slices.Equal(got["$NVDA $CSCO"], []string{"CSCO", "NVDA"}) {
		t.Fatalf("captured %v", got)
	}
	if !w.Readiness(at).Ready {
		t.Fatal(w.Readiness(at))
	}
	clock := newFakeClock(at.Add(time.Second))
	if err := RunSocialResearchCycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	dispatches, err := store.SocialResearchDispatches(ctx)
	if err != nil || len(dispatches.Records) != 1 {
		t.Fatal(dispatches, err)
	}
	var opened []string
	for _, link := range dispatches.Records[0].Links {
		opened = append(opened, link.Symbol)
	}
	if !slices.Equal(opened, []string{"CSCO", "NVDA"}) {
		t.Fatalf("research opened for %v", opened)
	}
	// Checks are kept, so the posts left unkept cost nothing next cycle.
	asked := len(stocks.asked)
	if err := w.Cycle(ctx, store, at.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(stocks.asked) != asked || asked != 5 {
		t.Fatalf("asked %v", stocks.asked)
	}
}

func TestAnyStockWatchWaitsForTheStockCheck(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	stocks := &fakeStocks{stocks: map[string]alpaca.StockDescription{"CSCO": listed("CSCO")}, err: errors.New("market data could not be reached")}
	w, source, store := anyStockFixture(t, at, stocks)
	source.feed = []bluesky.FeedItem{blueskyPost("3n464aaaaaaa1", "$CSCO", at.Add(-30*time.Second))}
	if err := w.Cycle(ctx, store, at); err == nil || len(capturedSymbols(t, store)) != 0 {
		t.Fatal("kept a post it could not check", err)
	}
	history, _ := store.SocialHistory(ctx)
	if view := w.WatchStatus(history.Watches[0]); view.ConnectorError != "stock_check_unavailable" || w.Readiness(at).Ready {
		t.Fatal(view, w.Readiness(at))
	}
	stocks.err = nil
	if err := w.Cycle(ctx, store, at.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := capturedSymbols(t, store); !slices.Equal(got["$CSCO"], []string{"CSCO"}) {
		t.Fatal(got)
	}
}

func TestAnyStockWatchNeedsTheMarketView(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	w, source, store := anyStockFixture(t, at, nil)
	source.feed = []bluesky.FeedItem{blueskyPost("3n464aaaaaaa1", "$CSCO", at.Add(-30*time.Second))}
	if err := w.Cycle(ctx, store, at); err == nil || len(capturedSymbols(t, store)) != 0 {
		t.Fatal("kept an unchecked post", err)
	}
	if r := w.Readiness(at); r.Ready || r.Code != "stock_check_not_configured" {
		t.Fatal(r)
	}
}

func TestAnyStockPostKeepsAtMostSixteenStocks(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	stocks := &fakeStocks{stocks: map[string]alpaca.StockDescription{}}
	text := ""
	var want []string
	for i := range 20 {
		s := "A" + string(rune('A'+i))
		stocks.stocks[s] = listed(s)
		text += " $" + s
		if i < maxPostSymbols {
			want = append(want, s)
		}
	}
	w, source, store := anyStockFixture(t, at, stocks)
	source.feed = []bluesky.FeedItem{blueskyPost("3n464aaaaaaa1", text, at.Add(-30*time.Second))}
	// Ten checks a cycle: the post waits one cycle, then keeps the first 16.
	for step := range 2 {
		if err := w.Cycle(ctx, store, at.Add(time.Duration(step)*30*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got := capturedSymbols(t, store)[text]; !slices.Equal(got, want) || len(stocks.asked) != maxPostSymbols {
		t.Fatal(got, stocks.asked)
	}
}
