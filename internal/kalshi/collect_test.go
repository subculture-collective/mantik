package kalshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// collectFake serves two pages of open markets for each series, one event per
// page, a book for every market and two pages of one trade print each for
// every market. It counts requests by path.
func collectFake(t *testing.T) (*httptest.Server, map[string]int, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("sent authorization")
		}
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		path := r.URL.Path
		switch {
		case path == "/markets/trades":
			fakeTrades(w, r, base)
		case strings.HasPrefix(path, "/series/"):
			series := strings.TrimPrefix(path, "/series/")
			fmt.Fprintf(w, `{"series":{"ticker":%q,"settlement_sources":[{"name":"NWS","url":"https://weather.test"}]}}`, series)
		case path == "/markets":
			q := r.URL.Query()
			series, cursor := q.Get("series_ticker"), q.Get("cursor")
			day, next := "26DEC14", "page2"
			if cursor == "page2" {
				day, next = "26DEC15", ""
			}
			event := series + "-" + day
			fmt.Fprintf(w, `{"markets":[{"ticker":"%[1]s-B40.5","event_ticker":"%[1]s","title":"High","status":"active","close_time":"2026-12-15T05:59:00Z","rules_primary":"rule"},{"ticker":"%[1]s-B42.5","event_ticker":"%[1]s","title":"High","status":"active","close_time":"2026-12-15T05:59:00Z","rules_primary":"rule"}],"cursor":%q}`, event, next)
		case strings.HasPrefix(path, "/events/"):
			event := strings.TrimPrefix(path, "/events/")
			series, _, _ := strings.Cut(event, "-")
			fmt.Fprintf(w, `{"event":{"event_ticker":%q,"series_ticker":%q,"mutually_exclusive":true},"markets":[]}`, event, series)
		case strings.HasSuffix(path, "/orderbook"):
			_, _ = w.Write([]byte(`{"orderbook_fp":{"yes_dollars":[["0.60","10"]],"no_dollars":[["0.40","10"]]}}`))
		default:
			http.NotFound(w, r)
		}
	})))
	t.Cleanup(s.Close)
	return s, asked, &mu
}

// fakeTrades serves two prints for any market ticker, ten seconds apart, the
// newer first and one to a page. It honours min_ts.
func fakeTrades(w http.ResponseWriter, r *http.Request, base time.Time) {
	q := r.URL.Query()
	ticker, minTS := q.Get("ticker"), q.Get("min_ts")
	var prints []string
	for i, at := range []time.Time{base.Add(10 * time.Second), base} {
		if min, err := strconv.ParseInt(minTS, 10, 64); err == nil && at.Unix() < min {
			continue
		}
		prints = append(prints, fmt.Sprintf(`{"trade_id":"%s-%d","ticker":%q,"created_time":%q,"yes_price_dollars":"0.4500","no_price_dollars":"0.5500","count_fp":"2.00","taker_side":"yes","taker_book_side":"ask","is_block_trade":false}`, ticker, 2-i, ticker, at.Format(time.RFC3339)))
	}
	page, next := prints, ""
	if q.Get("cursor") == "" && len(prints) == 2 {
		page, next = prints[:1], "older"
	} else if q.Get("cursor") == "older" {
		page = prints[1:]
	}
	fmt.Fprintf(w, `{"trades":[%s],"cursor":%q}`, strings.Join(page, ","), next)
}

