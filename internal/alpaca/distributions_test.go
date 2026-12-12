package alpaca

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
)

// The whole market's cash distributions come from one query per range: no
// symbols, the cash dividend and capital-gain types, every page kept in the
// journal. The FTGC record is the one the first live scan missed: it went ex
// on 2026-12-11 and Alpaca processes it on 2026-12-22.
func TestDistributionsReadTheWholeMarket(t *testing.T) {
	var asked []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/corporate-actions" || q.Has("symbols") || q.Get("types") != "cash_dividend,capital_gains_distribution" || q.Get("data_quality") != "all" || q.Get("limit") != "1000" || q.Get("region") != "us" {
			t.Error(r.URL)
		}
		asked = append(asked, q.Get("start")+" "+q.Get("end")+" "+q.Get("page_token"))
		if q.Get("page_token") == "" {
			fmt.Fprint(w, `{"corporate_actions":{
				"cash_dividends":[
					{"id":"ftgc-1","symbol":"FTGC","cusip":"33739H200","rate":6.7148,"special":false,"foreign":false,"process_date":"2026-12-22","ex_date":"2026-12-11","record_date":"2026-12-11","payable_date":"2026-12-22"},
					{"id":"roc-1","symbol":"QQQY","cusip":"1","rate":0.12e1,"special":false,"foreign":false,"sub_type":"return_of_capital","process_date":"2026-12-05","ex_date":"2026-12-04"},
					{"id":"eur-1","symbol":"EURO","cusip":"2","rate":1.5,"currency":"EUR","special":false,"foreign":true,"process_date":"2026-12-09","ex_date":"2026-12-01"},
					{"id":"early-1","symbol":"AAA","cusip":"3","rate":0.5,"special":false,"foreign":false,"process_date":"2026-12-20"},
					{"id":"zero-1","symbol":"AAA","cusip":"3","rate":0,"special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"},
					{"id":"text-1","symbol":"AAA","cusip":"3","rate":"0.5","special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"},
					{"id":"cusip-1","symbol":"09175M606","cusip":"09175M606","rate":0.5,"special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"},
					{"id":"tiny-1","symbol":"AAA","cusip":"3","rate":1e-20,"special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"},
					{"id":"huge-1","symbol":"AAA","cusip":"3","rate":1e400,"special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"},
					{"id":"under-1","symbol":"AAA","cusip":"3","rate":1e-999999999,"special":false,"foreign":false,"process_date":"2026-12-20","ex_date":"2026-12-10"}],
				"forward_splits":[{"id":"split-1","symbol":"BBB","old_rate":1,"new_rate":2,"process_date":"2026-12-03","ex_date":"2026-12-03"}]},
				"next_page_token":"page-2"}`)
			return
		}
		fmt.Fprint(w, `{"corporate_actions":{"capital_gains_distributions":[
			{"id":"gain-1","symbol":"GCAD","cusip":"4","currency":"USD","long_term_rate":0.45855,"short_term_rate":0.11019,"ex_date":"2026-12-09","process_date":"2026-12-15"},
			{"id":"gain-2","symbol":"GCAD","cusip":"4","long_term_rate":0.2,"short_term_rate":null,"ex_date":"2026-12-10","process_date":"2026-12-16"}],
			"cash_dividends":[{"id":"ftgc-1","symbol":"FTGC","rate":6.7148,"ex_date":"2026-12-11","process_date":"2026-12-22"}]},
			"next_page_token":null}`)
	})
	dir := filepath.Join(t.TempDir(), "journal")
	j := testOpenJournal(t, dir)
	read, pages, err := j.Distributions(context.Background(), c, "2026-12-01", "2026-12-31")
	if err != nil || pages != 2 || !slices.Equal(asked, []string{"2026-12-01 2026-12-31 ", "2026-12-01 2026-12-31 page-2"}) {
		t.Fatal(asked, pages, err)
	}
	got := []string{}
	for _, d := range read {
		got = append(got, fmt.Sprintf("%s %s %s %s %s %s", d.Kind, d.SourceID, d.Symbol, d.ExDate, d.Amount, d.Currency))
	}
	// A split is not a distribution; a repeated ID is read once; records with
	// no ex-date, no positive number or no ticker are left unread; the legs
	// of a capital-gain distribution are added exactly.
	want := []string{
		"cash_dividends ftgc-1 FTGC 2026-12-11 6.7148 ",
		"cash_dividends roc-1 QQQY 2026-12-04 1.2 ",
		"cash_dividends eur-1 EURO 2026-12-01 1.5 EUR",
		"capital_gains_distributions gain-1 GCAD 2026-12-09 0.56874 USD",
		"capital_gains_distributions gain-2 GCAD 2026-12-10 0.2 ",
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "daily-*.json")); len(files) != 2 {
		t.Fatal("pages were not retained", files)
	}
	asked = nil
	if _, _, err := j.Distributions(context.Background(), c, "2026-01-01", "2026-03-01"); err == nil || len(asked) != 0 {
		t.Fatal("a long range reached the provider")
	}
	for name, body := range map[string]string{
		"no envelope": `{"next_page_token":null}`,
		"no token":    `{"corporate_actions":{}}`,
		"not arrays":  `{"corporate_actions":{"cash_dividends":{}},"next_page_token":null}`,
		"empty token": `{"corporate_actions":{},"next_page_token":""}`,
	} {
		if _, _, err := distributions(body); err == nil {
			t.Error(name)
		}
	}
}
