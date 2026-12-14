package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Keep the claims worker's market reads real, with no DOL or advance feed.
type pacingClaims struct{ *kalshi.Client }

func (pacingClaims) CollectClaimsAdvance(context.Context, kalshi.ClaimsStore, time.Time) (int, error) {
	return 0, nil
}

const pacingTicker = "KXHIGHNY-00JAN02-T70"
const pacingMarket = `{"ticker":"KXHIGHNY-00JAN02-T70","event_ticker":"KXHIGHNY-00JAN02","title":"High","status":"active","close_time":"2000-01-03T05:00:00Z","rules_primary":"maximum temperature CLINYC in fahrenheit","strike_type":"greater","floor_strike":70}`

type pacingCase struct {
	name     string
	window   time.Duration
	stop     error
	attempts int
	elapsed  time.Duration
}

func TestKalshiSharedPacing(t *testing.T) {
	for _, tc := range []pacingCase{
		{"brief", time.Second, nil, 2, time.Second},
		{"fifth refusal", 16 * time.Second, kalshi.ErrRateLimited, 5, 15 * time.Second},
		{"cancel during second wait", 16 * time.Second, context.Canceled, 2, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, tc.run)
		})
	}
}

func (tc pacingCase) run(t *testing.T) {
	time.Sleep(16 * time.Hour) // Jan 1 2000, after 10am in New York.
	start := time.Now()
	var mu sync.Mutex
	requests, refused, stations := 0, 0, 0
	// One admission in the first window. After that the burst is over.
	handler := loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		limited := requests > 1 && time.Since(start) < tc.window
		if limited {
			refused++
		}
		mu.Unlock()
		if limited {
			http.Error(w, "limited", 429)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/trade-api/v2")
		switch path {
		case "/markets":
			if r.URL.Query().Get("series_ticker") == "KXHIGHNY" {
				fmt.Fprintf(w, `{"markets":[%s]}`, pacingMarket)
			} else {
				fmt.Fprint(w, `{"markets":[]}`)
			}
		case "/series/KXHIGHNY":
			fmt.Fprint(w, `{"series":{"ticker":"KXHIGHNY","settlement_sources":[{"name":"NWS","url":"https://weather.test"}]}}`)
		case "/events/KXHIGHNY-00JAN02":
			fmt.Fprint(w, `{"event":{"event_ticker":"KXHIGHNY-00JAN02","series_ticker":"KXHIGHNY","mutually_exclusive":true}}`)
		case "/markets/" + pacingTicker:
			fmt.Fprintf(w, `{"market":%s}`, pacingMarket)
		case "/stations/KNYC":
			stations++
			http.Error(w, "station unavailable", 503)
		case "/markets/" + pacingTicker + "/orderbook":
			time.Sleep(2 * time.Second)
			fmt.Fprint(w, `{"orderbook_fp":{"yes_dollars":[["0.60","10"]],"no_dollars":[["0.40","10"]]}}`)
		case "/markets/trades":
			fmt.Fprint(w, `{"trades":[]}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	// No sockets inside the virtual clock. Keep this test nonparallel.
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = incubationTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Result(), nil
	})
	dir := filepath.Join(t.TempDir(), "journal")
	client := func() *kalshi.Client {
		c, err := kalshi.OpenClient(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.Pace(250 * time.Millisecond)
		return c
	}
	weather, err := NewKalshiWeatherWorker(client())
	if err != nil {
		t.Fatal(err)
	}
	claims, err := NewKalshiClaimsWorker(pacingClaims{client()})
	if err != nil {
		t.Fatal(err)
	}
	collect, err := NewKalshiCollectWorker(client(), []string{"KXHIGHNY"}, DefaultKalshiCollectInterval)
	if err != nil {
		t.Fatal(err)
	}
	ws := &weatherWorkerStore{}
	cs := &claimsWorkerStore{lastDOL: start}
	store := storage.NewMemory()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	var weatherErr, claimsErr, collectErr error
	var run KalshiCollectRun
	var wc KalshiWeatherCycle
	var claimsTime, collectTime, weatherTime time.Duration
	cycle := func() {
		now := time.Now()
		wg.Go(func() {
			c, done := context.WithTimeout(ctx, kalshiWeatherTimeout)
			defer done()
			wc, weatherErr = weather.Cycle(c, ws, now)
			weatherTime = time.Since(now)
		})
		synctest.Wait() // weather consumes the first token and waits for its next page
		wg.Go(func() {
			c, done := context.WithTimeout(ctx, kalshiClaimsTimeout)
			defer done()
			_, claimsErr = claims.Cycle(c, cs, now)
			claimsTime = time.Since(now)
		})
		wg.Go(func() {
			c, done := context.WithTimeout(ctx, DefaultKalshiCollectInterval)
			defer done()
			run, collectErr = collect.Cycle(c, store, now)
			collectTime = time.Since(now)
		})
		wg.Wait()
		t.Logf("cumulative requests=%d refused=%d weather=%v claims=%v collection=%v books=%d", requests, refused, weatherTime, claimsTime, collectTime, run.Series["KXHIGHNY"].Books)
	}
	if tc.stop == context.Canceled {
		time.AfterFunc(2*time.Second, cancel)
	}
	cycle()
	if tc.stop != nil {
		wantWeather := tc.elapsed
		if tc.stop == kalshi.ErrRateLimited {
			wantWeather += 250 * time.Millisecond
		}
		if claimsTime != tc.elapsed || collectTime != tc.elapsed || weatherTime != wantWeather || requests != 1+3*tc.attempts || refused != requests-1 {
			t.Fatal("unexpected retry count or elapsed time")
		}
		if !errors.Is(weatherErr, tc.stop) || !errors.Is(claimsErr, tc.stop) || !errors.Is(collectErr, tc.stop) {
			t.Fatal(weatherErr, claimsErr, collectErr)
		}
		if len(run.Failed) != 1 || run.Series["KXHIGHNY"].Books != 0 || wc.Forecast != 0 || stations != 0 {
			t.Fatal(weatherErr, claimsErr, collectErr, run)
		}
		time.Sleep(DefaultKalshiCollectInterval - time.Since(start))
		ctx = t.Context()
		cycle()
		if claimsTime != 0 || collectTime != 3*time.Second || weatherTime != 6250*time.Millisecond {
			t.Fatal("unexpected recovery timing")
		}
	} else if refused != 3 || claimsTime != tc.elapsed || collectTime != 4*time.Second || weatherTime != 7250*time.Millisecond {
		t.Fatal(refused, claimsTime)
	}
	if claimsErr != nil || collectErr != nil || run.Series["KXHIGHNY"].Books != 1 {
		t.Fatal(claimsErr, collectErr, run)
	}
	if stations != 1 || weatherErr == nil || wc.Failed != 1 || len(ws.predictions) != 0 || len(cs.predictions) != 0 {
		t.Fatal(weatherErr, claimsErr, collectErr, run, wc, stations)
	}
	// Three paced reads precede the delayed book. Recovery never fills the missed slot.
	at := start.Add(2750 * time.Millisecond)
	if tc.stop != nil {
		at = at.Add(DefaultKalshiCollectInterval)
	} else {
		at = at.Add(tc.elapsed)
	}
	for cutoff, want := range map[time.Time]int{at.Add(-time.Microsecond): 0, at: 1} {
		books, err := store.KalshiBooksAsOf(ctx, pacingTicker, cutoff)
		if err != nil || len(books) != want {
			t.Fatal(cutoff, len(books), err)
		}
	}
	checkPacingJournal(t, dir, requests, refused, start.Add(tc.window))
}
func checkPacingJournal(t *testing.T, dir string, requests, refused int, end time.Time) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != requests {
		t.Fatal(len(entries), requests, err)
	}
	kept := 0
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var record struct {
			Status     int
			Raw        []byte
			ObservedAt time.Time
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		if record.Status == 429 && string(record.Raw) == "limited\n" && record.ObservedAt.Before(end) {
			kept++
		}
	}
	if kept != refused {
		t.Fatal(kept, refused)
	}
}
