package alpaca

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The whole market's share-basis actions come from one query per range: no
// symbols, only the share-basis types, every page kept in the journal.
func TestShareActionsReadTheWholeMarket(t *testing.T) {
	var asked []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/corporate-actions" || q.Has("symbols") || q.Get("types") != "forward_split,reverse_split,unit_split,stock_dividend,spin_off" || q.Get("data_quality") != "all" || q.Get("limit") != "1000" {
			t.Error(r.URL)
		}
		asked = append(asked, q.Get("start")+" "+q.Get("end")+" "+q.Get("page_token"))
		if q.Get("page_token") == "" {
			fmt.Fprint(w, `{"corporate_actions":{
				"forward_splits":[{"id":"split-1","symbol":"AAA","cusip":"1","old_rate":1,"new_rate":2,"process_date":"2026-11-03","ex_date":"2026-11-03"}],
				"spin_offs":[{"id":"spin-1","source_symbol":"BBB","new_symbol":"CCC","ex_date":"2026-11-04","process_date":"2026-11-04"}],
				"cash_dividends":[{"id":"dividend-1","symbol":"DDD","ex_date":"2026-11-05"}]},"next_page_token":"page-2"}`)
			return
		}
		fmt.Fprint(w, `{"corporate_actions":{"unit_splits":[{"id":"unit-1","old_symbol":"EEE","new_symbol":"EEE.U","effective_date":"2026-11-06","process_date":"2026-11-07"}],
			"reverse_splits":[{"id":"split-1","symbol":"AAA","ex_date":"2026-11-03"},
				{"id":"cusip-1","symbol":"09175M606","new_symbol":"09175M861","old_cusip":"09175M606","ex_date":"2026-11-06"}]},"next_page_token":null}`)
	})
	dir := filepath.Join(t.TempDir(), "journal")
	j := testOpenJournal(t, dir)
	actions, pages, err := j.ShareActions(context.Background(), c, "2026-11-01", "2026-12-01")
	if err != nil || pages != 2 || !slices.Equal(asked, []string{"2026-11-01 2026-12-01 ", "2026-11-01 2026-12-01 page-2"}) {
		t.Fatal(asked, pages, err)
	}
	got := []string{}
	for _, a := range actions {
		got = append(got, a.SourceID+" "+a.ExDate+" "+strings.Join(a.Symbols, ","))
	}
	// A cash dividend is not a share-basis action; a repeated ID is read once;
	// a record that names its security only by CUSIP names no ticker.
	if want := []string{"split-1 2026-11-03 AAA", "spin-1 2026-11-04 BBB,CCC", "unit-1 2026-11-06 EEE,EEE.U"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "daily-*.json")); len(files) != 2 {
		t.Fatal("pages were not retained", files)
	}

	// A range longer than 31 dates is refused before it is sent.
	asked = nil
	if _, _, err := j.ShareActions(context.Background(), c, "2026-01-01", "2026-03-01"); err == nil || len(asked) != 0 {
		t.Fatal("a long range reached the provider")
	}
	for name, body := range map[string]string{
		"no envelope":     `{"next_page_token":null}`,
		"no token":        `{"corporate_actions":{}}`,
		"no date":         `{"corporate_actions":{"forward_splits":[{"id":"x","symbol":"AAA"}]},"next_page_token":null}`,
		"no symbol":       `{"corporate_actions":{"forward_splits":[{"id":"x","ex_date":"2026-11-03"}]},"next_page_token":null}`,
		"ticker, no date": `{"corporate_actions":{"reverse_splits":[{"id":"x","symbol":"AAA","new_symbol":"09175M861"}]},"next_page_token":null}`,
		"empty token":     `{"corporate_actions":{},"next_page_token":""}`,
	} {
		if _, _, err := shareActions(body); err == nil {
			t.Error(name)
		}
	}
}

// The scan paces its bar requests at 100 a minute, below the client default,
// because the same key serves the quote workers and the market view.
func TestPaceBars(t *testing.T) {
	var mu sync.Mutex
	var at []time.Time
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		fmt.Fprint(w, `{"bars":{},"next_page_token":null}`)
	})
	if c.PaceBars(100*time.Millisecond) == nil || c.PaceBars(2*time.Minute) == nil {
		t.Fatal("pacing faster than the default or slower than a minute was accepted")
	}
	const scan = 600 * time.Millisecond
	if err := c.PaceBars(scan); err != nil || c.barInterval != scan {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	for range 3 {
		if _, err := c.FetchDailyBars(context.Background(), []string{"SPY"}, start, start.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i < len(at); i++ {
		if gap := at[i].Sub(at[i-1]); gap < scan*4/5 {
			t.Fatal("bar requests were not paced", gap)
		}
	}
}

func TestPaceRequests(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) })
	if c.PaceRequests(500*time.Millisecond) == nil || c.PaceRequests(2*time.Minute) == nil {
		t.Fatal("pacing faster than a second or slower than a minute was accepted")
	}
	if err := c.PaceRequests(2 * time.Second); err != nil || c.interval != 2*time.Second || c.barInterval != 2*time.Second {
		t.Fatal(err, c.interval, c.barInterval)
	}
	// Slower bar pacing is kept.
	if err := c.PaceBars(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := c.PaceRequests(time.Second); err != nil || c.interval != time.Second || c.barInterval != 5*time.Second {
		t.Fatal(err, c.interval, c.barInterval)
	}
}

func TestActiveStockAssetsAsksForTheActiveListOnly(t *testing.T) {
	var statuses []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		statuses = append(statuses, r.URL.Query().Get("status"))
		fmt.Fprint(w, `[{"id":"a","symbol":"SPY","class":"us_equity","exchange":"ARCA","status":"active","tradable":true}]`)
	})
	j := testOpenJournal(t, filepath.Join(t.TempDir(), "journal"))
	snapshot, err := j.ActiveStockAssets(context.Background(), c)
	if err != nil || len(snapshot.Assets) != 1 || !slices.Equal(statuses, []string{"active"}) || snapshot.ObservedAt.IsZero() {
		t.Fatal(snapshot, statuses, err)
	}
}
