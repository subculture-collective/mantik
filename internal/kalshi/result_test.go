package kalshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// resultFake serves current markets from current and markets that settled
// before the cutoff from historical; anything else is 404.
func resultFake(t *testing.T, current, historical map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		table, ticker := current, strings.TrimPrefix(r.URL.Path, "/markets/")
		if strings.HasPrefix(r.URL.Path, "/historical/markets/") {
			table, ticker = historical, strings.TrimPrefix(r.URL.Path, "/historical/markets/")
		}
		body, ok := table[ticker]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	})))
	t.Cleanup(s.Close)
	return s, &asked
}

func resultMarket(ticker, status, marketType, result, value string) string {
	settlement := `"settlement_ts":"2026-12-12T15:00:00Z",`
	if status != "finalized" {
		settlement = ""
	}
	if value != "" {
		settlement += fmt.Sprintf(`"settlement_value_dollars":%q,`, value)
	}
	return fmt.Sprintf(`{"market":{"ticker":%q,"status":%q,"market_type":%q,"result":%q,%s"close_time":"2026-12-12T06:00:00Z","expiration_value":"57.00"}}`, ticker, status, marketType, result, settlement)
}

func TestFetchResultReadsCurrentThenHistoricalMarkets(t *testing.T) {
	s, asked := resultFake(t, map[string]string{
		"KXA-YES":    resultMarket("KXA-YES", "finalized", "binary", "yes", "1.0000"),
		"KXA-OPEN":   resultMarket("KXA-OPEN", "closed", "binary", "", ""),
		"KXA-VOID":   resultMarket("KXA-VOID", "finalized", "binary", "", ""),
		"KXA-SCALAR": resultMarket("KXA-SCALAR", "finalized", "scalar", "scalar", "0.4200"),
		"KXA-HALF":   resultMarket("KXA-HALF", "finalized", "binary", "yes", "0.5000"),
		"KXA-OTHER":  resultMarket("KXA-ELSE", "finalized", "binary", "yes", ""),
	}, map[string]string{
		"HIGHCHI-21AUG19-T81": resultMarket("HIGHCHI-21AUG19-T81", "finalized", "", "no", "0"),
	})
	c, _ := collectClient(t, s.URL)
	ctx := context.Background()

	yes, err := c.FetchResult(ctx, "KXA-YES")
	if err != nil || yes.Outcome != storage.KalshiOutcomeYes || !yes.Scored() || yes.Source != storage.KalshiResultSourceMarkets || !yes.SettledAt.Equal(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)) || yes.Reason != "" {
		t.Fatalf("%+v %v", yes, err)
	}
	old, err := c.FetchResult(ctx, "HIGHCHI-21AUG19-T81")
	if err != nil || old.Outcome != storage.KalshiOutcomeNo || old.Source != storage.KalshiResultSourceHistorical {
		t.Fatalf("%+v %v", old, err)
	}
	if got := strings.Join((*asked)[1:], " "); got != "/markets/HIGHCHI-21AUG19-T81 /historical/markets/HIGHCHI-21AUG19-T81" {
		t.Fatal("historical market not read after the current route", got)
	}
	if _, err := c.FetchResult(ctx, "KXA-OPEN"); !errors.Is(err, ErrNoResult) {
		t.Fatal("closed market is not final", err)
	}
	for ticker, reason := range map[string]string{"KXA-VOID": `result ""`, "KXA-SCALAR": "market type scalar", "KXA-HALF": "settlement value 0.5000"} {
		r, err := c.FetchResult(ctx, ticker)
		if err != nil || r.Scored() || r.Outcome != storage.KalshiOutcomeUnscored || r.Reason != reason {
			t.Fatalf("%s: %+v %v", ticker, r, err)
		}
	}
	if _, err := c.FetchResult(ctx, "KXA-OTHER"); err == nil {
		t.Fatal("a response for another market was admitted")
	}
	if _, err := c.FetchResult(ctx, "KXA-NONE"); !errors.Is(err, errNotFound) {
		t.Fatal("a market neither route knows", err)
	}
}

func TestRecordResultAndSettleFromTheGeneralTable(t *testing.T) {
	s, _ := resultFake(t, map[string]string{
		"KXB-YES":  resultMarket("KXB-YES", "finalized", "binary", "yes", "1"),
		"KXB-VOID": resultMarket("KXB-VOID", "finalized", "binary", "", ""),
	}, nil)
	c, _ := collectClient(t, s.URL)
	ctx := context.Background()
	store := storage.NewMemory()
	for _, ticker := range []string{"KXB-YES", "KXB-VOID"} {
		if _, stored, err := c.RecordResult(ctx, store, ticker); err != nil || !stored {
			t.Fatal(ticker, stored, err)
		}
		if _, stored, err := c.RecordResult(ctx, store, ticker); err != nil || stored {
			t.Fatal("a later agreeing observation was stored again", ticker, stored, err)
		}
	}
	at := time.Now().Add(time.Minute)
	book, err := NewNotionalBook(100 * dollarMicros)
	if err != nil {
		t.Fatal(err)
	}
	book.positions["KXB-YES/yes"] = 3
	book.positions["KXB-VOID/no"] = 2
	if err := book.SettleResult(ctx, store, "KXB-YES", time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("settled from a result not yet observed")
	}
	if err := book.SettleResult(ctx, store, "KXB-YES", at); err != nil {
		t.Fatal(err)
	}
	if err := book.SettleResult(ctx, store, "KXB-YES", at); err != nil {
		t.Fatal("a repeated settlement must be a no-op", err)
	}
	if err := book.SettleResult(ctx, store, "KXB-VOID", at); !errors.Is(err, ErrUnscoredResult) {
		t.Fatal("an unscored result settled", err)
	}
	if err := book.SettleResult(ctx, store, "KXB-NONE", at); err == nil {
		t.Fatal("settled without a result")
	}
	r := book.Report()
	if r.PayoutMicros != 3*dollarMicros || r.CashMicros != 103*dollarMicros || r.Positions["KXB-VOID/no"] != 2 || r.Positions["KXB-YES/yes"] != 0 {
		t.Fatalf("%+v", r)
	}
}
