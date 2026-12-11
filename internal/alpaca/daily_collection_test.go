package alpaca

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestDailyCollectionRefetchesEmptyPages(t *testing.T) {
	calls := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("adjustment") != "raw" {
			t.Error("not raw")
		}
		fmt.Fprint(w, `{"bars":{},"next_page_token":null}`)
	})
	c.barInterval = 0
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for range 2 {
		if _, err = j.CollectDailyBars(context.Background(), c, []string{"SPY"}, start, start.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "daily-*.json"))
	if err != nil || calls != 2 || len(files) != 2 {
		t.Fatal(calls, files, err)
	}
}

// Each read asks again, in ranges of at most 31 dates, and follows every page.
func TestDailyCorporateActionsReadEveryRangeAndPage(t *testing.T) {
	asked := []string{}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, q.Get("symbols")+" "+q.Get("start")+" "+q.Get("end")+" "+q.Get("page_token"))
		if q.Get("start") == "2026-11-01" && q.Get("page_token") == "" {
			fmt.Fprint(w, actionPage("first", "next"))
			return
		}
		fmt.Fprint(w, actionPage("id-"+q.Get("start"), ""))
	})
	j := testOpenJournal(t, filepath.Join(t.TempDir(), "journal"))
	start, end := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	want := []string{"AAPL,SPY 2026-11-01 2026-12-01 ", "AAPL,SPY 2026-11-01 2026-12-01 next", "AAPL,SPY 2026-12-02 2026-12-10 "}
	for range 2 {
		asked = asked[:0]
		pages, err := j.DailyCorporateActions(context.Background(), c, []string{"SPY", "AAPL", "SPY"}, start, end)
		if err != nil || len(pages) != 3 || !slices.Equal(asked, want) {
			t.Fatal(asked, len(pages), err)
		}
		if pages[0].Records[0].SourceID != "first" || pages[2].AvailableAt.IsZero() || pages[2].Records[0].SourceID != "id-2026-12-02" {
			t.Fatal(pages)
		}
	}
}
