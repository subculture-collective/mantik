package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func TestOpenWeatherMarketsMarksEachRefusal(t *testing.T) {
	now := time.Now().UTC()
	market := func(series, ticker string, day time.Time, status, rules string) map[string]any {
		event := series + "-" + stringsUpperDate(day)
		return map[string]any{"ticker": event + "-" + ticker, "event_ticker": event, "title": "high", "status": status, "close_time": day.AddDate(0, 0, 1).Format(time.RFC3339), "rules_primary": rules}
	}
	day := func(series string, offset int) time.Time {
		loc, err := time.LoadLocation(weatherSites[series].zone)
		if err != nil {
			t.Fatal(err)
		}
		local := now.In(loc)
		return time.Date(local.Year(), local.Month(), local.Day()+offset, 0, 0, 0, 0, loc)
	}
	rules := func(series string) string {
		return "maximum temperature at station (" + weatherSites[series].climate + ") in fahrenheit"
	}
	chi, ny := "KXHIGHCHI", "KXHIGHNY"
	pages := map[string][]map[string]any{
		chi + "|":   {market(chi, "T70", day(chi, 1), "active", rules(chi)), market(chi, "T71", day(chi, 0), "active", rules(chi))},
		chi + "|c1": {market(chi, "T72", day(chi, 1), "active", "minimum temperature at station (CLIMDW) in fahrenheit")},
		ny + "|":    {market(ny, "B60.5", day(ny, 1), "open", rules(ny)), market(ny, "T80", day(ny, 1), "closed", rules(ny))},
	}
	cursors := map[string]string{chi + "|": "c1"}
	seen := []string{}
	server := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/trade-api/v2/markets" || q.Get("status") != "open" {
			http.NotFound(w, r)
			return
		}
		key := q.Get("series_ticker") + "|" + q.Get("cursor")
		seen = append(seen, key)
		if err := json.NewEncoder(w).Encode(map[string]any{"markets": pages[key], "cursor": cursors[key]}); err != nil {
			t.Error(err)
		}
	})))
	t.Cleanup(server.Close)
	root := filepath.Join(t.TempDir(), "journal")
	c, err := OpenClient(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.origin = server.URL + "/trade-api/v2"

	got, err := c.OpenWeatherMarkets(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	// Every supported series is listed; only Chicago has a second page.
	if len(seen) != len(weatherSites)+1 {
		t.Fatalf("pages read %v", seen)
	}
	var chicagoNewYork []string
	for _, page := range seen {
		if strings.HasPrefix(page, chi+"|") || strings.HasPrefix(page, ny+"|") {
			chicagoNewYork = append(chicagoNewYork, page)
		}
	}
	if !slices.Equal(chicagoNewYork, []string{chi + "|", chi + "|c1", ny + "|"}) {
		t.Fatalf("pages read %v", seen)
	}
	skips := map[string]string{}
	for _, m := range got {
		skips[m.Ticker[len(m.Ticker)-3:]] = m.Skip
	}
	want := map[string]string{"T70": "", "T71": errNotNextDay.Error(), "T72": errUnsupportedWeather.Error(), "0.5": "", "T80": errNotNextDay.Error()}
	if len(got) != 5 || !maps.Equal(skips, want) {
		t.Fatalf("candidates %+v", got)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) == 0 {
		t.Fatal("listing kept no responses", err)
	}

	unjournaled := NewClient()
	unjournaled.origin = c.origin
	if _, err := unjournaled.OpenWeatherMarkets(context.Background(), now); err == nil {
		t.Fatal("listing without a journal")
	}
}

func TestOpenWeatherMarketsStopsRunawayPaging(t *testing.T) {
	page := 0
	server := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page++
		_ = json.NewEncoder(w).Encode(map[string]any{"markets": []map[string]any{{"ticker": "KXHIGHCHI-26JAN01-T70", "event_ticker": "KXHIGHCHI-26JAN01", "status": "active", "close_time": "2026-01-02T00:00:00Z", "rules_primary": "x"}}, "cursor": strconv.Itoa(page)})
	})))
	t.Cleanup(server.Close)
	c, err := OpenClient(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.origin = server.URL + "/trade-api/v2"
	if _, err := c.OpenWeatherMarkets(context.Background(), time.Now()); err == nil || page != weatherPages {
		t.Fatal("paging did not stop", page, err)
	}
}

func TestSettlementRefusalIsErrNoSettlement(t *testing.T) {
	c, f, ticker, _ := weatherFixture(t)
	m := f["/trade-api/v2/markets/"+ticker].(map[string]any)["market"].(map[string]any)
	m["status"] = "closed"
	if err := c.SettleWeather(context.Background(), &weatherTestStore{}, ticker); !errors.Is(err, ErrNoSettlement) {
		t.Fatal(err)
	}
}
