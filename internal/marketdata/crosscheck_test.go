package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// All values here are synthetic.

func TestCompareTiingoCountsAndRetainsDisagreements(t *testing.T) {
	calendar := []string{"2011-01-03", "2011-01-04", "2011-01-05", "2011-01-06", "2011-01-07"}
	row := func(d, close, div string) storage.TiingoDaily {
		return storage.TiingoDaily{AssetID: "a", Symbol: "AAA", Date: d, Close: close, DivCash: div, SplitFactor: "1"}
	}
	rows := []storage.TiingoDaily{row("2010-12-31", "1", "0"), row("2011-01-03", "10", "0.25"), row("2011-01-04", "10.01", "0"), row("2011-01-05", "10.5", "0.1"), row("2011-01-06", "11", "0")}
	closes := map[string]string{"2011-01-03": "10", "2011-01-04": "10", "2011-01-05": "10.4", "2011-01-07": "12", "2011-01-08": "12"}
	dividends := map[string]string{"2011-01-03": "0.2504", "2011-01-05": "0.2", "2011-01-07": "0.3", "2011-01-04": "0.00000"}
	c, err := CompareTiingo("dolthub", calendar, "2011-01-03", "2011-01-08", rows, closes, dividends)
	if err != nil {
		t.Fatal(err)
	}
	if c.Rule != TiingoCrossCheck || c.Sessions != 5 || c.Compared != 3 || c.Equal != 1 || c.WithinTolerance != 1 || c.OverTolerance != 1 || c.MissingSecond != 1 || c.MissingTiingo != 1 || c.SecondOffCalendar != 1 {
		t.Fatalf("closes %+v", c)
	}
	if c.TiingoDividends != 2 || c.SecondDividends != 3 || c.DividendsMatched != 1 || c.DividendAmountOver != 1 || c.SecondOnlyDividends != 1 || c.TiingoOnlyDividends != 0 {
		t.Fatalf("dividends %+v", c)
	}
	kinds := []string{}
	for _, d := range c.Disagreements {
		kinds = append(kinds, d.Date+" "+d.Kind)
	}
	if strings.Join(kinds, ",") != "2011-01-05 close,2011-01-05 dividend_amount,2011-01-06 missing_second,2011-01-07 missing_tiingo,2011-01-07 second_only_dividend,2011-01-08 second_off_calendar" || c.DisagreementCount() != 6 {
		t.Fatal(kinds)
	}
	if _, err := CompareTiingo("x", []string{"2011-01-04", "2011-01-03"}, "2011-01-03", "2011-01-08", rows, nil, nil); err == nil {
		t.Fatal("unordered calendar accepted")
	}
}

func TestDoltHubQueryChecksTheResponse(t *testing.T) {
	ok := `{"query_execution_status":"Success","rows":[{"date":"2011-01-03","act_symbol":"AAA","close":"10.10"},{"date":"2011-01-04 00:00:00","act_symbol":"AAA","close":"10.2"},{"date":"2011-01-04","act_symbol":"BBB","close":"3"}]}`
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodGet:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case strings.Contains(r.URL.Query().Get("q"), "'LIM'"):
			_, _ = w.Write([]byte(`{"query_execution_status":"RowLimit","rows":[]}`))
		default:
			_, _ = w.Write([]byte(ok))
		}
	})))
	defer srv.Close()
	d := DoltHub{Base: srv.URL, Client: srv.Client()}
	q := DoltHubCloseQuery([]string{"AAA", "BBB"}, []string{"2011-01-03", "2011-01-04"})
	if !strings.Contains(q, "act_symbol IN ('AAA','BBB')") || !strings.Contains(q, "date IN ('2011-01-03','2011-01-04')") {
		t.Fatal(q)
	}
	body, err := d.Query(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDoltHubCloses(body)
	if err != nil || len(got["AAA"]) != 2 || got["AAA"]["2011-01-04"] != "10.2" || got["BBB"]["2011-01-04"] != "3" {
		t.Fatal(got, err)
	}
	if _, err := d.Query(context.Background(), DoltHubCloseQuery([]string{"LIM"}, []string{"2011-01-03"})); err == nil {
		t.Fatal("row-limited response accepted")
	}
	if _, err := ParseDoltHub([]byte(`{"query_execution_status":"Success","rows":[{"date":"2011-01-03","close":"1"},{"date":"2011-01-03","close":"1"}]}`), "date", "close"); err == nil {
		t.Fatal("repeated date accepted")
	}
	if ValidDoltHubSymbol("A'; DROP") {
		t.Fatal("unsafe symbol accepted")
	}
}