func collectClient(t *testing.T, origin string) (*Client, string) {
	t.Helper()
	journal := filepath.Join(t.TempDir(), "journal")
	c, err := OpenClient(journal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.origin = origin
	return c, journal
}

func TestCollectSeriesReadsEveryPageEventAndBook(t *testing.T) {
	s, asked, _ := collectFake(t)
	c, journal := collectClient(t, s.URL)
	store := storage.NewMemory()
	ctx := context.Background()
	for _, series := range []string{"KXHIGHCHI", "KXHIGHNY"} {
		got, err := c.CollectSeries(ctx, store, series)
		if err != nil {
			t.Fatal(series, err)
		}
		if got != (SeriesCollection{Pages: 2, Markets: 4, Events: 2, Books: 4, Trades: 8}) {
			t.Fatalf("%s: %+v", series, got)
		}
	}
	if asked["/markets"] != 4 || asked["/events/KXHIGHNY-26DEC15"] != 1 || asked["/markets/KXHIGHCHI-26DEC14-B40.5/orderbook"] != 1 {
		t.Fatal(asked)
	}
	// Every response, one per request, is in the journal.
	entries, err := os.ReadDir(journal)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	for _, n := range asked {
		requests += n
	}
	if asked["/markets/trades"] != 16 || requests != 2*(1+2+2+4+8) || len(entries) != requests {
		t.Fatal("journal", len(entries), "requests", requests)
	}
	at := time.Now().Add(time.Minute)
	for _, event := range []string{"KXHIGHCHI-26DEC14", "KXHIGHCHI-26DEC15", "KXHIGHNY-26DEC14", "KXHIGHNY-26DEC15"} {
		v, ok, err := store.KalshiEventAsOf(ctx, event, at)
		if err != nil || !ok || !v.MutuallyExclusive {
			t.Fatal(event, v, ok, err)
		}
	}
	markets, err := store.KalshiMarketsAsOf(ctx, at)
	if err != nil || len(markets) != 8 {
		t.Fatal(len(markets), err)
	}
}

func TestCollectSeriesStopsOnRateLimit(t *testing.T) {
	var books atomic.Int32
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/series/"):
			_, _ = w.Write([]byte(`{"series":{"ticker":"KXHIGHNY","settlement_sources":[{"name":"NWS","url":"https://weather.test"}]}}`))
		case r.URL.Path == "/markets":
			_, _ = w.Write([]byte(`{"markets":[{"ticker":"KXHIGHNY-26DEC14-B40.5","event_ticker":"KXHIGHNY-26DEC14","title":"High","status":"active","close_time":"2026-12-15T05:59:00Z","rules_primary":"rule"},{"ticker":"KXHIGHNY-26DEC14-B42.5","event_ticker":"KXHIGHNY-26DEC14","title":"High","status":"active","close_time":"2026-12-15T05:59:00Z","rules_primary":"rule"}],"cursor":""}`))
		case strings.HasPrefix(r.URL.Path, "/events/"):
			_, _ = w.Write([]byte(`{"event":{"event_ticker":"KXHIGHNY-26DEC14","series_ticker":"KXHIGHNY","mutually_exclusive":true}}`))
		default:
			books.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})))
	defer s.Close()
	c, _ := collectClient(t, s.URL)
	got, err := c.CollectSeries(context.Background(), storage.NewMemory(), "KXHIGHNY")
	if !errors.Is(err, ErrRateLimited) || int(books.Load()) != len(rateLimitWaits)+1 || got.Markets != 2 || got.Books != 0 {
		t.Fatal(got, books.Load(), err)
	}
}

func TestCollectSeriesRefusesAnEventOfAnotherSeries(t *testing.T) {
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/series/"):
			_, _ = w.Write([]byte(`{"series":{"ticker":"KXHIGHNY","settlement_sources":[{"name":"NWS","url":"https://weather.test"}]}}`))
		case r.URL.Path == "/markets":
			_, _ = w.Write([]byte(`{"markets":[{"ticker":"KXHIGHNY-26DEC14-B40.5","event_ticker":"KXHIGHNY-26DEC14","title":"High","status":"active","close_time":"2026-12-15T05:59:00Z","rules_primary":"rule"}]}`))
		case strings.HasPrefix(r.URL.Path, "/events/"):
			_, _ = w.Write([]byte(`{"event":{"event_ticker":"KXHIGHNY-26DEC14","series_ticker":"KXOTHER"}}`))
		default:
			t.Error("read a book after a bad event", r.URL.Path)
		}
	})))
	defer s.Close()
	c, _ := collectClient(t, s.URL)
	if _, err := c.CollectSeries(context.Background(), storage.NewMemory(), "KXHIGHNY"); err == nil || !strings.Contains(err.Error(), "KXOTHER") {
		t.Fatal(err)
	}
}

func TestPaceSpacesRequests(t *testing.T) {
	s, _, _ := collectFake(t)
	c, _ := collectClient(t, s.URL)
	c.Pace(20 * time.Millisecond)
	start := time.Now()
	for range 4 {
		if _, err := c.FetchSeries(context.Background(), "KXHIGHNY"); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Fatal("four paced requests took", elapsed)
	}
	c.Pace(time.Hour)
	if _, err := c.FetchSeries(context.Background(), "KXHIGHNY"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.FetchSeries(ctx, "KXHIGHNY"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
