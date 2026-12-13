package kalshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// tradeServer serves fakeTrades and records each trade query.
func tradeServer(t *testing.T, base time.Time, fail func(*http.Request) bool) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var queries []string
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/markets/trades" {
			t.Error("unexpected request", r.URL.Path)
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		if fail != nil && fail(r) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fakeTrades(w, r, base)
	})))
	t.Cleanup(s.Close)
	return s, &queries
}

func TestCollectTradesStoresNewPrintsOnce(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	s, queries := tradeServer(t, base, nil)
	c, _ := collectClient(t, s.URL)
	store := storage.NewMemory()
	ctx := context.Background()
	market := "KXHIGHNY-26DEC14-B40.5"
	if got, err := c.CollectTrades(ctx, store, "KXHIGHNY", market); err != nil || got != (storage.KalshiTradeReceipt{Trades: 2}) {
		t.Fatal(got, err)
	}
	// A rerun asks only from a second before the newest stored print and adds nothing.
	if got, err := c.CollectTrades(ctx, store, "KXHIGHNY", market); err != nil || got != (storage.KalshiTradeReceipt{Unchanged: 1}) {
		t.Fatal(got, err)
	}
	want := fmt.Sprintf("min_ts=%d", base.Add(10*time.Second).Unix()-1)
	if q := (*queries)[len(*queries)-1]; !strings.Contains(q, want) || !strings.Contains(q, "limit=1000") || !strings.Contains(q, "ticker="+market) {
		t.Fatal(*queries)
	}
	got, err := store.KalshiTrades(ctx, market, base, base.Add(time.Minute))
	if err != nil || len(got) != 2 || got[0].TradeID != market+"-1" || got[1].TradeID != market+"-2" || got[0].SeriesTicker != "KXHIGHNY" || got[0].TakerSide != "yes" || got[0].Count != "2.00" {
		t.Fatal(got, err)
	}
	if !strings.Contains(got[0].Original, `"taker_book_side":"ask"`) || len(got[0].PageSHA256) != 64 {
		t.Fatal("print lost its original", got[0])
	}
}

func TestCollectTradesStoresNothingWhenAPageFails(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	s, _ := tradeServer(t, base, func(r *http.Request) bool { return r.URL.Query().Get("cursor") == "older" })
	c, _ := collectClient(t, s.URL)
	store := storage.NewMemory()
	market := "KXHIGHNY-26DEC14-B40.5"
	if _, err := c.CollectTrades(context.Background(), store, "KXHIGHNY", market); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	if _, ok, err := store.LatestKalshiTrade(context.Background(), market); err != nil || ok {
		t.Fatal("stored part of a market's prints", ok, err)
	}
}

func TestCollectTradesRefusesAPrintOfAnotherMarket(t *testing.T) {
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"trades":[{"trade_id":"x","ticker":"KXOTHER-1","created_time":"2026-12-13T00:00:00Z","yes_price_dollars":"0.10","no_price_dollars":"0.90","count_fp":"1.00","taker_side":"no"}],"cursor":""}`))
	})))
	defer s.Close()
	c, _ := collectClient(t, s.URL)
	if _, err := c.CollectTrades(context.Background(), storage.NewMemory(), "KXHIGHNY", "KXHIGHNY-1"); err == nil || !strings.Contains(err.Error(), "KXOTHER-1") {
		t.Fatal(err)
	}
}

func TestCollectTradesRefusesAChangedPrint(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	s, _ := tradeServer(t, base, nil)
	c, _ := collectClient(t, s.URL)
	store := storage.NewMemory()
	market := "KXHIGHNY-26DEC14-B40.5"
	raw := fmt.Sprintf(`{"trade_id":"%s-2","ticker":%q,"created_time":%q,"yes_price_dollars":"0.9900","no_price_dollars":"0.0100","count_fp":"2.00","taker_side":"yes"}`, market, market, base.Add(10*time.Second).Format(time.RFC3339))
	v, err := storage.NewKalshiTrade(raw, "KXHIGHNY", strings.Repeat("c", 64), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordKalshiTrades(context.Background(), []storage.KalshiTrade{v}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CollectTrades(context.Background(), store, "KXHIGHNY", market); !errors.Is(err, storage.ErrInvalidKalshiRecord) {
		t.Fatal(err)
	}
}

func TestSeriesTradesReadRecentlyClosedMarkets(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	s, queries := tradeServer(t, base, nil)
	c, _ := collectClient(t, s.URL)
	store := storage.NewMemory()
	ctx := context.Background()
	record := func(market string, at time.Time) {
		raw := fmt.Sprintf(`{"trade_id":"old-%s","ticker":%q,"created_time":%q,"yes_price_dollars":"0.5","no_price_dollars":"0.5","count_fp":"1","taker_side":"no"}`, market, market, at.Format(time.RFC3339))
		v, err := storage.NewKalshiTrade(raw, "KXHIGHNY", strings.Repeat("d", 64), at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordKalshiTrades(ctx, []storage.KalshiTrade{v}); err != nil {
			t.Fatal(err)
		}
	}
	record("KXHIGHNY-CLOSED", base.Add(-2*time.Hour))
	record("KXHIGHNY-STALE", base.Add(-tradeTail))
	if _, err := c.collectSeriesTrades(ctx, store, "KXHIGHNY", []string{"KXHIGHNY-OPEN"}); err != nil {
		t.Fatal(err)
	}
	read := strings.Join(*queries, " ")
	if !strings.Contains(read, "ticker=KXHIGHNY-OPEN") || !strings.Contains(read, "ticker=KXHIGHNY-CLOSED") || strings.Contains(read, "KXHIGHNY-STALE") {
		t.Fatal(*queries)
	}
}
