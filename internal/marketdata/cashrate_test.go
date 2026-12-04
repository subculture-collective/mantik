package marketdata

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func ny(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, newYork).UTC()
}

func TestCashRateClockSkipsWeekendsAndOneHoliday(t *testing.T) {
	for date, want := range map[string]time.Time{
		"2025-01-06": ny(2025, 1, 8, 17, 0),   // Monday → Wednesday
		"2025-01-02": ny(2025, 1, 6, 17, 0),   // Thursday → Monday
		"2025-01-03": ny(2025, 1, 7, 17, 0),   // Friday → Tuesday, covering a Monday holiday
		"2024-12-31": ny(2025, 1, 2, 17, 0),   // New Year's Day is a weekday the rule still counts
		"2025-03-07": ny(2025, 3, 11, 17, 0),  // across the daylight-saving change
		"2025-10-10": ny(2025, 10, 14, 17, 0), // Columbus Day Monday: H.15 posts Tuesday 16:15
	} {
		got, err := CashRateClock(FREDDTB3SecondWeekday, date)
		if err != nil || !got.Equal(want) {
			t.Fatal(date, got, want, err)
		}
	}
	if _, err := CashRateClock("other", "2025-01-02"); !errors.Is(err, ErrCashRate) {
		t.Fatal(err)
	}
}

func retained(date, percent string, received time.Time) storage.CashRate {
	return storage.CashRate{Series: "DTB3", Date: date, Percent: percent, Revision: 1, ReceivedAt: received}
}

func TestApplyCashRateRule(t *testing.T) {
	backfilled := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	early := ny(2025, 1, 3, 16, 20) // a live receipt the day after, before the rule clock
	got, fromRule, err := ApplyCashRateRule(FREDDTB3SecondWeekday, "DTB3", []storage.CashRate{retained("2025-01-02", "4.22", early), retained("2025-01-03", "4.2", backfilled)})
	if err != nil || fromRule != 1 || len(got.Rates) != 2 || !got.Rates[0].KnownAt.Equal(early) || !got.Rates[1].KnownAt.Equal(ny(2025, 1, 7, 17, 0)) {
		t.Fatal(got, fromRule, err)
	}
	for name, bad := range map[string][]storage.CashRate{
		"correction": {{Series: "DTB3", Date: "2025-01-02", Percent: "4.22", Revision: 2, ReceivedAt: backfilled}},
		"premature":  {retained("2025-01-02", "4.22", ny(2025, 1, 3, 15, 59))},
		"order":      {retained("2025-01-03", "4.2", backfilled), retained("2025-01-02", "4.2", backfilled)},
		"series":     {{Series: "TB3MS", Date: "2025-01-02", Percent: "4.22", Revision: 1, ReceivedAt: backfilled}},
	} {
		if _, _, err := ApplyCashRateRule(FREDDTB3SecondWeekday, "DTB3", bad); !errors.Is(err, ErrCashRate) {
			t.Fatal(name, err)
		}
	}
}

func syntheticRates() CashRates {
	return CashRates{Series: "DTB3", Rule: FREDDTB3SecondWeekday, Rates: []CashRate{
		{Date: "2024-12-31", Percent: "3.6", KnownAt: ny(2025, 1, 2, 17, 0)},
		{Date: "2025-01-02", Percent: "7.2", KnownAt: ny(2025, 1, 6, 17, 0)},
	}}
}

func TestCashRatesKnownAtNeverSeesAFutureRate(t *testing.T) {
	c := syntheticRates()
	if _, err := c.KnownAt(ny(2025, 1, 2, 16, 59)); !errors.Is(err, ErrCashRate) {
		t.Fatal("rate seen before its clock", err)
	}
	if r, err := c.KnownAt(ny(2025, 1, 6, 16, 59)); err != nil || r.Date != "2024-12-31" {
		t.Fatal(r, err)
	}
	if r, err := c.KnownAt(ny(2025, 1, 6, 17, 0)); err != nil || r.Date != "2025-01-02" {
		t.Fatal(r, err)
	}
	if _, err := c.KnownAt(ny(2025, 1, 14, 17, 0)); !errors.Is(err, ErrCashRate) {
		t.Fatal("stale rate used", err)
	}
}

