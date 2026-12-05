package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// All values here are synthetic. Tiingo's terms forbid sharing its data.

func TestMemoryTiingoDaily(t *testing.T) { tiingoContracts(t, NewMemory()) }
func TestPostgresContractsTiingoDaily(t *testing.T) {
	p := timerPostgres(t, "tiingodaily")
	tiingoContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_tiingo_daily_rows SET close=1"); err == nil {
		t.Fatal("stored row was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_tiingo_daily_responses"); err == nil {
		t.Fatal("stored response was deleted")
	}
	var sha string
	if err := p.pool.QueryRow(ctx, "SELECT sha256 FROM mantik_tiingo_daily_responses WHERE ticker='AAA' LIMIT 1").Scan(&sha); err != nil {
		t.Fatal(err)
	}
	insert := "INSERT INTO mantik_tiingo_daily_rows(asset_id,symbol,session_date,revision,open,high,low,close,volume,div_cash,split_factor,single_source,response_sha256) VALUES('asset-a',$1,$2::date,$3,1,1,1,1,1,0,1,$4,$5)"
	if _, err := p.pool.Exec(ctx, insert, "AAA", "2012-01-04", 9, false, sha); err == nil {
		t.Fatal("revision gap admitted")
	}
	if _, err := p.pool.Exec(ctx, insert, "BBB", "2030-01-02", 1, false, sha); err == nil {
		t.Fatal("row bound to another ticker's response admitted")
	}
	if _, err := p.pool.Exec(ctx, insert, "AAA", "2009-01-02", 1, false, sha); err == nil {
		t.Fatal("pre-2011 row admitted without its single-source label")
	}
}

func tiingoResponse(ticker, body string, at time.Time) TiingoResponse {
	return TiingoResponse{Ticker: ticker, RequestURL: "https://example.test/tiingo/daily/" + ticker + "/prices?startDate=2006-12-29", ReceivedAt: at, Body: []byte(body), SHA256: workerplan.Digest([]byte(body))}
}

func tiingoRow(date, close, div string) TiingoDaily {
	return TiingoDaily{AssetID: "asset-a", Symbol: "AAA", Date: date, Open: "10", High: "11.50", Low: "9", Close: close, Volume: 100, DivCash: div, SplitFactor: "1.0"}
}

func tiingoContracts(t *testing.T, s TiingoStore) {
	t.Helper()
	ctx := context.Background()
	first := time.Date(2026, 12, 5, 2, 0, 0, 123456789, time.UTC)
	later := first.Add(time.Hour)
	if got, err := s.TiingoDailyAsOf(ctx, "asset-a", later); err != nil || len(got) != 0 {
		t.Fatal("empty store returned rows", got, err)
	}
	resp := tiingoResponse("AAA", "synthetic-1", first)
	rows := []TiingoDaily{tiingoRow("2011-01-03", "10.10", "0.0"), tiingoRow("2010-12-31", "10", "0.25")}
	receipt, err := s.RetainTiingoDaily(ctx, resp, rows)
	if err != nil || receipt.Inserted != 2 || receipt.Duplicate || receipt.ResponseSHA256 != resp.SHA256 {
		t.Fatal(receipt, err)
	}
	got, err := s.TiingoDailyAsOf(ctx, "asset-a", first)
	if err != nil || len(got) != 2 || got[0].Date != "2010-12-31" || !got[0].SingleSource || got[1].SingleSource || got[0].DivCash != "0.25" || got[1].DivCash != "0" ||
		got[1].Close != "10.1" || got[0].High != "11.5" || got[0].SplitFactor != "1" || got[0].Revision != 1 || got[0].ResponseSHA256 != resp.SHA256 || !got[0].ReceivedAt.Equal(first.Truncate(time.Microsecond)) {
		t.Fatal(got, err)
	}
	if got, err := s.TiingoDailyAsOf(ctx, "asset-a", first.Add(-time.Microsecond)); err != nil || len(got) != 0 {
		t.Fatal("row visible before its receipt", got, err)
	}
	if receipt, err = s.RetainTiingoDaily(ctx, tiingoResponse("AAA", "synthetic-1", later), rows); err != nil || !receipt.Duplicate || receipt.Inserted != 0 {
		t.Fatal(receipt, err)
	}
	changed := []TiingoDaily{tiingoRow("2010-12-31", "10", "0.25"), tiingoRow("2011-01-03", "10.2", "0"), tiingoRow("2011-01-04", "10.3", "0")}
	if receipt, err = s.RetainTiingoDaily(ctx, tiingoResponse("AAA", "synthetic-2", later), changed); err != nil || receipt.Inserted != 1 || receipt.Corrected != 1 || receipt.Unchanged != 1 {
		t.Fatal(receipt, err)
	}
	if got, _ = s.TiingoDailyAsOf(ctx, "asset-a", first); len(got) != 2 || got[1].Close != "10.1" {
		t.Fatal("correction changed an earlier read", got)
	}
	if got, _ = s.TiingoDailyAsOf(ctx, "asset-a", later); len(got) != 3 || got[1].Close != "10.2" || got[1].Revision != 2 {
		t.Fatal(got)
	}
	if _, err = s.RetainTiingoDaily(ctx, tiingoResponse("AAA", "synthetic-3", first), []TiingoDaily{tiingoRow("2011-01-03", "9", "0")}); !errors.Is(err, ErrTiingoRowOrder) {
		t.Fatal(err)
	}
	if _, err = s.RetainTiingoDaily(ctx, tiingoResponse("BBB", "synthetic-1", later), nil); !errors.Is(err, ErrTiingoConflict) {
		t.Fatal("body retained under another ticker", err)
	}
	for name, bad := range map[string]func() (TiingoResponse, []TiingoDaily){
		"hash": func() (TiingoResponse, []TiingoDaily) {
			r := tiingoResponse("AAA", "x", later)
			r.SHA256 = resp.SHA256
			return r, nil
		},
		"token": func() (TiingoResponse, []TiingoDaily) {
			r := tiingoResponse("AAA", "x", later)
			r.RequestURL += "&token=abc"
			return r, nil
		},
		"symbol": func() (TiingoResponse, []TiingoDaily) {
			r := tiingoRow("2012-01-03", "1", "0")
			r.Symbol = "BBB"
			return tiingoResponse("AAA", "x", later), []TiingoDaily{r}
		},
		"close": func() (TiingoResponse, []TiingoDaily) {
			return tiingoResponse("AAA", "x", later), []TiingoDaily{tiingoRow("2012-01-03", "0", "0")}
		},
		"split": func() (TiingoResponse, []TiingoDaily) {
			r := tiingoRow("2012-01-03", "1", "0")
			r.SplitFactor = "0"
			return tiingoResponse("AAA", "x", later), []TiingoDaily{r}
		},
		"repeat": func() (TiingoResponse, []TiingoDaily) {
			return tiingoResponse("AAA", "x", later), []TiingoDaily{tiingoRow("2012-01-03", "1", "0"), tiingoRow("2012-01-03", "1", "0")}
		},
		"received": func() (TiingoResponse, []TiingoDaily) { return tiingoResponse("AAA", "x", time.Time{}), nil },
	} {
		r, rs := bad()
		if _, err := s.RetainTiingoDaily(ctx, r, rs); !errors.Is(err, ErrInvalidTiingoRow) {
			t.Fatal(name, err)
		}
	}
}
