package kalshi

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const benchmarkBody = `{"orderbook_fp":{"yes_dollars":[["0.4100","2"],["0.30","3"]],"no_dollars":[["0.52","1"]]}}`

func TestBenchmarkCutoff(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	book := func(age time.Duration, raw string) storage.KalshiOrderBook {
		return storage.KalshiOrderBook{MarketTicker: "KX", ObservedAt: at.Add(-age), Original: raw, SHA256: digest([]byte(raw))}
	}
	latest := book(storage.ForecastBookMaxAge, benchmarkBody)
	stale := book(storage.ForecastBookMaxAge+time.Microsecond, benchmarkBody)
	one := book(time.Second, `{"orderbook_fp":{"no_dollars":[["0.52","1"]]}}`)
	future := book(-time.Microsecond, benchmarkBody)
	wrong := book(0, benchmarkBody)
	wrong.MarketTicker = "KXY"
	for _, tc := range []struct {
		name, status string
		books        []storage.KalshiOrderBook
		want         time.Time
	}{
		{"unordered", "fresh", []storage.KalshiOrderBook{latest, future, one, wrong, stale, latest}, latest.ObservedAt},
		{"stale", "stale", []storage.KalshiOrderBook{one, stale}, stale.ObservedAt},
		{"one side", "one_sided", []storage.KalshiOrderBook{one, future}, one.ObservedAt},
		{"missing", "missing", []storage.KalshiOrderBook{future, wrong, book(0, "{}")}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := selectBenchmark("KX", at, tc.books)
			if b.Status != tc.status || !b.ObservedAt.Equal(tc.want) {
				t.Fatal(b)
			}
			if tc.status == "fresh" && (b.BidMicros != 410000 || b.AskMicros != 480000 || b.MidpointMicros != 445000 || b.AgeMicros != storage.ForecastBookMaxAge.Microseconds() || b.SHA256 != latest.SHA256) {
				t.Fatal(b)
			}
		})
	}
}

func TestBenchmarkClockAfterBody(t *testing.T) {
	sent := make(chan time.Time, 1)
	c, _ := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		sent <- time.Now().UTC().Truncate(time.Microsecond)
		fmt.Fprint(w, benchmarkBody)
	})
	at, b, err := c.forecastBenchmark(context.Background(), nil, "KX")
	if err != nil || b.Status != "fresh" || b.ObservedAt.Before(<-sent) || b.ObservedAt.After(at) {
		t.Fatal(at, b, err)
	}
}

func TestBenchmarkFallbackOnOneSidedRetry(t *testing.T) {
	c, _ := claimsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"orderbook_fp":{"yes_dollars":[["0.35","1"]]}}`)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	prior := storage.KalshiOrderBook{MarketTicker: "KX", ObservedAt: now.Add(-time.Minute), Original: benchmarkBody, SHA256: digest([]byte(benchmarkBody))}
	later := prior
	later.ObservedAt = now.Add(time.Hour)
	for range 2 {
		_, b, err := c.forecastBenchmark(t.Context(), simStore{books: []storage.KalshiOrderBook{later, prior}}, "KX")
		if err != nil || b.Status != "fresh" || !b.ObservedAt.Equal(prior.ObservedAt) {
			t.Fatal(b, err)
		}
	}
}