func TestCashRateAccrualAndExcess(t *testing.T) {
	c := syntheticRates()
	clock := func(d string) time.Time {
		day, _ := time.Parse(time.DateOnly, d)
		return ny(day.Year(), day.Month(), day.Day(), 16, 30)
	}
	// 6→7 Jan uses the rate known at 6 Jan 16:30, which is 31 Dec's 3.6%:
	// 2 Jan's 7.2% is known only from 17:00 that day. 8→10 Jan spans two days.
	got, err := c.SessionReturns([]string{"2025-01-06", "2025-01-07", "2025-01-08", "2025-01-10"}, clock)
	if err != nil {
		t.Fatal(err)
	}
	// Each accrual is the money-market yield over 360 per calendar day:
	// 3.6% discount is 36000·3.6/(36000 − 91·3.6) = 9/89181 a day, and 7.2% is
	// 18/88362 a day.
	want := []*big.Rat{new(big.Rat), big.NewRat(9, 89181), big.NewRat(18, 88362), big.NewRat(36, 88362)}
	for i := range want {
		if got[i].Cmp(want[i]) != 0 {
			t.Fatal(i, got[i], want[i])
		}
	}
	excess, err := c.ExcessReturns([]string{"2025-01-06", "2025-01-07"}, []string{"0.5", "9/89181"}, clock)
	if err != nil || excess[0].Cmp(big.NewRat(1, 2)) != 0 || excess[1].Sign() != 0 {
		t.Fatal(excess, err)
	}
	if _, err := c.SessionReturns([]string{"2024-12-31", "2025-01-02"}, clock); !errors.Is(err, ErrCashRate) {
		t.Fatal("accrual used a rate before it was known", err)
	}
}

// DTB3 is a discount rate; accrual uses the bill's money-market yield,
// y = 360·d/(360 − 91·d) (#158). 5.00% discount is 36000/7109 ≈ 5.0640%.
func TestMoneyMarketYieldConvertsTheDiscountBasis(t *testing.T) {
	for d, want := range map[string]*big.Rat{"5": big.NewRat(36000, 7109), "0": new(big.Rat), "3.6": big.NewRat(36*36000, 356724)} {
		p, _ := new(big.Rat).SetString(d)
		y, err := MoneyMarketYield(p)
		if err != nil || y.Cmp(want) != 0 {
			t.Fatal(d, y, err)
		}
	}
	y, _ := MoneyMarketYield(big.NewRat(5, 1))
	if y.FloatString(4) != "5.0640" {
		t.Fatal(y.FloatString(6))
	}
	if _, err := MoneyMarketYield(big.NewRat(400, 1)); !errors.Is(err, ErrCashRate) {
		t.Fatal("a discount with no price was converted", err)
	}
}

const fredCSV = "observation_date,DTB3\n2024-12-31,4.23\n2025-01-01,\n2025-01-02,4.22\n2025-01-03,4.20\n"

func TestFREDFetchIsKeylessGetAndRetainsTheExactResponse(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/graph/fredgraph.csv" || q.Get("id") != "DTB3" || q.Get("cosd") != "2024-12-31" || q.Get("coed") != "2025-01-03" || r.Header.Get("Authorization") != "" || len(q) != 3 {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/csv")
		_, _ = w.Write([]byte(fredCSV))
	})))
	defer srv.Close()
	if status, err := loopbacktest.Probe(context.Background(), srv.URL); err != nil || status != http.StatusNotFound {
		t.Fatal(status, err)
	}
	at := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	f := FRED{Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return at }}
	store := storage.NewMemory()
	receipt, err := RetainFRED(context.Background(), store, f, "DTB3", "2024-12-31", "2025-01-03")
	if err != nil || receipt.Inserted != 3 || calls.Load() != 1 {
		t.Fatal(receipt, err, calls.Load())
	}
	res, err := store.CashRateResponse(context.Background(), receipt.ResponseSHA256)
	if err != nil || string(res.Body) != fredCSV || !res.ReceivedAt.Equal(at) || !strings.HasPrefix(res.RequestURL, srv.URL+"/graph/fredgraph.csv?") {
		t.Fatal(res, err)
	}
	view, fromRule, err := ReadCashRates(context.Background(), store, "DTB3", at)
	if err != nil || fromRule != 3 || len(view.Rates) != 3 || view.Rates[2].Percent != "4.2" || !view.Rates[2].KnownAt.Equal(ny(2025, 1, 7, 17, 0)) {
		t.Fatal(view, fromRule, err)
	}
	if _, _, err := (FRED{Base: srv.URL, Client: srv.Client()}).Fetch(context.Background(), "TB3MS", "2024-12-31", "2025-01-03"); !errors.Is(err, ErrFRED) || calls.Load() != 1 {
		t.Fatal("unreviewed series fetched", err)
	}
}

func TestParseFREDCSVRefusesUnexpectedShapes(t *testing.T) {
	for name, body := range map[string]string{
		"header":  "DATE,DTB3\n2025-01-02,4.22\n",
		"series":  "observation_date,TB3MS\n2025-01-02,4.22\n",
		"order":   "observation_date,DTB3\n2025-01-03,4.2\n2025-01-02,4.22\n",
		"range":   "observation_date,DTB3\n2025-02-03,4.2\n",
		"value":   "observation_date,DTB3\n2025-01-02,n/a\n",
		"empty":   "observation_date,DTB3\n2025-01-01,\n",
		"columns": "observation_date,DTB3\n2025-01-02,4.22,1\n",
	} {
		if _, err := ParseFREDCSV("DTB3", "2024-12-31", "2025-01-31", []byte(body)); !errors.Is(err, ErrFRED) {
			t.Fatal(name, err)
		}
	}
}
